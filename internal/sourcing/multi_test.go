// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package sourcing

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jihlenburg/bom-builder/internal/fx"
	"github.com/jihlenburg/bom-builder/internal/money"
	"github.com/jihlenburg/bom-builder/internal/procurement"
)

type fixedResolver struct {
	part procurement.SourcedPart
	err  error
}

func (resolver fixedResolver) Lookup(
	_ context.Context,
	_ procurement.Demand,
) (procurement.SourcedPart, error) {
	return resolver.part, resolver.err
}

func TestMultiResolverSelectsCheapestComparableSafePlan(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	mouser := pricedProviderPart(t, demand, "mouser", "10.00", "EUR")
	digikey := pricedProviderPart(t, demand, "digikey", "9.50", "EUR")
	resolver, err := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: mouser}},
		{Name: "digikey", Resolver: fixedResolver{part: digikey}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "priced" || result.Offer == nil ||
		result.Offer.Provider != "digikey" || len(result.Offers) != 2 {
		t.Fatalf("unexpected result: %#v", result)
	}
	for _, offer := range result.Offers {
		if offer.Provider == "mouser" && offer.SelectedPlan != nil {
			t.Fatal("losing provider retained selected plan")
		}
	}
}

func TestMultiResolverFallbackClearsSelectedPlans(t *testing.T) {
	t.Parallel()
	// A misbehaving adapter can attach a SelectedPlan to a non-priced
	// result; the fallback path must strip it, or downstream consumers
	// (alternatives ranking scans offers for any SelectedPlan) would use
	// an unsafe plan from a shortage line.
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	part := pricedProviderPart(t, demand, "mouser", "10.00", "EUR")
	part.Status = "shortage"
	part.IssueCode = "INSUFFICIENT_STOCK"
	resolver, err := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: part}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "shortage" {
		t.Fatalf("unexpected status: %#v", result)
	}
	if result.Offer != nil && result.Offer.SelectedPlan != nil {
		t.Fatal("fallback offer retained a selected plan")
	}
	for _, offer := range result.Offers {
		if offer.SelectedPlan != nil {
			t.Fatal("fallback offers retained a selected plan")
		}
	}
}

func TestMultiResolverRefusesCrossCurrencyComparison(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	resolver, _ := NewMultiResolver([]ProviderResolver{
		{
			Name: "mouser",
			Resolver: fixedResolver{
				part: pricedProviderPart(t, demand, "mouser", "10", "EUR"),
			},
		},
		{
			Name: "digikey",
			Resolver: fixedResolver{
				part: pricedProviderPart(t, demand, "digikey", "9", "USD"),
			},
		},
	})
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "unavailable" ||
		result.IssueCode != "CURRENCY_CONVERSION_REQUIRED" ||
		result.Offer != nil {
		t.Fatalf("mixed currencies were compared: %#v", result)
	}
}

func TestMultiResolverConvertsPlansBeforeComparing(t *testing.T) {
	t.Parallel()
	// With dated quotes the cheapest plan is decided on converted value,
	// not on the raw number: 8.50 USD at 1.10 USD per EUR is 7.727272 EUR
	// and beats 8.00 EUR, which a currency-blind numeric comparison would
	// have picked instead.
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	resolver, err := NewMultiResolverWithFX(
		[]ProviderResolver{
			{
				Name: "mouser",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "mouser", "8.00", "EUR"),
				},
			},
			{
				Name: "digikey",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "digikey", "8.50", "USD"),
				},
			},
		},
		&CurrencyConversion{Target: "EUR", Table: testQuoteTable(t)},
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "priced" || result.Offer == nil ||
		result.Offer.Provider != "digikey" {
		t.Fatalf("conversion did not decide the comparison: %#v", result)
	}
	// Conversion decides the ranking only. The selected plan keeps the
	// currency the provider actually charges in, so the order stays
	// payable as quoted.
	if result.Offer.SelectedPlan.Currency != "USD" ||
		result.Offer.SelectedPlan.ExtendedPrice.String() != "8.500000" {
		t.Fatalf("selected plan was rewritten: %#v", result.Offer.SelectedPlan)
	}
	for _, offer := range result.Offers {
		if offer.Provider == "mouser" && offer.SelectedPlan != nil {
			t.Fatal("losing provider retained selected plan")
		}
	}
}

