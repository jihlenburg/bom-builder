// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// CatalogTTL bounds negative MPN lookups against the local membership index.
const CatalogTTL = 24 * time.Hour

func CatalogPath() (string, error) {
	if path := strings.TrimSpace(os.Getenv("BOM_BUILDER_JLCPCB_CATALOG_DB")); path != "" {
		return path, nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", &Error{Kind: "configuration", Message: "user cache directory is unavailable"}
	}
	return filepath.Join(root, "bom-builder", "jlcpcb-catalog-v1.sqlite3"), nil
}

func openCatalog(path string, write bool) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, catalogError("invalid catalog path")
	}
	if write {
		if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, catalogError("could not create catalog directory")
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, catalogError("could not open catalog file")
		}
		f.Close()
	} else if _, err := os.Stat(abs); err != nil {
		return nil, catalogError("catalog is missing or unreadable")
	}
	query := url.Values{}
	query.Set("mode", "ro")
	if write {
		query.Set("mode", "rw")
	}
	query.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", sqliteDSN(abs, query))
	if err != nil {
		return nil, catalogError("could not open catalog database")
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// sqliteDSN renders one absolute path as a portable SQLite file URI, as
// lookupcache and resolutions do. A Windows drive letter must follow
// "file:///" ("file:///C:/..."); in "file://C:/..." SQLite reads it as the
// URI authority and refuses the database.
func sqliteDSN(absolute string, query url.Values) string {
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String()
}

// SyncCatalog replaces membership in one transaction. Interrupted downloads
// leave the previous complete index intact; stock/prices are never stored here.
func (c *Client) SyncCatalog(ctx context.Context, path string) (int, error) {
	db, err := openCatalog(path, true)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, catalogError("could not start catalog update")
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS jlcpcb_catalog_meta (id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL, source TEXT NOT NULL, fetched_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS jlcpcb_components (code TEXT PRIMARY KEY, model TEXT NOT NULL, package TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS jlcpcb_model ON jlcpcb_components(model)`,
		`DELETE FROM jlcpcb_components`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return 0, catalogError("could not initialize catalog update")
		}
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO jlcpcb_components(code,model,package) VALUES(?,?,?)`)
	if err != nil {
		return 0, catalogError("could not prepare catalog update")
	}
	defer insert.Close()
	seen := map[string]bool{}
	cursor := ""
	count := 0
	for pages := 0; ; pages++ {
		if pages >= 100000 {
			return 0, catalogError("library exceeded the page limit")
		}
		page, err := c.LibraryPage(ctx, cursor)
		if err != nil {
			return 0, err
		}
		for _, component := range page.Components {
			model := strings.ToUpper(strings.TrimSpace(component.Model))
			if !validCode(component.Code) || model == "" || len(model) > 512 || len(component.Package) > 512 {
				return 0, catalogError("library contains an invalid component")
			}
			if _, err := insert.ExecContext(ctx, component.Code, model, component.Package); err != nil {
				return 0, catalogError("could not store library records (possibly duplicate C-codes)")
			}
			count++
		}
		if page.LastKey == "" {
			break
		}
		if len(page.Components) == 0 || seen[page.LastKey] || len(page.LastKey) > 8192 {
			return 0, catalogError("library pagination is incomplete or repeated a cursor")
		}
		seen[page.LastKey] = true
		cursor = page.LastKey
	}
	if count == 0 {
		return 0, catalogError("refusing to replace the catalog with an empty library")
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO jlcpcb_catalog_meta(id,version,source,fetched_at) VALUES(1,1,?,?)`, c.baseURL, time.Now().Unix()); err != nil {
		return 0, catalogError("could not record catalog completion")
	}
	if err := tx.Commit(); err != nil {
		return 0, catalogError("could not commit catalog update")
	}
	return count, nil
}

func catalogCodes(ctx context.Context, path, source, mpn string) ([]string, error) {
	db, err := openCatalog(path, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, catalogError("could not read catalog")
	}
	defer tx.Rollback()
	var version int
	var storedSource string
	var fetched int64
	err = tx.QueryRowContext(ctx, `SELECT version,source,fetched_at FROM jlcpcb_catalog_meta WHERE id=1`).Scan(&version, &storedSource, &fetched)
	if err != nil || version != 1 || storedSource != source {
		return nil, catalogError("catalog is incomplete or belongs to a different API endpoint")
	}
	age := time.Since(time.Unix(fetched, 0))
	if age < -time.Minute || age > CatalogTTL {
		return nil, catalogError("catalog is stale")
	}
	rows, err := tx.QueryContext(ctx, `SELECT code FROM jlcpcb_components WHERE model=? ORDER BY code LIMIT 1001`, strings.ToUpper(strings.TrimSpace(mpn)))
	if err != nil {
		return nil, catalogError("could not query catalog")
	}
	defer rows.Close()
	codes := []string{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil || !validCode(code) {
			return nil, catalogError("catalog contains an invalid C-code")
		}
		codes = append(codes, code)
	}
	if err := rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, catalogError("catalog query failed")
	}
	if len(codes) > 1000 {
		return nil, catalogError("MPN has too many library matches; use a specific C-code")
	}
	return codes, nil
}

func catalogError(message string) *Error {
	return &Error{Kind: "catalog", Message: message + "; run bom-builder providers sync --providers jlcpcb"}
}
