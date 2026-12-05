// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package lookupcache

import "testing"

func TestAdapterVersionsReflectSharedManufacturerMatcher(t *testing.T) {
	t.Parallel()
	expected := map[string]string{
		"mouser":  "mouser-normalized-v3",
		"digikey": "digikey-normalized-v3",
		"farnell": "farnell-normalized-v2",
	}
	for provider, want := range expected {
		if got := AdapterVersion(provider); got != want {
			t.Errorf("AdapterVersion(%q) = %q, want %q", provider, got, want)
		}
	}
}

func TestJLCPCBContextSeparatesAccountCurrencyAndCatalogButNotSecrets(t *testing.T) {
	context := map[string]string{
		"JLCPCB_APP_ID": "test-app", "JLCPCB_PRICE_CURRENCY": "USD",
		"BOM_BUILDER_JLCPCB_API_BASE_URL": "https://open.jlcpcb.com",
		"BOM_BUILDER_JLCPCB_CATALOG_DB":   "",
	}
	for key, value := range context {
		t.Setenv(key, value)
	}
	t.Setenv("JLCPCB_ACCESS_KEY", "test-access")
	t.Setenv("JLCPCB_SECRET_KEY", "test-secret")
	original := ProviderContextHash("jlcpcb")
	t.Setenv("JLCPCB_ACCESS_KEY", "")
	t.Setenv("JLCPCB_SECRET_KEY", "")
	if ProviderContextHash("jlcpcb") != original {
		t.Fatal("offline cache context depends on credentials")
	}
	for key, value := range context {
		t.Setenv(key, "different")
		if ProviderContextHash("jlcpcb") == original {
			t.Fatalf("cache context ignores %s", key)
		}
		t.Setenv(key, value)
	}
}
