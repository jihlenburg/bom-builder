// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import "encoding/json"

// The official component contracts are linked in README's JLCPCB section.
type Component struct {
	Code    string `json:"componentCode"`
	Model   string `json:"componentModel"`
	Package string `json:"componentSpecification"`
}

type LibraryPage struct {
	Components []Component `json:"componentLibraryInfoVOS"`
	LastKey    string      `json:"lastKey"`
}

type Product struct {
	Component
	Manufacturer     string       `json:"componentBrandEn"`
	LibraryType      string       `json:"libraryType"`
	Description      string       `json:"description"`
	Category         string       `json:"secondTypeName"`
	DatasheetURL     string       `json:"datasheetUrl"`
	Stock            *int         `json:"stockCount"`
	AssemblyEligible *bool        `json:"assemblyComponentFlag"`
	Prices           []PriceRange `json:"priceRanges"`
}

type PriceRange struct {
	Start     int         `json:"startQuantity"`
	End       *int        `json:"endQuantity"`
	UnitPrice json.Number `json:"unitPrice"`
}
