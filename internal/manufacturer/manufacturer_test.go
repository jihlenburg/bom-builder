// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package manufacturer

import "testing"

func TestMatchPositiveAndNegativePairsBothOrders(t *testing.T) {
	t.Parallel()
	positive := [][2]string{
		{"NXP", "NXP USA Inc."},
		{"NXP", "NXP Semiconductors"},
		{"Murata", "Murata Electronics"},
		{"TDK", "TDK Corporation"},
		{"Vishay", "Vishay Dale"},
		{"Vishay", "Vishay / Dale"},
		{"ROHM", "Rohm Semiconductor"},
		{"Nexperia", "Nexperia USA Inc."},
		{"Diodes", "Diodes Incorporated"},
		{"KOA", "KOA Speer Electronics, Inc."},
		{"AVX", "KYOCERA AVX"},
		{"TI", "Texas Instruments"},
		{"ON Semiconductor", "onsemi"},
		{"Littelfuse", "Littelfuse Inc."},
		{"Infineon", "Infineon Technologies"},
		{"ST", "STMicroelectronics"},
		{"Würth Elektronik", "Wurth Elektronik"},
		{"Panasonic", "Panasonic Electronic Components"},
		{"JST", "JST Sales America Inc."},
		{"TE", "TE Connectivity"},
	}
	for _, pair := range positive {
		if !Match(pair[0], pair[1]) {
			t.Errorf("Match(%q, %q) = false, want true", pair[0], pair[1])
		}
		if !Match(pair[1], pair[0]) {
			t.Errorf("Match(%q, %q) = false, want true", pair[1], pair[0])
		}
	}

	negative := [][2]string{
		{"onsemi", "On Shore Technology Inc."},
		{"TI", "TE Connectivity"},
		{"ST", "Stackpole Electronics"},
		{"NXP", "Nexperia"},
		{"Vishay", "Vicor"},
		{"Intel", "Intelligent Memory"},
		{"KOA", "KEMET"},
		{"Murata", "Murrelektronik"},
	}
	for _, pair := range negative {
		if Match(pair[0], pair[1]) {
			t.Errorf("Match(%q, %q) = true, want false", pair[0], pair[1])
		}
		if Match(pair[1], pair[0]) {
			t.Errorf("Match(%q, %q) = true, want false", pair[1], pair[0])
		}
	}
}

func TestMatchEdgeCases(t *testing.T) {
	t.Parallel()
	if Match("", "NXP") || Match("NXP", "") || Match("Inc.", "NXP") {
		t.Fatal("empty or stop-word-only input matched")
	}
	if Match("GE", "GE Sensing") || Match("GE Sensing", "GE") {
		t.Fatal("unaliased two-character name matched a longer name")
	}
	if !Match("GE", "GE") {
		t.Fatal("identical short canonical names did not match")
	}
	if !Match("JST Sales", "JST Sales America Inc.") {
		t.Fatal("contiguous whole-word run did not match")
	}
	if Match("JST America", "JST Sales America Inc.") {
		t.Fatal("non-contiguous words matched")
	}
	if got := FoldDiacritics("Würth Elektronik"); got != "Wurth Elektronik" {
		t.Fatalf("FoldDiacritics = %q, want %q", got, "Wurth Elektronik")
	}
}
