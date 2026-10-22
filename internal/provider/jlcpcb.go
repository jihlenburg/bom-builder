// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package provider

import (
	"context"
	"strings"
	"time"

	"github.com/jihlenburg/bom-builder/internal/contract"
	"github.com/jihlenburg/bom-builder/internal/provider/jlcpcb"
)

func checkJLCPCB(ctx context.Context, capability contract.ProviderCapability) contract.ProviderCapability {
	return runJLCPCB(ctx, capability, false)
}

func syncJLCPCB(ctx context.Context, capability contract.ProviderCapability) contract.ProviderCapability {
	return runJLCPCB(ctx, capability, true)
}

func runJLCPCB(ctx context.Context, capability contract.ProviderCapability, sync bool) contract.ProviderCapability {
	capability.Live = true
	client, err := jlcpcb.NewFromEnvironment()
	if err != nil {
		capability.Status, capability.ErrorCode, capability.ErrorMessage = "failed", "CONFIGURATION_ERROR", err.Error()
		return capability
	}
	started := time.Now()
	count := 0
	if sync {
		var path string
		path, err = jlcpcb.CatalogPath()
		if err == nil {
			count, err = client.SyncCatalog(ctx, path)
		}
	} else {
		var products []jlcpcb.Product
		products, err = client.Details(ctx, []string{"C1002"})
		count = len(products)
		if err == nil && (count == 0 || strings.TrimSpace(products[0].Model) == "") {
			err = &jlcpcb.Error{Kind: "empty_result", Message: "representative C1002 detail lookup returned no identified product"}
		}
		if err == nil {
			capability.Details.MatchedPartNumber = products[0].Model
		}
	}
	latency := time.Since(started).Milliseconds()
	capability.LatencyMS, capability.RequestCount = &latency, client.RequestCount()
	if err != nil {
		capability.Status, capability.ErrorCode, capability.ErrorMessage = "failed", providerErrorCode(err), err.Error()
		return capability
	}
	capability.Status, capability.Details.ResultCount = "ok", &count
	return capability
}
