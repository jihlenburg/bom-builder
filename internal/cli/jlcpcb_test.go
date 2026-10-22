// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jihlenburg/bom-builder/internal/contract"
)

func TestJLCPCBOnlySyncPriceAndCredentialFreeCache(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var calls, otherCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "getComponentLibraryList") {
			fmt.Fprint(w, `{"code":200,"successful":true,"data":{"componentLibraryInfoVOS":[{"componentCode":"C1002","componentModel":"GZ1608D601TF"}]}}`)
		} else if strings.HasSuffix(r.URL.Path, "getComponentDetailByCode") {
			fmt.Fprint(w, `{"code":200,"data":[{"componentCode":"C1002","componentModel":"GZ1608D601TF","componentBrandEn":"Sunlord","componentSpecification":"0603","stockCount":5000,"assemblyComponentFlag":true,"libraryType":"Basic","priceRanges":[{"startQuantity":1,"endQuantity":-1,"unitPrice":0.02}]}]}`)
		} else {
			t.Error("unexpected JLCPCB request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { otherCalls.Add(1); w.WriteHeader(500) }))
	defer other.Close()
	t.Setenv("JLCPCB_APP_ID", "test-app")
	t.Setenv("JLCPCB_ACCESS_KEY", "test-access")
	t.Setenv("JLCPCB_SECRET_KEY", "test-secret")
	t.Setenv("JLCPCB_PRICE_CURRENCY", "USD")
	t.Setenv("BOM_BUILDER_JLCPCB_API_BASE_URL", server.URL)
	t.Setenv("BOM_BUILDER_JLCPCB_CATALOG_DB", filepath.Join(dir, "catalog.sqlite3"))
	t.Setenv("MOUSER_API_KEY", "other-key")
	t.Setenv("MOUSER_API_KEYS", "")
	t.Setenv("BOM_BUILDER_MOUSER_API_URL", other.URL)
	run := func(args []string, input string) (int, []byte) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := Run(args, strings.NewReader(input), &out, &stderr)
		if stderr.Len() != 0 || !json.Valid(out.Bytes()) {
			t.Fatalf("invalid output: %s %s", out.String(), stderr.String())
		}
		return code, out.Bytes()
	}
	code, data := run([]string{"providers", "sync", "--providers", "jlcpcb", "--deadline", "2h", "--pretty"}, "")
	if code != 0 {
		t.Fatal(string(data))
	}
	var sync contract.ProviderDiscoveryEnvelope
	json.Unmarshal(data, &sync)
	if len(sync.Providers) != 1 || sync.Providers[0].Details.ResultCount == nil || *sync.Providers[0].Details.ResultCount != 1 {
		t.Fatal(string(data))
	}
	bom := `{"design":"test","parts":[{"part_number":"GZ1608D601TF","manufacturer":"Sunlord","quantity":10},{"part_number":"MISSING","manufacturer":"Sunlord","quantity":1}]}`
	code, data = run([]string{"price", "-", "--units", "1", "--providers", "jlcpcb", "--cache-policy", "off"}, bom)
	var price contract.PricingEnvelope
	json.Unmarshal(data, &price)
	if code != contract.ExitIncomplete || len(price.Run.Providers) != 1 || price.Run.Providers[0].Name != "jlcpcb" || len(price.Parts) != 2 || price.Summary.ReviewCount != 1 || price.Summary.NotFoundCount != 1 {
		t.Fatal(string(data))
	}
	if otherCalls.Load() != 0 || calls.Load() != 2 {
		t.Fatalf("unexpected provider requests: jlc=%d other=%d", calls.Load(), otherCalls.Load())
	}
	if price.Parts[0].Offer.CandidatePlan == nil || price.Parts[0].Offer.SelectedPlan != nil || price.Summary.TotalCost != nil {
		t.Fatal("review estimate was selected", string(data))
	}
	args := []string{"lookup", "GZ1608D601TF", "--manufacturer", "Sunlord", "--providers", "jlcpcb", "--cache-db", filepath.Join(dir, "lookups.sqlite3"), "--cache-policy", "prefer"}
	code, data = run(args, "")
	if code != contract.ExitIncomplete {
		t.Fatal(string(data))
	}
	before := calls.Load()
	t.Setenv("JLCPCB_ACCESS_KEY", "")
	t.Setenv("JLCPCB_SECRET_KEY", "")
	args[len(args)-1] = "only"
	code, data = run(args, "")
	if code != contract.ExitIncomplete || calls.Load() != before {
		t.Fatal("cache-only lookup contacted provider", string(data))
	}
	json.Unmarshal(data, &price)
	if price.Parts[0].Offer == nil || price.Parts[0].Offer.Assembly == nil || price.Parts[0].Offer.Assembly.LibraryType != "Basic" {
		t.Fatal("cache lost assembly evidence", string(data))
	}
}

func TestJLCPCBSyncRejectsMissingCredentialsAndInvalidFlags(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("JLCPCB_APP_ID", "")
	t.Setenv("JLCPCB_ACCESS_KEY", "")
	t.Setenv("JLCPCB_SECRET_KEY", "")
	for _, args := range [][]string{
		{"providers", "sync"}, {"providers", "sync", "--providers", "mouser"},
		{"providers", "sync", "--providers", "jlcpcb", "--deadline", "0s"},
		{"providers", "sync", "--providers", "jlcpcb", "--deadline", "25h"},
		{"providers", "sync", "--providers", "jlcpcb", "--typo"},
		{"providers", "sync", "--providers", "jlcpcb"},
	} {
		var out bytes.Buffer
		if code := Run(args, strings.NewReader(""), &out, &bytes.Buffer{}); code != contract.ExitInput {
			t.Fatalf("%v: %d %s", args, code, out.String())
		}
	}
	var out bytes.Buffer
	if code := Run([]string{"lookup", "C1002", "--manufacturer", "Sunlord", "--providers", "jlcpcb", "--cache-policy", "off"}, strings.NewReader(""), &out, &bytes.Buffer{}); code != contract.ExitProvider || !strings.Contains(out.String(), "PROVIDER_CONFIGURATION_ERROR") {
		t.Fatalf("missing lookup credentials: %d %s", code, out.String())
	}
}
