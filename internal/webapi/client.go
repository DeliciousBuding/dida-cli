package webapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const DefaultBaseURL = "https://api.dida365.com/api/v2"
const DefaultBaseURLV1 = "https://api.dida365.com/api/v1"
const DefaultMaxResponseBytes int64 = 16 << 20

type Client struct {
	BaseURL          string
	BaseURLV1        string
	HTTPClient       *http.Client
	Token            string
	UserAgent        string
	DeviceID         string
	MaxResponseBytes int64

	deviceHeaderOnce sync.Once
	cachedDeviceHdr  string
}

type APIError struct {
	Method      string
	Path        string
	StatusCode  int
	BodySnippet string
	IncludeBody bool
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	message := fmt.Sprintf("dida web api %s %s returned %d", e.Method, e.Path, e.StatusCode)
	if e.IncludeBody && e.BodySnippet != "" {
		message += ": " + e.BodySnippet
	}
	return message
}

func NewClient(token string) *Client {
	baseURL := os.Getenv("DIDA_WEBAPI_BASE_URL")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURLV1 := os.Getenv("DIDA_WEBAPI_BASE_URL_V1")
	if baseURLV1 == "" {
		baseURLV1 = DefaultBaseURLV1
	}
	return &Client{
		BaseURL:   baseURL,
		BaseURLV1: baseURLV1,
		HTTPClient: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: blockSensitiveRedirect,
		},
		Token:            token,
		UserAgent:        "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:95.0) Gecko/20100101 Firefox/95.0",
		DeviceID:         randomDeviceID(),
		MaxResponseBytes: DefaultMaxResponseBytes,
	}
}

// blockSensitiveRedirect strips Cookie and Authorization headers if a redirect
// crosses origins or downgrades HTTPS -> HTTP so credentials never leak.
func blockSensitiveRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	if len(via) > 0 {
		prev := via[len(via)-1].URL
		if prev.Scheme == "https" && req.URL.Scheme != "https" {
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
		} else if !strings.EqualFold(prev.Host, req.URL.Host) {
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
		}
	}
	return nil
}

func (c *Client) Do(ctx context.Context, method string, path string, body any, out any) error {
	return c.doAtBaseURL(ctx, c.BaseURL, method, path, body, out)
}

func (c *Client) DoV1(ctx context.Context, method string, path string, body any, out any) error {
	return c.doAtBaseURL(ctx, c.BaseURLV1, method, path, body, out)
}

func (c *Client) doAtBaseURL(ctx context.Context, baseURL string, method string, path string, body any, out any) error {
	if strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf("missing Dida web cookie token")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request body: %w", err)
		}
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "t="+c.Token)
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("x-device", c.deviceHeader())

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	limit := c.MaxResponseBytes
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("dida web api %s %s response exceeded %d bytes", method, path, limit)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{
			Method:      method,
			Path:        path,
			StatusCode:  resp.StatusCode,
			BodySnippet: c.redactForError(string(data)),
			IncludeBody: os.Getenv("DIDA_DEBUG_API_ERRORS") == "1",
		}
		return apiErr
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *Client) deviceHeader() string {
	c.deviceHeaderOnce.Do(func() {
		device := map[string]any{
			"platform":  "web",
			"os":        "OS X",
			"device":    "Firefox 95.0",
			"name":      "DidaCLI",
			"version":   4531,
			"id":        c.DeviceID,
			"channel":   "website",
			"campaign":  "",
			"websocket": "",
		}
		payload, _ := json.Marshal(device)
		c.cachedDeviceHdr = string(payload)
	})
	return c.cachedDeviceHdr
}

func randomDeviceID() string {
	var buf [10]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "649000000000000000000000"
	}
	return "6490" + hex.EncodeToString(buf[:])
}

func (c *Client) redactForError(value string) string {
	value = strings.TrimSpace(value)
	if c != nil && strings.TrimSpace(c.Token) != "" {
		value = strings.ReplaceAll(value, c.Token, "[REDACTED]")
		if escaped := url.QueryEscape(c.Token); escaped != c.Token {
			value = strings.ReplaceAll(value, escaped, "[REDACTED]")
		}
	}
	value = redactSensitivePatterns(value)
	if len(value) > 500 {
		value = truncateUTF8(value, 500) + "..."
	}
	return value
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

var redactPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(cookie\s*:\s*)[^\r\n]+`),
	regexp.MustCompile(`(?i)(set-cookie\s*:\s*)[^\r\n]+`),
	regexp.MustCompile(`(?i)(authorization\s*:\s*bearer\s+)[A-Za-z0-9._~+\-/=]+`),
	regexp.MustCompile(`(?i)(["']?(?:token|access_token|refresh_token|cookie)["']?\s*[:=]\s*["']?)[^"',\s}]+`),
	regexp.MustCompile(`(?i)(\bt=)[^;\s"',}]+`),
}

func redactSensitivePatterns(value string) string {
	for _, pattern := range redactPatterns {
		value = pattern.ReplaceAllString(value, `${1}[REDACTED]`)
	}
	return value
}
