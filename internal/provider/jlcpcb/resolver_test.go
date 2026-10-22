// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/jihlenburg/bom-builder/internal/procurement"
)

func fixtureProduct(t *testing.T) Product {
	t.Helper()
	var payload struct {
		Data struct {
			Products []Product `json:"componentDetailResponseVOList"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(detailFixture), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Data.Products[0]
}

func TestAssemblyEvidenceNeverInventsManufacturerOrOrderability(t *testing.T) {
	demand := procurement.Demand{PartNumber: "GZ1608D601TF", Manufacturer: "Sunlord", RequiredQuantity: 10, Package: "0603"}
	for _, tc := range []struct {
		name                   string
		mutate                 func(*Product)
		currency, status, code string
		plan                   bool
	}{
		{"estimate", func(*Product) {}, "USD", "review", "JLCPCB_REVIEW_REQUIRED", true},
		{"reported manufacturer", func(p *Product) { p.Manufacturer = "Sunlord" }, "USD", "review", "JLCPCB_REVIEW_REQUIRED", true},
		{"different manufacturer", func(p *Product) { p.Manufacturer = "Other manufacturer" }, "USD", "review", "MANUFACTURER_REVIEW_REQUIRED", false},
		{"no currency", func(*Product) {}, "", "review", "PRICE_CURRENCY_REQUIRED", false},
		{"stock unknown", func(p *Product) { p.Stock = nil }, "USD", "stock_unknown", "STOCK_UNKNOWN", false},
		{"shortage", func(p *Product) { n := 9; p.Stock = &n }, "USD", "shortage", "INSUFFICIENT_STOCK", false},
		{"not eligible", func(p *Product) { b := false; p.AssemblyEligible = &b }, "USD", "unavailable", "NOT_ASSEMBLY_ELIGIBLE", false},
		{"unknown eligibility", func(p *Product) { p.AssemblyEligible = nil }, "USD", "review", "ASSEMBLY_ELIGIBILITY_UNKNOWN", false},
		{"package mismatch", func(p *Product) { p.Package = "0402" }, "USD", "review", "PACKAGE_REVIEW_REQUIRED", false},
		{"finite price range", func(p *Product) { p.Prices = p.Prices[:1] }, "USD", "unavailable", "PRICE_UNAVAILABLE", false},
		{"zero price", func(p *Product) { p.Prices[1].UnitPrice = "0" }, "USD", "unavailable", "PRICE_UNAVAILABLE", false},
		{"missing price upper bound", func(p *Product) { p.Prices[1].End = nil }, "USD", "unavailable", "PRICE_UNAVAILABLE", false},
		{"overlapping prices", func(p *Product) { p.Prices = append(p.Prices, p.Prices[1]) }, "USD", "unavailable", "INVALID_PROVIDER_PRICE", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixtureProduct(t)
			tc.mutate(&p)
			offer, status, code, _ := normalizeOffer(p, demand, tc.currency)
			if status != tc.status || code != tc.code || (offer.CandidatePlan != nil) != tc.plan {
				t.Fatalf("%s %s %+v", status, code, offer)
			}
			if offer.SelectedPlan != nil || !offer.ReviewRequired || offer.Manufacturer != p.Manufacturer {
				t.Fatal("unsafe identity or purchase plan")
			}
			if tc.plan && offer.CandidatePlan.ExtendedPrice.String() != "0.199990" {
				t.Fatal(offer.CandidatePlan)
			}
			if offer.Assembly == nil || offer.Assembly.PricingScope != "components_only" {
				t.Fatal("missing assembly scope")
			}
		})
	}
}

func TestMPNIndexAndDirectCodeLookup(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == libraryPath {
			fmt.Fprint(w, `{"code":200,"data":{"componentLibraryInfoVOS":[{"componentCode":"C1002","componentModel":"GZ1608D601TF"}]}}`)
		} else {
			fmt.Fprint(w, detailFixture)
		}
	})
	path := filepath.Join(t.TempDir(), "catalog.sqlite3")
	r, _ := NewResolver(c, path)
	d := procurement.Demand{PartNumber: "GZ1608D601TF", Manufacturer: "Sunlord", RequiredQuantity: 1}
	if _, err := r.Lookup(context.Background(), d); err == nil {
		t.Fatal("MPN lookup accepted missing catalog")
	}
	d.PartNumber = "C1002"
	if got, err := r.Lookup(context.Background(), d); err != nil || got.Status != "review" {
		t.Fatalf("direct lookup %+v %v", got, err)
	}
	if _, err := c.SyncCatalog(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	d.PartNumber = "gz1608d601tf"
	if got, err := r.Lookup(context.Background(), d); err != nil || got.Offer == nil || got.Offer.DistributorPartNumber != "C1002" {
		t.Fatalf("MPN lookup %+v %v", got, err)
	}
	d.PartNumber = "GZ1608D601T"
	before := c.RequestCount()
	if got, err := r.Lookup(context.Background(), d); err != nil || got.Status != "not_found" || c.RequestCount() != before {
		t.Fatalf("prefix matched %+v %v", got, err)
	}
}