func TestMultiResolverFailsExplicitlyWhenAPlanCurrencyIsNotQuoted(t *testing.T) {
	t.Parallel()
	// An unconvertible plan cannot be proven more expensive than the
	// others, so comparing the remainder could select a worse plan. Fail
	// closed instead, the same way converted totals do.
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	resolver, _ := NewMultiResolverWithFX(
		[]ProviderResolver{
			{
				Name: "mouser",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "mouser", "8.00", "EUR"),
				},
			},
			{
				Name: "farnell",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "farnell", "7.00", "GBP"),
				},
			},
		},
		&CurrencyConversion{Target: "EUR", Table: testQuoteTable(t)},
	)
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "unavailable" ||
		result.IssueCode != "FX_CONVERSION_FAILED" ||
		result.Offer != nil {
		t.Fatalf("unquoted currency was compared anyway: %#v", result)
	}
	for _, offer := range result.Offers {
		if offer.SelectedPlan != nil {
			t.Fatalf("failed comparison left a selected plan: %#v", offer)
		}
	}
}

func TestMultiResolverComparesOneCurrencyWithoutQuotes(t *testing.T) {
	t.Parallel()
	// Plans that already share a currency need no quote at all, even
	// when a conversion is configured and the table cannot price that
	// currency. Requiring a quote here would fail lines that never
	// needed converting.
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	resolver, _ := NewMultiResolverWithFX(
		[]ProviderResolver{
			{
				Name: "mouser",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "mouser", "9.00", "GBP"),
				},
			},
			{
				Name: "farnell",
				Resolver: fixedResolver{
					part: pricedProviderPart(t, demand, "farnell", "7.00", "GBP"),
				},
			},
		},
		&CurrencyConversion{Target: "EUR", Table: testQuoteTable(t)},
	)
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "priced" || result.Offer == nil ||
		result.Offer.Provider != "farnell" {
		t.Fatalf("same-currency comparison required a quote: %#v", result)
	}
}

// testQuoteTable is a dated EUR-based table quoting only USD, so tests
// can exercise both a convertible and an unquoted currency.
func testQuoteTable(t *testing.T) fx.Table {
	t.Helper()
	rate, err := money.Parse("1.10")
	if err != nil {
		t.Fatal(err)
	}
	table, err := fx.NewTable("ecb", "2026-08-13", "EUR", map[string]money.Decimal{
		"USD": rate,
	})
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func TestMultiResolverKeepsHealthyProviderWhenAnotherDegrades(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{PartNumber: "A", RequiredQuantity: 100}
	healthy := pricedProviderPart(t, demand, "mouser", "10", "EUR")
	resolver, _ := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: healthy}},
		{Name: "digikey", Resolver: fixedResolver{err: errors.New("authentication failed")}},
	})
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "priced" || result.Offer.Provider != "mouser" ||
		result.IssueCode != "PROVIDER_DEGRADED" {
		t.Fatalf("unexpected degraded result: %#v", result)
	}
}

func TestMultiResolverFallbackRetainsRejectedProviderMatches(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{
		PartNumber: "MFS2323BMBCAEP", Manufacturer: "NXP", RequiredQuantity: 100,
	}
	shortage := procurement.SourcedPart{
		Demand:       demand,
		Status:       "shortage",
		IssueCode:    "INSUFFICIENT_STOCK",
		IssueMessage: "Mouser stock cannot cover the required quantity",
	}
	mismatch := procurement.SourcedPart{
		Demand:       demand,
		Status:       "not_found",
		IssueCode:    "MANUFACTURER_MISMATCH",
		IssueMessage: `Digi-Key returned a different manufacturer: "NXP USA Inc."`,
	}
	resolver, err := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: shortage}},
		{Name: "digikey", Resolver: fixedResolver{part: mismatch}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "shortage" || result.IssueCode != "INSUFFICIENT_STOCK" {
		t.Fatalf("unexpected status or code: %#v", result)
	}
	want := `digikey: MANUFACTURER_MISMATCH: Digi-Key returned a different manufacturer: "NXP USA Inc."`
	if !strings.Contains(result.IssueMessage, want) {
		t.Fatalf("IssueMessage = %q, missing %q", result.IssueMessage, want)
	}
}

