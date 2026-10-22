// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"io"
	"time"

	"github.com/jihlenburg/bom-builder/internal/contract"
	"github.com/jihlenburg/bom-builder/internal/provider"
)

func runProviderSync(args []string, stdout io.Writer, pretty bool) int {
	remaining, name, found, err := consumeValueFlag(args, "--providers")
	if err != nil {
		return emitError(stdout, "providers sync", "INVALID_ARGUMENT", err.Error(), contract.ExitInput, pretty)
	}
	definition, exists := provider.ByName(name)
	if !found || !exists || definition.SyncCatalog == nil {
		return emitError(stdout, "providers sync", "INVALID_ARGUMENT", "select one catalog provider with --providers jlcpcb", contract.ExitInput, pretty)
	}
	remaining, raw, hasDeadline, err := consumeValueFlag(remaining, "--deadline")
	if err != nil {
		return emitError(stdout, "providers sync", "INVALID_ARGUMENT", err.Error(), contract.ExitInput, pretty)
	}
	if len(remaining) != 0 {
		return emitUnexpected(stdout, "providers sync", remaining, pretty)
	}
	deadline := 30 * time.Minute
	if hasDeadline {
		deadline, err = time.ParseDuration(raw)
		if err != nil || deadline < time.Second || deadline > 24*time.Hour {
			return emitError(stdout, "providers sync", "INVALID_DEADLINE", "catalog sync deadline must be a duration between 1s and 24h", contract.ExitInput, pretty)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	capability := definition.SyncCatalog(ctx, definition.Capability())
	exitCode, status := contract.ExitOK, "ok"
	if capability.Status == "failed" {
		exitCode, status = contract.ExitProvider, "failed"
		if capability.ErrorCode == "CONFIGURATION_ERROR" {
			exitCode = contract.ExitInput
		}
	}
	envelope := contract.ProviderDiscoveryEnvelope{SchemaVersion: contract.SchemaVersion, Status: status,
		ExitCode: exitCode, Live: true, Providers: []contract.ProviderCapability{capability}}
	return emitJSONWithExit(stdout, envelope, pretty, exitCode)
}
