// Package api is a small client for the VeloRDP public API v1
// (https://velordp.cloud/docs/api). It follows the API's rules:
//
//   - Authorization: Bearer velo_... on every call.
//   - Every error is {"error": {"code", "message"}}; Error carries both.
//   - 429 rate_limited comes with Retry-After: the client waits and repeats,
//     which is safe because a limited request was refused before it ran.
//   - Money-moving calls (orders, extend, upgrade) send an Idempotency-Key, so
//     a repeat after a timeout or a dropped connection is carried out once.
//   - Calls that are safe to repeat (reads, delete, label, keyed money calls)
//     are repeated after network errors and 502/503/504. Power and reinstall
//     never are: a second reboot reboots again.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the production API.
const DefaultBaseURL = "https://velordp.cloud/api/v1"

// Client timeouts, from x-timeout-seconds in the OpenAPI document.
const (
	DefaultTimeout   = 60 * time.Second
	PowerTimeout     = 180 * time.Second
	DeleteTimeout    = 180 * time.Second
	ReinstallTimeout = 900 * time.Second
	UpgradeTimeout   = 120 * time.Second
	OrderTimeout     = 60 * time.Second
)

// Client talks to the API. The zero value is not usable; use New.
type Client struct {
	BaseURL    string
	Token      string
	UserAgent  string
	HTTPClient *http.Client
	// MaxRetries is how many times a call is repeated after a rate limit or,
	// when safe, a transient failure. Default 3.
	MaxRetries int
	// MaxRetryWait caps a single wait (Retry-After included). Default 60s.
	MaxRetryWait time.Duration
	// Sleep waits between attempts; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

// New returns a client for baseURL ("" means DefaultBaseURL).
func New(baseURL, token, userAgent string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		Token:        token,
		UserAgent:    userAgent,
		HTTPClient:   &http.Client{},
		MaxRetries:   3,
		MaxRetryWait: 60 * time.Second,
		Sleep:        sleepCtx,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Error is an API refusal: the HTTP status and the API's stable code and
// plain-English message.
type Error struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
	}
	return fmt.Sprintf("%s (%s, HTTP %d)", e.Message, e.Code, e.Status)
}

// ErrorCode returns the API error code of err, or "".
func ErrorCode(err error) string {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

// IsNotFound reports whether err is a 404 not_found.
func IsNotFound(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// NewIdempotencyKey returns a random UUID (version 4).
func NewIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on supported platforms.
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type callOpts struct {
	idempotencyKey string
	// retrySafe: repeating the call cannot do anything twice.
	retrySafe bool
	timeout   time.Duration
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if c.MaxRetryWait > 0 && d > c.MaxRetryWait {
		d = c.MaxRetryWait
	}
	if c.Sleep == nil {
		return sleepCtx(ctx, d)
	}
	return c.Sleep(ctx, d)
}

func backoff(attempt int) time.Duration {
	return time.Duration(1<<attempt) * time.Second // 1s, 2s, 4s...
}

// do runs one call with retries and returns the body of a 2xx answer.
func (c *Client) do(ctx context.Context, method, path string, body any, o callOpts) ([]byte, http.Header, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, nil, fmt.Errorf("encoding the request: %w", err)
		}
	}
	timeout := o.timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}

	for attempt := 0; ; attempt++ {
		raw, header, status, err := c.once(ctx, method, path, payload, o.idempotencyKey, timeout)
		last := attempt >= c.MaxRetries
		if err != nil {
			// Network failure or timeout. Repeat only when it cannot act twice.
			if ctx.Err() != nil || last || !o.retrySafe {
				return nil, nil, err
			}
			if werr := c.wait(ctx, backoff(attempt)); werr != nil {
				return nil, nil, err
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, header, nil
		}

		apiErr := parseError(status, raw, header)
		if last {
			return nil, header, apiErr
		}
		switch {
		case status == http.StatusTooManyRequests:
			// Refused before it ran: always safe to repeat after the wait.
			d := apiErr.RetryAfter
			if d <= 0 {
				d = backoff(attempt)
			}
			if werr := c.wait(ctx, d); werr != nil {
				return nil, header, apiErr
			}
			continue
		case status == http.StatusConflict && apiErr.Code == "idempotency_in_progress" && o.idempotencyKey != "":
			// The first request with this key is still running. Same key again.
			if werr := c.wait(ctx, backoff(attempt+1)); werr != nil {
				return nil, header, apiErr
			}
			continue
		case o.retrySafe && (status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout):
			if werr := c.wait(ctx, backoff(attempt)); werr != nil {
				return nil, header, apiErr
			}
			continue
		}
		return nil, header, apiErr
	}
}

