// Package api is a small client for the VeloRDP public API v1
// (https://velordp.cloud/docs/api). It follows the API's rules:
//
//   - Authorization: Bearer velo_... on every call.
//   - Every error is {"error": {"code", "message"}}; Error carries both.
//   - 429 rate_limited always comes with Retry-After: the client waits that
//     long and repeats, which is safe because a limited request was refused
//     before it ran. A wait longer than MaxRetryWait is not sat out: the
//     error comes back with RetryAfter set, so the caller can say when.
//   - Every answer carries RateLimit-Limit, -Remaining and -Reset; they are
//     in Meta.RateLimit for callers that poll.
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
	PasswordTimeout  = 120 * time.Second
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
	// MaxRetryWait is the longest single wait before a repeat. A 429 whose
	// Retry-After is longer is returned at once instead. Default 60s.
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

// do runs one call with retries and returns the body, headers and status
// of a 2xx answer.
func (c *Client) do(ctx context.Context, method, path string, body any, o callOpts) ([]byte, http.Header, int, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, nil, 0, fmt.Errorf("encoding the request: %w", err)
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
				return nil, nil, 0, err
			}
			if werr := c.wait(ctx, backoff(attempt)); werr != nil {
				return nil, nil, 0, err
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, header, status, nil
		}

		apiErr := parseError(status, raw, header)
		if last {
			return nil, header, status, apiErr
		}
		switch {
		case status == http.StatusTooManyRequests:
			// Refused before it ran: always safe to repeat, but never before
			// Retry-After. A long wait (an hourly limit) is the caller's call.
			d := apiErr.RetryAfter
			if d <= 0 {
				d = backoff(attempt)
			}
			if c.MaxRetryWait > 0 && d > c.MaxRetryWait {
				return nil, header, status, apiErr
			}
			if werr := c.wait(ctx, d); werr != nil {
				return nil, header, status, apiErr
			}
			continue
		case status == http.StatusConflict && apiErr.Code == "idempotency_in_progress" && o.idempotencyKey != "":
			// The first request with this key is still running. Same key again.
			if werr := c.wait(ctx, backoff(attempt+1)); werr != nil {
				return nil, header, status, apiErr
			}
			continue
		case o.retrySafe && (status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout):
			if werr := c.wait(ctx, backoff(attempt)); werr != nil {
				return nil, header, status, apiErr
			}
			continue
		}
		return nil, header, status, apiErr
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
	e.RetryAfter = retryAfter(h.Get("Retry-After"), time.Now())
	return e
}

// retryAfter reads a Retry-After header: seconds (what the API sends) or an
// HTTP date. 0 when absent or not readable.
func retryAfter(s string, now time.Time) time.Duration {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n < 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil && t.After(now) {
		return t.Sub(now).Round(time.Second)
	}
	return 0
}

func call[T any, PT interface {
	*T
	metaSetter
}](c *Client, ctx context.Context, method, path string, body any, o callOpts) (*T, error) {
	raw, header, status, err := c.do(ctx, method, path, body, o)
	if err != nil {
		return nil, err
	}
	out := PT(new(T))
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return nil, fmt.Errorf("%s %s: unexpected answer: %w", method, path, err)
		}
	}
	out.setMeta(raw, header, status)
	return (*T)(out), nil
}

func esc(id string) string { return url.PathEscape(id) }

