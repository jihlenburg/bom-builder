// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

// Package manufacturer normalizes and matches electronic component manufacturer names.
package manufacturer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var diacriticFold = map[rune]string{
	'ä': "a", 'ö': "o", 'ü': "u", 'Ä': "A", 'Ö': "O", 'Ü': "U",
	'ß': "ss",
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'å': "a",
	'À': "A", 'Á': "A", 'Â': "A", 'Ã': "A", 'Å': "A",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e",
	'È': "E", 'É': "E", 'Ê': "E", 'Ë': "E",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i",
	'Ì': "I", 'Í': "I", 'Î': "I", 'Ï': "I",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ø': "o",
	'Ò': "O", 'Ó': "O", 'Ô': "O", 'Õ': "O", 'Ø': "O",
	'ù': "u", 'ú': "u", 'û': "u",
	'Ù': "U", 'Ú': "U", 'Û': "U",
	'ñ': "n", 'Ñ': "N", 'ç': "c", 'Ç': "C",
	'ý': "y", 'Ý': "Y", 'æ': "ae", 'Æ': "AE",
	'š': "s", 'Š': "S", 'ž': "z", 'Ž': "Z",
	'č': "c", 'Č': "C", 'ć': "c", 'Ć': "C",
	'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D",
}

var canonicalAliases = map[string]string{
	"ti":                     "texas instruments",
	"te":                     "te connectivity",
	"nxp usa":                "nxp",
	"onsemi":                 "on",
	"on":                     "on",
	"diodes":                 "diodes",
	"adi":                    "analog devices",
	"maxim integrated":       "analog devices",
	"st":                     "stmicroelectronics",
	"yageo":                  "yageo",
	"vishay general":         "vishay",
	"vishay intertechnology": "vishay",
	"vishay dale":            "vishay",
	"vishay beyschlag":       "vishay",
}

// FoldDiacritics maps common Latin letters with diacritics to their ASCII base
// form. Distributor catalogs index manufacturers in ASCII, so a BOM with
// diacritics ("Würth Elektronik") still matches.
func FoldDiacritics(text string) string {
	var out strings.Builder
	for _, character := range text {
		if replacement, exists := diacriticFold[character]; exists {
			out.WriteString(replacement)
			continue
		}
		out.WriteRune(character)
	}
	return out.String()
}

// Canonical returns the normalized lowercase manufacturer name after folding
// diacritics, dropping corporate stop words, and applying explicit aliases.
func Canonical(name string) string {
	var words []string
	var current strings.Builder
	flush := func() {
		if current.Len() == 0 {
			return
		}
		word := current.String()
		current.Reset()
		switch word {
		case "inc", "incorporated", "corp", "corporation", "company", "co",
			"ltd", "limited", "technologies", "technology", "semiconductor",
			"semiconductors", "electronics", "electronic", "elektronik":
			return
		}
		words = append(words, word)
	}
	for _, character := range strings.ToLower(FoldDiacritics(name)) {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			current.WriteRune(character)
		} else {
			flush()
		}
	}
	flush()
	normalized := strings.Join(words, " ")
	if alias, exists := canonicalAliases[normalized]; exists {
		return alias
	}
	return normalized
}

// Match reports whether input and candidate name the same manufacturer.
// Equal canonical names match. Otherwise the shorter canonical name must have
// at least 3 characters and appear as a contiguous run of whole words in the
// longer one. One- and two-character names match longer names only through
// explicit aliases in Canonical.
func Match(input, candidate string) bool {
	left := Canonical(input)
	right := Canonical(candidate)
	if left == "" || right == "" {
		return false
	}
	if left == right {
		return true
	}
	shorter, longer := left, right
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	if utf8.RuneCountInString(shorter) < 3 {
		return false
	}
	return containsWholeWords(strings.Fields(longer), strings.Fields(shorter))
}

func containsWholeWords(longer, shorter []string) bool {
	if len(shorter) == 0 || len(shorter) > len(longer) {
		return false
	}
	limit := len(longer) - len(shorter)
	for start := 0; start <= limit; start++ {
		matched := true
		for offset := range shorter {
			if longer[start+offset] != shorter[offset] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