func (c *Client) once(ctx context.Context, method, path string, payload []byte, key string, timeout time.Duration) ([]byte, http.Header, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, nil, 0, fmt.Errorf("%s %s: no answer within %s: %w", method, path, timeout, err)
		}
		return nil, nil, 0, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("%s %s: reading the answer: %w", method, path, err)
	}
	return raw, resp.Header, resp.StatusCode, nil
}

func parseError(status int, raw []byte, h http.Header) *Error {
	e := &Error{Status: status}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Error.Code != "" {
		e.Code = env.Error.Code
		e.Message = env.Error.Message
	} else {
		// Not the API's envelope (a proxy page, an outage).
		e.Message = strings.TrimSpace(http.StatusText(status))
		if e.Message == "" {
			e.Message = "Unexpected answer"
		}
	}
	if s := h.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n >= 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		}
	}
	return e
}

func call[T any, PT interface {
	*T
	metaSetter
}](c *Client, ctx context.Context, method, path string, body any, o callOpts) (*T, error) {
	raw, header, err := c.do(ctx, method, path, body, o)
	if err != nil {
		return nil, err
	}
	out := PT(new(T))
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return nil, fmt.Errorf("%s %s: unexpected answer: %w", method, path, err)
		}
	}
	out.setMeta(raw, header)
	return (*T)(out), nil
}

func esc(id string) string { return url.PathEscape(id) }

// Account is GET /account (scope account:read).
func (c *Client) Account(ctx context.Context) (*Account, error) {
	return call[Account](c, ctx, http.MethodGet, "/account", nil, callOpts{retrySafe: true})
}

// Catalog is GET /catalog (scope servers:read).
func (c *Client) Catalog(ctx context.Context) (*Catalog, error) {
	return call[Catalog](c, ctx, http.MethodGet, "/catalog", nil, callOpts{retrySafe: true})
}

// ListServersOptions are the filters of GET /servers.
type ListServersOptions struct {
	Status      string  // pending | provisioning | active | suspended | terminated
	ClientLabel *string // exact label, case ignored; "" means servers without one
	Query       string  // label, name, hostname or IP contains it
}

// ListServers is GET /servers (scope servers:read): the account's own servers,
// oldest first. Servers shared with you are not listed.
func (c *Client) ListServers(ctx context.Context, o ListServersOptions) (*ServerList, error) {
	q := url.Values{}
	if o.Status != "" {
		q.Set("status", o.Status)
	}
	if o.ClientLabel != nil {
		q.Set("clientLabel", *o.ClientLabel)
	}
	if o.Query != "" {
		q.Set("q", o.Query)
	}
	path := "/servers"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return call[ServerList](c, ctx, http.MethodGet, path, nil, callOpts{retrySafe: true})
}

// GetServer is GET /servers/{id} (scope servers:read).
func (c *Client) GetServer(ctx context.Context, id string) (*ServerDetail, error) {
	return call[ServerDetail](c, ctx, http.MethodGet, "/servers/"+esc(id), nil, callOpts{retrySafe: true})
}

// Power is POST /servers/{id}/power (scope servers:power). action is start,
// stop or reboot. Never repeated automatically.
func (c *Client) Power(ctx context.Context, id, action string) (*PowerResult, error) {
	return call[PowerResult](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/power",
		map[string]string{"action": action}, callOpts{timeout: PowerTimeout})
}

