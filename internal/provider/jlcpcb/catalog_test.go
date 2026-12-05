// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCatalogSyncIsAtomicAndDetectsRepeatedCursor(t *testing.T) {
	mode := "initial"
	cancelSync := func() {}
	c := newTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			LastKey  string `json:"lastKey"`
			PageSize int    `json:"pageSize"`
		}
		json.NewDecoder(req.Body).Decode(&body)
		if req.URL.Path != libraryPath || body.PageSize != 100 {
			t.Error("wrong catalog request")
		}
		if mode == "empty" {
			fmt.Fprint(w, `{"code":200,"data":{"componentLibraryInfoVOS":[]}}`)
			return
		}
		if body.LastKey == "" {
			fmt.Fprint(w, `{"code":200,"data":{"componentLibraryInfoVOS":[{"componentCode":"C1002","componentModel":"GZ1608D601TF","componentSpecification":"0603"}],"lastKey":"next"}}`)
		} else if mode == "repeat" {
			fmt.Fprint(w, `{"code":200,"data":{"componentLibraryInfoVOS":[{"componentCode":"C1004","componentModel":"NEW"}],"lastKey":"next"}}`)
		} else if mode == "failure" {
			w.WriteHeader(500)
		} else if mode == "cancel" {
			cancelSync()
			<-req.Context().Done()
		} else {
			fmt.Fprint(w, `{"code":200,"data":{"componentLibraryInfoVOS":[{"componentCode":"C1003","componentModel":"OTHER"}]}}`)
		}
	})
	path := filepath.Join(t.TempDir(), "catalog.sqlite3")
	ctx := context.Background()
	count, err := c.SyncCatalog(ctx, path)
	if err != nil || count != 2 {
		t.Fatalf("sync %d %v", count, err)
	}
	codes, err := catalogCodes(ctx, path, c.baseURL, "gz1608d601tf")
	if err != nil || fmt.Sprint(codes) != "[C1002]" {
		t.Fatalf("lookup %v %v", codes, err)
	}
	for _, m := range []string{"repeat", "failure", "empty", "cancel"} {
		mode = m
		syncCtx, cancel := context.WithCancel(ctx)
		cancelSync = cancel
		_, syncErr := c.SyncCatalog(syncCtx, path)
		cancel()
		if syncErr == nil {
			t.Fatal("bad sync accepted", m)
		}
		codes, err = catalogCodes(ctx, path, c.baseURL, "OTHER")
		if err != nil || fmt.Sprint(codes) != "[C1003]" {
			t.Fatalf("old catalog lost: %v %v", codes, err)
		}
	}
	if _, err := catalogCodes(ctx, path, "https://different.example", "OTHER"); err == nil {
		t.Fatal("source mismatch accepted")
	}
	db, err := openCatalog(path, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE jlcpcb_catalog_meta SET fetched_at=?`, time.Now().Add(-2*CatalogTTL).Unix())
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalogCodes(ctx, path, c.baseURL, "missing"); err == nil {
		t.Fatal("stale negative lookup accepted")
	}
}

func TestMissingCatalogReadDoesNotCreateFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "catalog.sqlite3")
	if _, err := catalogCodes(context.Background(), path, DefaultBaseURL, "MPN"); err == nil {
		t.Fatal("missing catalog accepted")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("read created catalog directory")
	}
}

// TestCatalogDSNIsPortable pins the Windows CI failure of 2026-10-22: the
// catalog built its URI by hand, so "C:/..." became the URI authority
// ("file://C:/...") and SQLite refused to open the catalog.
func TestCatalogDSNIsPortable(t *testing.T) {
	posix := sqliteDSN("/home/user/jlcpcb-catalog-v1.sqlite3", nil)
	if posix != "file:///home/user/jlcpcb-catalog-v1.sqlite3" {
		t.Fatalf("unexpected POSIX DSN: %s", posix)
	}
	windows := sqliteDSN("C:/Users/joern/jlcpcb-catalog-v1.sqlite3", nil)
	if windows != "file:///C:/Users/joern/jlcpcb-catalog-v1.sqlite3" {
		t.Fatalf("Windows path must render as file:///C:/..., got %s", windows)
	}
}
