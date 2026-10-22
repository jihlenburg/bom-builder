// Copyright (C) 2026 Joern Ihlenburg
// SPDX-License-Identifier: GPL-3.0-or-later

// Package jlcpcb reads the official JLCPCB assembly-parts API.
package jlcpcb

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	DefaultBaseURL  = "https://open.jlcpcb.com"
	libraryPath     = "/overseas/openapi/component/getComponentLibraryList"
	detailPath      = "/overseas/openapi/component/getComponentDetailByCode"
	maxResponseSize = 8 << 20
)

// Error never includes credentials, signed headers, or raw provider text.
type Error struct {
	Kind       string
	StatusCode int
	Message    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("jlcpcb %s: %s", e.Kind, e.Message)
}

type Config struct {
	HTTPClient *http.Client
	BaseURL    string
	AppID      string
	AccessKey  string
	SecretKey  string
	// Currency is an explicit interpretation of the API's currency-less prices.
	// Empty disables price estimates; it does not guess a currency.
	Currency    string
	MaxAttempts int
	Backoff     time.Duration
}

type Client struct {
	httpClient                            *http.Client
	baseURL                               string
	appID, accessKey, secretKey, currency string
	maxAttempts                           int
	backoff                               time.Duration
	requests                              atomic.Int64
}

func New(cfg Config) (*Client, error) {
	for _, value := range []string{cfg.AppID, cfg.AccessKey, cfg.SecretKey} {
		if strings.TrimSpace(value) == "" {
			return nil, &Error{Kind: "configuration", Message: "set JLCPCB_APP_ID, JLCPCB_ACCESS_KEY and JLCPCB_SECRET_KEY after Parts API approval"}
		}
	}
	for _, value := range []string{cfg.AppID, cfg.AccessKey} {
		for _, r := range value {
			if r < 33 || r > 126 || r == '"' || r == '\\' || r == ',' {
				return nil, &Error{Kind: "configuration", Message: "invalid application ID or access key"}
			}
		}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) {
		return nil, &Error{Kind: "configuration", Message: "API base URL must be an HTTPS origin (HTTP is allowed only on loopback for tests)"}
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency != "" && !validCurrency(currency) {
		return nil, &Error{Kind: "configuration", Message: "JLCPCB_PRICE_CURRENCY must be a three-letter ISO currency code"}
	}
	if cfg.MaxAttempts == 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.MaxAttempts < 1 || cfg.MaxAttempts > 8 {
		return nil, &Error{Kind: "configuration", Message: "max attempts must be between 1 and 8"}
	}
	if cfg.Backoff == 0 {
		cfg.Backoff = 250 * time.Millisecond
	}
	if cfg.Backoff < 0 || cfg.Backoff > 30*time.Second {
		return nil, &Error{Kind: "configuration", Message: "invalid retry backoff"}
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	if cfg.HTTPClient != nil {
		*hc = *cfg.HTTPClient
	}
	// Never forward a signed credential to a redirect destination.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{httpClient: hc, baseURL: base, appID: cfg.AppID, accessKey: cfg.AccessKey,
		secretKey: cfg.SecretKey, currency: currency, maxAttempts: cfg.MaxAttempts, backoff: cfg.Backoff}, nil
}

func NewFromEnvironment() (*Client, error) {
	attempts := 3
	if raw := os.Getenv("BOM_BUILDER_JLCPCB_MAX_ATTEMPTS"); raw != "" {
		var err error
		attempts, err = strconv.Atoi(raw)
		if err != nil {
			return nil, &Error{Kind: "configuration", Message: "BOM_BUILDER_JLCPCB_MAX_ATTEMPTS must be an integer"}
		}
	}
	return New(Config{BaseURL: os.Getenv("BOM_BUILDER_JLCPCB_API_BASE_URL"), AppID: os.Getenv("JLCPCB_APP_ID"),
		AccessKey: os.Getenv("JLCPCB_ACCESS_KEY"), SecretKey: os.Getenv("JLCPCB_SECRET_KEY"),
		Currency: os.Getenv("JLCPCB_PRICE_CURRENCY"), MaxAttempts: attempts})
}

func (c *Client) RequestCount() int { return int(c.requests.Load()) }
func (c *Client) Currency() string  { return c.currency }

// LibraryPage retrieves lightweight MPN-to-C-code records, not stock or prices.
func (c *Client) LibraryPage(ctx context.Context, lastKey string) (LibraryPage, error) {
	var page LibraryPage
	err := c.post(ctx, libraryPath, struct {
		PageSize int    `json:"pageSize"`
		LastKey  string `json:"lastKey,omitempty"`
	}{100, lastKey}, &page)
	if err == nil && page.Components == nil {
		err = &Error{Kind: "response", Message: "library response has no component list"}
	}
	return page, err
}

func (c *Client) Details(ctx context.Context, codes []string) ([]Product, error) {
	if len(codes) == 0 || len(codes) > 1000 {
		return nil, &Error{Kind: "input", Message: "detail lookup needs 1 to 1000 C-codes"}
	}
	wanted := map[string]bool{}
	for _, code := range codes {
		if !validCode(code) {
			return nil, &Error{Kind: "input", Message: "invalid JLCPCB C-code"}
		}
		wanted[code] = true
	}
	var data json.RawMessage
	if err := c.post(ctx, detailPath, struct {
		Codes []string `json:"componentCodes"`
	}{codes}, &data); err != nil {
		return nil, err
	}
	// SDK 1.0.6-SNAPSHOT exposes data as List<ComponentDetailResponseVO>.
	// Older official PDF examples wrap it in componentDetailResponseVOList.
	var products []Product
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		if json.Unmarshal(data, &products) != nil {
			return nil, &Error{Kind: "response", Message: "invalid component detail list"}
		}
	} else {
		var wrapped struct {
			Products []Product `json:"componentDetailResponseVOList"`
		}
		if json.Unmarshal(data, &wrapped) != nil {
			return nil, &Error{Kind: "response", Message: "invalid component detail payload"}
		}
		products = wrapped.Products
	}
	if products == nil {
		return nil, &Error{Kind: "response", Message: "detail response has no component list"}
	}
	seen := map[string]bool{}
	for _, product := range products {
		if !wanted[product.Code] || seen[product.Code] {
			return nil, &Error{Kind: "response", Message: "detail response contains an unexpected or duplicate C-code"}
		}
		seen[product.Code] = true
	}
	return products, nil
}