func withQuery(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// maxPages stops a paging loop that never ends (a cursor that repeats).
const maxPages = 1000

// mergePages turns the raw pages of a list into one answer shaped like a
// single page: {"<key>": [every item as sent], "nextCursor": null}.
func mergePages(key string, pages []json.RawMessage) (json.RawMessage, error) {
	items := []json.RawMessage{}
	for _, raw := range pages {
		var page map[string]json.RawMessage
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		var list []json.RawMessage
		if v, ok := page[key]; ok && string(v) != "null" {
			if err := json.Unmarshal(v, &list); err != nil {
				return nil, err
			}
		}
		items = append(items, list...)
	}
	return json.Marshal(map[string]any{key: items, "nextCursor": nil})
}

// Account is GET /account (scope account:read).
func (c *Client) Account(ctx context.Context) (*Account, error) {
	return call[Account](c, ctx, http.MethodGet, "/account", nil, callOpts{retrySafe: true})
}

// CheckToken is GET /token (any valid token, no scope): the token's name,
// scopes and expiry, and its account with the e-mail address masked.
func (c *Client) CheckToken(ctx context.Context) (*TokenInfo, error) {
	return call[TokenInfo](c, ctx, http.MethodGet, "/token", nil, callOpts{retrySafe: true})
}

// Catalog is GET /catalog (scope servers:read).
func (c *Client) Catalog(ctx context.Context) (*Catalog, error) {
	return call[Catalog](c, ctx, http.MethodGet, "/catalog", nil, callOpts{retrySafe: true})
}

// ListServersOptions are the filters and paging of GET /servers.
type ListServersOptions struct {
	Status      string  // pending | provisioning | active | suspended | deleted | terminated
	ClientLabel *string // exact label, case ignored; "" means servers without one
	Query       string  // label, name, hostname or IP contains it
	// IncludeShared also lists the servers other accounts share with you
	// (access manager, no price, billing cycle or label).
	IncludeShared bool
	Limit         int    // 1-100 per page; 0 means every match in one answer
	Cursor        string // NextCursor of the page before
}

func (o ListServersOptions) query() url.Values {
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
	if o.IncludeShared {
		q.Set("include", "shared")
	}
	if o.Limit > 0 {
		q.Set("limit", strconv.Itoa(o.Limit))
	}
	if o.Cursor != "" {
		q.Set("cursor", o.Cursor)
	}
	return q
}

// ListServers is GET /servers (scope servers:read): one page of the
// account's servers, oldest first.
func (c *Client) ListServers(ctx context.Context, o ListServersOptions) (*ServerList, error) {
	return call[ServerList](c, ctx, http.MethodGet, withQuery("/servers", o.query()), nil, callOpts{retrySafe: true})
}

// ServerPageSize is how many servers AllServers asks for per page.
const ServerPageSize = 100

// AllServers is every server that matches o, following nextCursor from the
// first page to the last (o.Limit and o.Cursor are ignored). Raw is one
// answer shaped like a single page, with each server exactly as sent.
func (c *Client) AllServers(ctx context.Context, o ListServersOptions) (*ServerList, error) {
	o.Limit, o.Cursor = ServerPageSize, ""
	out := &ServerList{}
	var pages []json.RawMessage
	seen := map[string]bool{}
	for {
		page, err := c.ListServers(ctx, o)
		if err != nil {
			return nil, err
		}
		out.Servers = append(out.Servers, page.Servers...)
		out.Meta = page.Meta
		pages = append(pages, page.Raw)
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		if seen[*page.NextCursor] || len(pages) >= maxPages {
			return nil, errors.New("GET /servers: the API kept sending more pages; try again later")
		}
		seen[*page.NextCursor] = true
		o.Cursor = *page.NextCursor
	}
	raw, err := mergePages("servers", pages)
	if err != nil {
		return nil, fmt.Errorf("GET /servers: unexpected answer: %w", err)
	}
	out.Raw = raw
	return out, nil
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
// erases the disk. Without req.Wait it answers 202 at once with the task to
// follow (GetTask); with it, it answers once the rebuild is done, with the
// new login. Never repeated automatically.
func (c *Client) Reinstall(ctx context.Context, id string, req ReinstallRequest) (*ReinstallResult, error) {
	return call[ReinstallResult](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/reinstall",
		req, callOpts{timeout: ReinstallTimeout})
}

// GetTask is GET /servers/{id}/tasks/{taskId} (scope servers:read).
func (c *Client) GetTask(ctx context.Context, serverID, taskID string) (*TaskEnvelope, error) {
	return call[TaskEnvelope](c, ctx, http.MethodGet, "/servers/"+esc(serverID)+"/tasks/"+esc(taskID), nil, callOpts{retrySafe: true})
}

// Credentials is GET /servers/{id}/credentials (scope servers:credentials,
// owner only): the stored root login.
func (c *Client) Credentials(ctx context.Context, id string) (*CredentialsResult, error) {
	return call[CredentialsResult](c, ctx, http.MethodGet, "/servers/"+esc(id)+"/credentials", nil, callOpts{retrySafe: true})
}

// ResetPassword is POST /servers/{id}/password-reset (scope
// servers:credentials). Files are not touched; the old password stops
// working. Never repeated automatically.
func (c *Client) ResetPassword(ctx context.Context, id string) (*PasswordReset, error) {
	return call[PasswordReset](c, ctx, http.MethodPost, "/servers/"+esc(id)+"/password-reset", nil, callOpts{timeout: PasswordTimeout})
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

// ListOrdersOptions are the paging of GET /orders.
type ListOrdersOptions struct {
	Limit  int    // 1-100; 0 means the API default (20)
	Cursor string // NextCursor of the page before
}

// ListOrders is GET /orders (scope orders or billing:read): one page of
// orders, newest first.
func (c *Client) ListOrders(ctx context.Context, o ListOrdersOptions) (*OrderList, error) {
	q := url.Values{}
	if o.Limit > 0 {
		q.Set("limit", strconv.Itoa(o.Limit))
	}
	if o.Cursor != "" {
		q.Set("cursor", o.Cursor)
	}
	return call[OrderList](c, ctx, http.MethodGet, withQuery("/orders", q), nil, callOpts{retrySafe: true})
}

// AllOrders is every order from o.Cursor on (the first page when empty),
// following nextCursor to the last page, o.Limit per page. Raw is one
// answer shaped like a single page.
func (c *Client) AllOrders(ctx context.Context, o ListOrdersOptions) (*OrderList, error) {
	out := &OrderList{}
	var pages []json.RawMessage
	seen := map[string]bool{}
	for {
		page, err := c.ListOrders(ctx, o)
		if err != nil {
			return nil, err
		}
		out.Orders = append(out.Orders, page.Orders...)
		out.Meta = page.Meta
		pages = append(pages, page.Raw)
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		if seen[*page.NextCursor] || len(pages) >= maxPages {
			return nil, errors.New("GET /orders: the API kept sending more pages; try again later")
		}
		seen[*page.NextCursor] = true
		o.Cursor = *page.NextCursor
	}
	raw, err := mergePages("orders", pages)
	if err != nil {
		return nil, fmt.Errorf("GET /orders: unexpected answer: %w", err)
	}
	out.Raw = raw
	return out, nil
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

// ListSSHKeys is GET /ssh-keys (scope ssh-keys or orders).
func (c *Client) ListSSHKeys(ctx context.Context) (*SSHKeyList, error) {
	return call[SSHKeyList](c, ctx, http.MethodGet, "/ssh-keys", nil, callOpts{retrySafe: true})
}

// CreateSSHKey is POST /ssh-keys (scope ssh-keys). Never send a private
// key: it is refused and nothing is stored.
func (c *Client) CreateSSHKey(ctx context.Context, req SSHKeyRequest) (*SSHKeyEnvelope, error) {
	return call[SSHKeyEnvelope](c, ctx, http.MethodPost, "/ssh-keys", req, callOpts{})
}

// DeleteSSHKey is DELETE /ssh-keys/{id} (scope ssh-keys). Servers that
// already have the key keep it.
func (c *Client) DeleteSSHKey(ctx context.Context, id string) (*MessageResult, error) {
	return call[MessageResult](c, ctx, http.MethodDelete, "/ssh-keys/"+esc(id), nil, callOpts{retrySafe: true})
}

// ListWebhooks is GET /webhooks (scope webhooks).
func (c *Client) ListWebhooks(ctx context.Context) (*WebhookList, error) {
	return call[WebhookList](c, ctx, http.MethodGet, "/webhooks", nil, callOpts{retrySafe: true})
}

// CreateWebhook is POST /webhooks (scope webhooks). The answer carries the
// signing secret, shown only this once. Never repeated automatically: a
// repeat would add a second webhook.
func (c *Client) CreateWebhook(ctx context.Context, req WebhookRequest) (*WebhookSecret, error) {
	return call[WebhookSecret](c, ctx, http.MethodPost, "/webhooks", req, callOpts{})
}

// DeleteWebhook is DELETE /webhooks/{id} (scope webhooks).
func (c *Client) DeleteWebhook(ctx context.Context, id string) (*MessageResult, error) {
	return call[MessageResult](c, ctx, http.MethodDelete, "/webhooks/"+esc(id), nil, callOpts{retrySafe: true})
}

// RotateWebhookSecret is POST /webhooks/{id}/rotate-secret (scope
// webhooks). The old secret stops working at once. Never repeated
// automatically.
func (c *Client) RotateWebhookSecret(ctx context.Context, id string) (*WebhookSecret, error) {
	return call[WebhookSecret](c, ctx, http.MethodPost, "/webhooks/"+esc(id)+"/rotate-secret", nil, callOpts{})
}

// TestWebhook is POST /webhooks/{id}/test (scope webhooks): sends the test
// event now and says whether it arrived.
func (c *Client) TestWebhook(ctx context.Context, id string) (*WebhookTest, error) {
	return call[WebhookTest](c, ctx, http.MethodPost, "/webhooks/"+esc(id)+"/test", nil, callOpts{})
}
