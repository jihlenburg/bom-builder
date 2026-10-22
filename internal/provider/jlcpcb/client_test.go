// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

package jlcpcb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

const detailFixture = `{"code":200,"data":{"componentDetailResponseVOList":[{"componentCode":"C1002","componentModel":"GZ1608D601TF","componentSpecification":"0603","libraryType":"Basic","description":"Ferrite bead","datasheetUrl":"https://example.com/bead.pdf","stockCount":1000,"assemblyComponentFlag":true,"priceRanges":[{"startQuantity":1,"endQuantity":9,"unitPrice":0.025001},{"startQuantity":10,"endQuantity":-1,"unitPrice":0.019999}]}]}}`

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := New(Config{BaseURL: server.URL, AppID: "app", AccessKey: "access-secret", SecretKey: "signing-secret", Currency: "USD", MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSignatureMatchesOfficialExample(t *testing.T) {
	body := []byte(`{"goodsId":100,"quantity":52,"createdTime":"2024-03-21 10:03:20"}`)
	got := signature("z0BWlikshimuyiwBsH1i2qwnzMb3j3kA", "POST", "/order/v1/createOrder", "1625208260", "IZHEJYNIHYZIE8S0LLC0VWTPJVRRTO50", body)
	if got != "sygwKhKBkLwHVv0c7D+a/A7JTEJjGH/kLugFKh16918=" {
		t.Fatal(got)
	}
}

func TestDetailWireContractAndExactPrice(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if req.Method != "POST" || req.URL.Path != detailPath || string(body) != `{"componentCodes":["C1002"]}` || req.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s %s", req.Method, req.URL.Path, body)
		}
		re := regexp.MustCompile(`^JOP appid="app",accesskey="access-secret",nonce="([a-zA-Z0-9]{32})",timestamp="([0-9]+)",signature="([^"]+)"$`)
		matches := re.FindStringSubmatch(req.Header.Get("Authorization"))
		if len(matches) != 4 {
			t.Error("invalid authorization format")
		} else if matches[3] != signature("signing-secret", "POST", req.URL.RequestURI(), matches[2], matches[1], body) {
			t.Error("signature does not match wire body")
		}
		fmt.Fprint(w, detailFixture)
	})
	products, err := c.Details(context.Background(), []string{"C1002"})
	if err != nil || len(products) != 1 {
		t.Fatalf("%v %v", products, err)
	}
	if products[0].Prices[0].UnitPrice.String() != "0.025001" || products[0].Stock == nil || c.RequestCount() != 1 {
		t.Fatal(products)
	}
}

// The user-supplied business SDK 1.0.6-SNAPSHOT declares the detail result's
// data as a List, and ComponentDetailResponseVO includes componentBrandEn.
func TestSDKDetailArrayAndManufacturerBrand(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"code":200,"successful":true,"data":[{"componentCode":"C1002","componentModel":"GZ1608D601TF","componentBrandEn":"Sunlord","stockCount":1000,"assemblyComponentFlag":true,"priceRanges":[{"startQuantity":1,"endQuantity":-1,"unitPrice":0.019999}]}]}`)
	})
	products, err := c.Details(context.Background(), []string{"C1002"})
	if err != nil || len(products) != 1 || products[0].Manufacturer != "Sunlord" || products[0].Prices[0].UnitPrice.String() != "0.019999" {
		t.Fatalf("SDK detail response: %+v %v", products, err)
	}
}

func TestOversizedResponseRejected(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, strings.Repeat(" ", maxResponseSize+1))
	})
	if _, err := c.Details(context.Background(), []string{"C1002"}); err == nil {
		t.Fatal("oversized response accepted")
	}
}

func TestMalformedAndFailedResponsesNeverBecomeEmptySuccess(t *testing.T) {
	for _, response := range []string{
		`{}`, `{"code":200}`, `{"code":200,"data":null}`, `{"code":200,"data":{}}`,
		`{"code":200,"successful":false,"data":{"componentDetailResponseVOList":[]}}`,
		`{"code":200,"data":[{"componentCode":"C1002"},{"componentCode":"C1002"}]}`,
		`{"code":200,"data":[{"componentCode":"C1002","stockCount":"unknown"}]}`,
		`{"code":401,"message":"access-secret signing-secret","data":{}}`,
		`<html>signing-secret</html>`,
		strings.Replace(detailFixture, "C1002", "C9999", 1),
		strings.Replace(detailFixture, `"stockCount":1000`, `"stockCount":1.5`, 1),
	} {
		t.Run(response, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, response) })
			_, err := c.Details(context.Background(), []string{"C1002"})
			if err == nil {
				t.Fatal("bad response accepted")
			}
			if strings.Contains(err.Error(), "access-secret") || strings.Contains(err.Error(), "signing-secret") {
				t.Fatal("secret leaked")
			}
		})
	}
}

func TestRetryResignsAndAuthenticationDoesNotRetry(t *testing.T) {
	for _, status := range []int{429, 500, 401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			headers := []string{}
			c := newTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				headers = append(headers, req.Header.Get("Authorization"))
				if len(headers) == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"message":"access-secret signing-secret"}`)
					return
				}
				fmt.Fprint(w, detailFixture)
			})
			c.maxAttempts, c.backoff = 2, time.Millisecond
			_, err := c.Details(context.Background(), []string{"C1002"})
			if status == 401 || status == 403 {
				if err == nil || len(headers) != 1 {
					t.Fatalf("auth: %d %v", len(headers), err)
				}
			} else if err != nil || len(headers) != 2 || headers[0] == headers[1] {
				t.Fatalf("retry: %d %v", len(headers), err)
			}
		})
	}
}

func TestNoCredentialRedirectAndCancellation(t *testing.T) {
	called := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true; fmt.Fprint(w, detailFixture) }))
	defer target.Close()
	c := newTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, target.URL, http.StatusTemporaryRedirect)
	})
	if _, err := c.Details(context.Background(), []string{"C1002"}); err == nil || called {
		t.Fatal("followed signed redirect")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := c.RequestCount()
	if _, err := c.Details(ctx, []string{"C1002"}); err == nil || c.RequestCount() != before {
		t.Fatal("cancelled request was sent")
	}
}

func TestConfigAndInputValidation(t *testing.T) {
	base := Config{AppID: "app", AccessKey: "key", SecretKey: "secret"}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.AppID = "" }, func(c *Config) { c.AccessKey = "bad\"key" },
		func(c *Config) { c.BaseURL = "http://example.com" }, func(c *Config) { c.BaseURL = "https://example.com/path" },
		func(c *Config) { c.BaseURL = "https://user:password@example.com" }, func(c *Config) { c.Currency = "EU" },
	} {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
	c, err := New(base)
	if err != nil || c.Currency() != "" {
		t.Fatal("currency guessed", err)
	}
	for _, codes := range [][]string{nil, {"bad"}, make([]string, 1001)} {
		if _, err := c.Details(context.Background(), codes); err == nil {
			t.Fatal("invalid codes accepted")
		}
	}
	var product Product
	if err := json.Unmarshal([]byte(`{"componentCode":"C1002","stockCount":null}`), &product); err != nil || product.Stock != nil {
		t.Fatal("unknown stock became zero")
	}
}