// signingInput follows https://api.jlcpcb.com/docs/api-request-signature.
// All five lines, including the raw body, end in a newline.
func signature(secret, method, path, timestamp, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s\n%s\n%s\n%s\n", method, path, timestamp, nonce)
	mac.Write(body)
	mac.Write([]byte{'\n'})
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Client) post(ctx context.Context, path string, payload, target any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return &Error{Kind: "input", Message: "could not encode request"}
	}
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return &Error{Kind: "timeout", Message: "request cancelled or deadline exceeded"}
		}
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return &Error{Kind: "internal", Message: "could not generate request nonce"}
		}
		nonce := hex.EncodeToString(random[:])
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
		if err != nil {
			return &Error{Kind: "configuration", Message: "could not construct request"}
		}
		req.Header.Set("Authorization", fmt.Sprintf(`JOP appid="%s",accesskey="%s",nonce="%s",timestamp="%s",signature="%s"`, c.appID, c.accessKey, nonce, ts, signature(c.secretKey, http.MethodPost, path, ts, nonce, body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "bom-builder-go/3")
		c.requests.Add(1)
		resp, reqErr := c.httpClient.Do(req)
		var failure *Error
		retry := false
		delay := min(c.backoff*time.Duration(1<<uint(attempt-1)), 30*time.Second)
		if reqErr != nil {
			failure = &Error{Kind: "transport", Message: "HTTP request failed"}
			retry = true
		} else {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
			resp.Body.Close()
			if readErr != nil || len(data) > maxResponseSize {
				return &Error{Kind: "response", Message: "could not read bounded API response"}
			}
			switch {
			case resp.StatusCode == 401 || resp.StatusCode == 403:
				return &Error{Kind: "authentication", StatusCode: resp.StatusCode, Message: "Parts API access denied; check approval, credentials and IP allowlist"}
			case resp.StatusCode == 429 || resp.StatusCode >= 500:
				kind := "response"
				if resp.StatusCode == 429 {
					kind = "rate_limit"
				}
				failure = &Error{Kind: kind, StatusCode: resp.StatusCode, Message: "API temporarily rejected the request"}
				retry = true
				if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
					delay = max(delay, time.Duration(min(seconds, 60))*time.Second)
				}
			case resp.StatusCode < 200 || resp.StatusCode >= 300:
				return &Error{Kind: "response", StatusCode: resp.StatusCode, Message: "unexpected HTTP status " + strconv.Itoa(resp.StatusCode)}
			default:
				var envelope struct {
					Code       int             `json:"code"`
					Success    *bool           `json:"success"`
					Successful *bool           `json:"successful"`
					Data       json.RawMessage `json:"data"`
				}
				if json.Unmarshal(data, &envelope) != nil {
					return &Error{Kind: "response", Message: "response was not valid JSON"}
				}
				if envelope.Code != 200 || envelope.Success != nil && !*envelope.Success || envelope.Successful != nil && !*envelope.Successful {
					return &Error{Kind: "response", Message: "API reported failure code " + strconv.Itoa(envelope.Code)}
				}
				if len(envelope.Data) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) || json.Unmarshal(envelope.Data, target) != nil {
					return &Error{Kind: "response", Message: "API response has no valid data payload"}
				}
				return nil
			}
		}
		if ctx.Err() != nil {
			return &Error{Kind: "timeout", Message: "request cancelled or deadline exceeded"}
		}
		if !retry || attempt == c.maxAttempts {
			return failure
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return &Error{Kind: "timeout", Message: "request cancelled or deadline exceeded"}
		case <-timer.C:
		}
	}
	return &Error{Kind: "internal", Message: "retry budget exhausted"}
}

func validCode(code string) bool {
	if len(code) < 2 || len(code) > 32 || code[0] != 'C' {
		return false
	}
	for _, r := range code[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validCurrency(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for _, r := range currency {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}
