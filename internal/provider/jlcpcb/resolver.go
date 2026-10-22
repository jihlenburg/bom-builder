// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/jihlenburg/bom-builder/internal/money"
	"github.com/jihlenburg/bom-builder/internal/procurement"
)

type Resolver struct {
	client      *Client
	catalogPath string
}

func NewResolver(client *Client, path string) (*Resolver, error) {
	if client == nil {
		return nil, fmt.Errorf("JLCPCB client is required")
	}
	return &Resolver{client: client, catalogPath: path}, nil
}

func (r *Resolver) Lookup(ctx context.Context, demand procurement.Demand) (procurement.SourcedPart, error) {
	query := strings.ToUpper(strings.TrimSpace(demand.PartNumber))
	codes := []string{query}
	byCode := validCode(query)
	if !byCode {
		var err error
		codes, err = catalogCodes(ctx, r.catalogPath, r.client.baseURL, query)
		if err != nil {
			return procurement.SourcedPart{}, err
		}
	}
	result := procurement.SourcedPart{Demand: demand, Status: "not_found", IssueCode: "PART_NOT_FOUND", IssueMessage: "part is not in the synced JLCPCB library"}
	if len(codes) == 0 {
		return result, nil
	}
	products, err := r.client.Details(ctx, codes)
	if err != nil {
		return result, err
	}
	type candidate struct {
		offer                 procurement.Offer
		status, code, message string
	}
	candidates := []candidate{}
	for _, product := range products {
		if !byCode && !strings.EqualFold(strings.TrimSpace(product.Model), query) {
			continue
		}
		offer, status, code, message := normalizeOffer(product, demand, r.client.Currency())
		candidates = append(candidates, candidate{offer, status, code, message})
	}
	if len(candidates) == 0 {
		result.IssueMessage = "JLCPCB returned no current exact match for the requested part"
		return result, nil
	}
	rank := func(status string) int {
		switch status {
		case "review":
			return 0
		case "shortage":
			return 1
		case "stock_unknown":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if rank(a.status) != rank(b.status) {
			return rank(a.status) < rank(b.status)
		}
		if (a.offer.CandidatePlan != nil) != (b.offer.CandidatePlan != nil) {
			return a.offer.CandidatePlan != nil
		}
		if a.offer.CandidatePlan != nil && b.offer.CandidatePlan != nil && a.offer.CandidatePlan.ExtendedPrice != b.offer.CandidatePlan.ExtendedPrice {
			return a.offer.CandidatePlan.ExtendedPrice < b.offer.CandidatePlan.ExtendedPrice
		}
		return a.offer.DistributorPartNumber < b.offer.DistributorPartNumber
	})
	best := candidates[0]
	result.Status, result.IssueCode, result.IssueMessage = best.status, best.code, best.message
	result.Offer = &best.offer
	result.CandidateCount = len(candidates)
	for _, candidate := range candidates {
		result.Offers = append(result.Offers, candidate.offer)
	}
	return result, nil
}