func TestMultiResolverPricedReportsRejectedMatchesWithoutChangingExitCode(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{
		PartNumber: "MFS2323BMBCAEP", Manufacturer: "NXP", RequiredQuantity: 100,
	}
	priced := pricedProviderPart(t, demand, "mouser", "10.00", "EUR")
	mismatch := procurement.SourcedPart{
		Demand:       demand,
		Status:       "not_found",
		IssueCode:    "MANUFACTURER_MISMATCH",
		IssueMessage: `Digi-Key returned a different manufacturer: "Other Corp"`,
	}
	resolver, err := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: priced}},
		{Name: "digikey", Resolver: fixedResolver{part: mismatch}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sourced, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if sourced.Status != "priced" || sourced.Offer == nil ||
		sourced.Offer.Provider != "mouser" ||
		sourced.Offer.SelectedPlan == nil {
		t.Fatalf("selected offer changed: %#v", sourced)
	}
	if sourced.IssueCode != "PROVIDER_MATCH_REJECTED" {
		t.Fatalf("IssueCode = %q, want PROVIDER_MATCH_REJECTED", sourced.IssueCode)
	}
	want := `digikey: MANUFACTURER_MISMATCH: Digi-Key returned a different manufacturer: "Other Corp"`
	if sourced.IssueMessage != want {
		t.Fatalf("IssueMessage = %q, want %q", sourced.IssueMessage, want)
	}

	outcome := Source(context.Background(), resolver, []procurement.Demand{demand}, 1)
	if outcome.ExitCode != 0 || outcome.Status != "complete" ||
		outcome.Summary.PricedCount != 1 {
		t.Fatalf("rejected match changed sourcing exit code or status: %#v", outcome)
	}
	if len(outcome.Warnings) != 1 ||
		outcome.Warnings[0].Code != "PROVIDER_MATCH_REJECTED" {
		t.Fatalf("expected PROVIDER_MATCH_REJECTED warning, got %#v", outcome.Warnings)
	}
}

func TestMultiResolverAppendsRejectedMatchesAfterDegradedErrorAndDoesNotDuplicateSelectedMismatch(t *testing.T) {
	t.Parallel()
	demand := procurement.Demand{PartNumber: "A", Manufacturer: "NXP", RequiredQuantity: 10}
	priced := pricedProviderPart(t, demand, "mouser", "10.00", "EUR")
	partMismatch := procurement.SourcedPart{
		Demand:       demand,
		Status:       "not_found",
		IssueCode:    "PART_NUMBER_MISMATCH",
		IssueMessage: `TI Store returned an unrelated product identifier: "OTHER-1"`,
	}
	resolver, _ := NewMultiResolver([]ProviderResolver{
		{Name: "mouser", Resolver: fixedResolver{part: priced}},
		{Name: "farnell", Resolver: fixedResolver{err: errors.New("gateway timeout")}},
		{Name: "ti", Resolver: fixedResolver{part: partMismatch}},
	})
	result, err := resolver.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if result.IssueCode != "PROVIDER_DEGRADED" {
		t.Fatalf("IssueCode = %q, want PROVIDER_DEGRADED", result.IssueCode)
	}
	want := `farnell: gateway timeout; ti: PART_NUMBER_MISMATCH: TI Store returned an unrelated product identifier: "OTHER-1"`
	if result.IssueMessage != want {
		t.Fatalf("IssueMessage = %q, want %q", result.IssueMessage, want)
	}

	solo, _ := NewMultiResolver([]ProviderResolver{
		{Name: "ti", Resolver: fixedResolver{part: partMismatch}},
	})
	soloResult, err := solo.Lookup(context.Background(), demand)
	if err != nil {
		t.Fatal(err)
	}
	if soloResult.IssueCode != "PART_NUMBER_MISMATCH" ||
		soloResult.IssueMessage != partMismatch.IssueMessage {
		t.Fatalf("selected mismatch was duplicated: %#v", soloResult)
	}
}

func TestMultiResolverRejectsInvalidPricedProviderContract(t *testing.T) {
	t.Parallel()
	resolver, err := NewMultiResolver([]ProviderResolver{{
		Name: "broken",
		Resolver: fixedResolver{part: procurement.SourcedPart{
			Status: "priced",
			Offer:  &procurement.Offer{Provider: "broken"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolver.Lookup(context.Background(), procurement.Demand{
		PartNumber: "ABC", Manufacturer: "Acme", RequiredQuantity: 10,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid priced-result contract") {
		t.Fatalf("invalid provider contract was accepted: %v", err)
	}
}

func pricedProviderPart(
	t *testing.T,
	demand procurement.Demand,
	provider, total, currency string,
) procurement.SourcedPart {
	t.Helper()
	amount, err := money.Parse(total)
	if err != nil {
		t.Fatal(err)
	}
	plan := &procurement.PurchasePlan{
		RequiredQuantity:  demand.RequiredQuantity,
		PurchasedQuantity: demand.RequiredQuantity,
		ExtendedPrice:     amount,
		Currency:          currency,
		StockVerified:     true,
	}
	offer := &procurement.Offer{
		Provider:              provider,
		DistributorPartNumber: provider + "-sku",
		MatchMethod:           "exact",
		CandidatePlan:         plan,
		SelectedPlan:          plan,
	}
	return procurement.SourcedPart{
		Demand: demand, Status: "priced", Offer: offer, CandidateCount: 1,
	}
}