// Reinstall is POST /servers/{id}/reinstall (scope servers:provision). It
// erases the disk and waits for the rebuild. Never repeated automatically.
func (c *Client) Reinstall(ctx context.Context, id, os string) (*ReinstallResult, error) {
	return call[ReinstallResult](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/reinstall",
		map[string]string{"os": os}, callOpts{timeout: ReinstallTimeout})
}

// DeleteServer is DELETE /servers/{id} (scope servers:provision). Terminates
// the server for good. Safe to repeat: an already terminated server answers 200.
func (c *Client) DeleteServer(ctx context.Context, id string) (*DeleteResult, error) {
	return call[DeleteResult](c, ctx, http.MethodDelete, "/servers/"+esc(id), nil,
		callOpts{retrySafe: true, timeout: DeleteTimeout})
}

// SetLabel is PATCH /servers/{id} (scope orders or servers:provision). A nil
// label removes it.
func (c *Client) SetLabel(ctx context.Context, id string, label *string) (*ServerEnvelope, error) {
	return call[ServerEnvelope](c, ctx, http.MethodPatch, "/servers/"+esc(id),
		map[string]*string{"clientLabel": label}, callOpts{retrySafe: true})
}

// CreateOrder is POST /orders (scope orders, approved resellers). key is the
// Idempotency-Key; it is required unless req.DryRun.
func (c *Client) CreateOrder(ctx context.Context, req OrderRequest, key string) (*OrderResult, error) {
	if !req.DryRun && key == "" {
		return nil, errors.New("an Idempotency-Key is required to place an order")
	}
	return call[OrderResult](c, ctx, http.MethodPost, "/orders", req,
		callOpts{idempotencyKey: key, retrySafe: req.DryRun || key != "", timeout: OrderTimeout})
}

// ListOrders is GET /orders (scope orders or billing:read). limit is 1-100;
// 0 means the API default (20).
func (c *Client) ListOrders(ctx context.Context, limit int) (*OrderList, error) {
	path := "/orders"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	return call[OrderList](c, ctx, http.MethodGet, path, nil, callOpts{retrySafe: true})
}

// GetOrder is GET /orders/{id} (scope orders or billing:read).
func (c *Client) GetOrder(ctx context.Context, id string) (*OrderEnvelope, error) {
	return call[OrderEnvelope](c, ctx, http.MethodGet, "/orders/"+esc(id), nil, callOpts{retrySafe: true})
}

// Extend is POST /servers/{id}/extend (scope orders, approved resellers).
func (c *Client) Extend(ctx context.Context, id string, req ExtendRequest, key string) (*ExtendResult, error) {
	if !req.DryRun && key == "" {
		return nil, errors.New("an Idempotency-Key is required to extend a server")
	}
	return call[ExtendResult](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/extend", req,
		callOpts{idempotencyKey: key, retrySafe: true})
}

// UpgradeOptions is GET /servers/{id}/upgrade (scope orders, approved resellers).
func (c *Client) UpgradeOptions(ctx context.Context, id string) (*UpgradeOptionsResult, error) {
	return call[UpgradeOptionsResult](c, ctx, http.MethodGet, "/servers/"+esc(id)+"/upgrade", nil, callOpts{retrySafe: true})
}

// Upgrade is POST /servers/{id}/upgrade (scope orders, approved resellers).
func (c *Client) Upgrade(ctx context.Context, id string, req UpgradeRequest, key string) (*UpgradeResult, error) {
	if !req.DryRun && key == "" {
		return nil, errors.New("an Idempotency-Key is required to upgrade a server")
	}
	return call[UpgradeResult](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/upgrade", req,
		callOpts{idempotencyKey: key, retrySafe: true, timeout: UpgradeTimeout})
}

// Balance is GET /balance (scope billing:read or orders).
func (c *Client) Balance(ctx context.Context) (*BalanceResult, error) {
	return call[BalanceResult](c, ctx, http.MethodGet, "/balance", nil, callOpts{retrySafe: true})
}