func normalizeOffer(product Product, demand procurement.Demand, currency string) (procurement.Offer, string, string, string) {
	stock := product.Stock
	if stock != nil && *stock < 0 {
		stock = nil
	}
	offer := procurement.Offer{
		Provider: "jlcpcb", DistributorPartNumber: product.Code, ManufacturerPartNumber: product.Model,
		Manufacturer: strings.TrimSpace(product.Manufacturer),
		Description:  product.Description, Category: product.Category, MatchMethod: "candidate", ReviewRequired: true,
		RequiredQuantity: demand.RequiredQuantity, AvailableQuantity: stock,
		DatasheetURL: safeURL(product.DatasheetURL), ProductURL: "https://jlcpcb.com/partdetail/" + product.Code,
		Assembly: &procurement.AssemblyInfo{LibraryType: product.LibraryType, Eligible: product.AssemblyEligible, Package: product.Package, PricingScope: "components_only"},
	}
	if stock != nil {
		offer.Availability = fmt.Sprintf("%d in JLCPCB assembly stock", *stock)
	}
	if product.AssemblyEligible == nil {
		return offer, "review", "ASSEMBLY_ELIGIBILITY_UNKNOWN", "JLCPCB did not confirm assembly-library eligibility"
	}
	if !*product.AssemblyEligible {
		return offer, "unavailable", "NOT_ASSEMBLY_ELIGIBLE", "JLCPCB does not list this component as assembly eligible"
	}
	if strings.TrimSpace(product.Model) == "" {
		return offer, "review", "PART_IDENTITY_UNKNOWN", "JLCPCB did not report the manufacturer part number"
	}
	if offer.Manufacturer != "" && !strings.EqualFold(offer.Manufacturer, strings.TrimSpace(demand.Manufacturer)) {
		return offer, "review", "MANUFACTURER_REVIEW_REQUIRED", "JLCPCB manufacturer brand does not match the requested manufacturer"
	}
	if demand.Package != "" && !strings.EqualFold(strings.TrimSpace(demand.Package), strings.TrimSpace(product.Package)) {
		return offer, "review", "PACKAGE_REVIEW_REQUIRED", "JLCPCB package does not match the requested package"
	}
	if stock == nil {
		return offer, "stock_unknown", "STOCK_UNKNOWN", "JLCPCB assembly stock was not reported"
	}
	if *stock < demand.RequiredQuantity {
		return offer, "shortage", "INSUFFICIENT_STOCK", "JLCPCB assembly stock cannot cover the required quantity"
	}
	if currency == "" {
		return offer, "review", "PRICE_CURRENCY_REQUIRED", "set JLCPCB_PRICE_CURRENCY to the currency confirmed for your Parts API account to enable component-cost estimates"
	}
	// Price bands have explicit upper bounds. Do not turn a finite range into
	// an unlimited threshold or assume MOQ/order multiples that the API omits.
	var chosen *procurement.PriceBreak
	for _, raw := range product.Prices {
		price, err := money.Parse(raw.UnitPrice.String())
		if err != nil || price.Micros() <= 0 || raw.Start < 1 || raw.End == nil || (*raw.End != -1 && *raw.End < raw.Start) {
			continue
		}
		maximum := *raw.End
		if maximum == -1 {
			maximum = 0
		}
		pb := procurement.PriceBreak{Quantity: raw.Start, MaximumQuantity: maximum, UnitPrice: price, Currency: currency}
		offer.PriceBreaks = append(offer.PriceBreaks, pb)
		if demand.RequiredQuantity >= raw.Start && (maximum == 0 || demand.RequiredQuantity <= maximum) {
			if chosen != nil {
				return offer, "unavailable", "INVALID_PROVIDER_PRICE", "JLCPCB returned overlapping price ranges for the required quantity"
			}
			copy := pb
			chosen = &copy
		}
	}
	if chosen == nil {
		return offer, "unavailable", "PRICE_UNAVAILABLE", "JLCPCB returned no valid price range covering the required quantity"
	}
	extended, err := chosen.UnitPrice.MulInt(demand.RequiredQuantity)
	if err != nil {
		return offer, "unavailable", "INVALID_PROVIDER_PRICE", "JLCPCB component cost exceeds the supported range"
	}
	offer.CandidatePlan = &procurement.PurchasePlan{
		RequiredQuantity: demand.RequiredQuantity, PurchasedQuantity: demand.RequiredQuantity,
		UnitPrice: chosen.UnitPrice, ExtendedPrice: extended, Currency: currency, PriceBreak: chosen.Quantity,
		PricingStrategy: "JLCPCB component-cost estimate; assembly charges excluded", OrderPlan: product.Code,
		StockVerified: true,
		Legs: []procurement.PurchaseLeg{{FamilyID: product.Code, PurchasedQuantity: demand.RequiredQuantity,
			UnitPrice: chosen.UnitPrice, ExtendedPrice: extended, Currency: currency, PriceBreak: chosen.Quantity,
			PricingStrategy: "component-cost estimate", StockVerified: true}},
	}
	// The SDK omits order constraints; older responses also omit manufacturer.
	// An exact model string alone cannot prove a safe purchase. A human can
	// approve the returned MPN and pin its C-code via the existing resolutions.
	return offer, "review", "JLCPCB_REVIEW_REQUIRED", "verify manufacturer identity and assembly order constraints, then approve the exact JLCPCB C-code; estimate excludes assembly charges"
}

func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.String()
}
