package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(t *testing.T, h http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(srv.URL, "velo_test", "velordp-cli/test")
	var waits []time.Duration
	c.Sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	return c, &waits
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func TestSendsTokenAndUserAgentAndDecodes(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer velo_test" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "velordp-cli/test" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.URL.Path != "/servers/abc" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"server":{"id":"abc","name":"web-01","type":"lxc","product":"lxc","status":"active","ip":"203.0.113.9","port":20022,"resources":{"vcpu":1,"ramGb":2,"storageGb":25},"newField":1},"status":{"state":"running","uptimeSeconds":60}}`)
	})
	d, err := c.GetServer(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if d.Server.DisplayName() != "web-01" || d.Server.SSHPort() != 20022 || !d.Server.SharedIPv4() {
		t.Errorf("server decoded wrong: %+v", d.Server)
	}
	if d.Server.SSHAddress() != "203.0.113.9:20022" {
		t.Errorf("SSHAddress = %q", d.Server.SSHAddress())
	}
	if d.Status == nil || d.Status.State != "running" {
		t.Errorf("status = %+v", d.Status)
	}
	if !strings.Contains(string(d.Raw), "newField") {
		t.Error("Raw must keep fields the client does not know")
	}
}

func TestDedicatedIPv4UsesPort22(t *testing.T) {
	ip := "198.51.100.7"
	s := Server{ID: "x", IP: &ip}
	if s.SSHPort() != 22 || s.SharedIPv4() {
		t.Errorf("port = %d shared = %v", s.SSHPort(), s.SharedIPv4())
	}
}

func TestErrorEnvelope(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 403, "insufficient_scope", "This token is missing the required 'servers:read' scope.")
	})
	_, err := c.ListServers(context.Background(), ListServersOptions{})
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *Error, got %T %v", err, err)
	}
	if apiErr.Status != 403 || apiErr.Code != "insufficient_scope" || !strings.Contains(apiErr.Message, "servers:read") {
		t.Errorf("got %+v", apiErr)
	}
	if ErrorCode(err) != "insufficient_scope" {
		t.Errorf("ErrorCode = %q", ErrorCode(err))
	}
}

func TestNonJSONErrorStillReadable(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, "<html>not here</html>")
	})
	_, err := c.GetServer(context.Background(), "x")
	if !IsNotFound(err) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestRateLimitWaitsRetryAfterAndRepeats(t *testing.T) {
	var calls int32
	c, waits := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.Header().Set("Retry-After", "7")
			writeErr(w, 429, "rate_limited", "Too many requests: this token may make 100 per minute.")
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"action":"reboot"}`)
	})
	// Even a power action is repeated after 429: it was refused before it ran.
	res, err := c.Power(context.Background(), "abc", "reboot")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || calls != 2 {
		t.Errorf("ok=%v calls=%d", res.OK, calls)
	}
	if len(*waits) != 1 || (*waits)[0] != 7*time.Second {
		t.Errorf("waits = %v, want [7s]", *waits)
	}
}

func TestPowerIsNotRepeatedAfterServerError(t *testing.T) {
	var calls int32
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		writeErr(w, 503, "unavailable", "The API is temporarily unavailable.")
	})
	if _, err := c.Power(context.Background(), "abc", "reboot"); err == nil {
		t.Fatal("want an error")
	}
	if calls != 1 {
		t.Errorf("a reboot must never be sent twice automatically; calls = %d", calls)
	}
}

func TestReadsAreRepeatedAfterServerError(t *testing.T) {
	var calls int32
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			writeErr(w, 503, "unavailable", "Try again.")
			return
		}
		_, _ = io.WriteString(w, `{"balance":{"cents":12550,"amount":125.5,"currency":"EUR","locked":false}}`)
	})
	b, err := c.Balance(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Balance.Cents != 12550 || calls != 3 {
		t.Errorf("cents=%d calls=%d", b.Balance.Cents, calls)
	}
}

func TestOrderSendsIdempotencyKeyAndRepeatsInProgress(t *testing.T) {
	var calls int32
	var keys []string
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["planId"] != "lxc-micro" || body["os"] != "ubuntu-24.04" || body["billingCycle"] != "monthly" {
			t.Errorf("body = %v", body)
		}
		if _, ok := body["dryRun"]; ok {
			t.Errorf("dryRun must be left out of a real order: %v", body)
		}
		if atomic.AddInt32(&calls, 1) == 1 {
			writeErr(w, 409, "idempotency_in_progress", "Still being processed.")
			return
		}
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"order":{"id":"o1","status":"paid","planId":"lxc-micro","quantity":1,"amount":1.61,"currency":"EUR","paymentMethod":"balance","ready":false,"servers":[]},"pricing":{"planId":"lxc-micro","quantity":1,"billingCycle":"monthly","listCents":179,"totalCents":161,"discount":{"kind":"reseller","percent":10,"cents":18}}}`)
	})
	res, err := c.CreateOrder(context.Background(), OrderRequest{PlanID: "lxc-micro", OS: "ubuntu-24.04", BillingCycle: "monthly"}, "key-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Order == nil || res.Order.ID != "o1" || !res.Replayed || res.Pricing.TotalCents != 161 {
		t.Errorf("got %+v", res)
	}
	if len(keys) != 2 || keys[0] != "key-1" || keys[1] != "key-1" {
		t.Errorf("the same key must be sent on every attempt: %v", keys)
	}
}

func TestMoneyCallsRefuseToRunWithoutKey(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request may be sent")
	})
	ctx := context.Background()
	if _, err := c.CreateOrder(ctx, OrderRequest{PlanID: "lxc-micro"}, ""); err == nil {
		t.Error("CreateOrder without key must fail")
	}
	if _, err := c.Extend(ctx, "s", ExtendRequest{Months: 1}, ""); err == nil {
		t.Error("Extend without key must fail")
	}
	if _, err := c.Upgrade(ctx, "s", UpgradeRequest{PlanID: "kvm-plus"}, ""); err == nil {
		t.Error("Upgrade without key must fail")
	}
}

func TestDryRunNeedsNoKey(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "" {
			t.Error("a dry run sends no key")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["dryRun"] != true || body["months"] != float64(3) {
			t.Errorf("body = %v", body)
		}
		_, _ = io.WriteString(w, `{"dryRun":true,"extension":{"months":3,"listCents":2700,"totalCents":2430,"discount":{"kind":"reseller","percent":10,"cents":270},"paidUntil":"2027-03-01T00:00:00.000Z"}}`)
	})
	res, err := c.Extend(context.Background(), "s1", ExtendRequest{Months: 3, DryRun: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Extension.TotalCents != 2430 {
		t.Errorf("got %+v", res)
	}
}

func TestListServersQuery(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("status") != "active" || q.Get("clientLabel") != "ACME Ltd" || q.Get("q") != "web" {
			t.Errorf("query = %v", q)
		}
		_, _ = io.WriteString(w, `{"servers":[]}`)
	})
	label := "ACME Ltd"
	if _, err := c.ListServers(context.Background(), ListServersOptions{Status: "active", ClientLabel: &label, Query: "web"}); err != nil {
		t.Fatal(err)
	}
}

func TestSetLabelSendsNullToRemove(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPatch || string(b) != `{"clientLabel":null}` {
			t.Errorf("%s %s", r.Method, b)
		}
		_, _ = io.WriteString(w, `{"server":{"id":"s1","clientLabel":null}}`)
	})
	if _, err := c.SetLabel(context.Background(), "s1", nil); err != nil {
		t.Fatal(err)
	}
}

func TestIdempotencyKeyIsUUIDv4(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		k := NewIdempotencyKey()
		if !re.MatchString(k) || seen[k] {
			t.Fatalf("bad or repeated key %q", k)
		}
		seen[k] = true
	}
}

func TestLongRetryAfterIsReturnedNotWaitedOut(t *testing.T) {
	var calls int32
	c, waits := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Retry-After", "3600")
		writeErr(w, 429, "rate_limited", "Too many orders: an account may place 60 an hour.")
	})
	_, err := c.CreateOrder(context.Background(), OrderRequest{PlanID: "lxc-micro"}, "key-1")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != time.Hour {
		t.Fatalf("want the 429 with RetryAfter 1h, got %v", err)
	}
	if calls != 1 || len(*waits) != 0 {
		t.Errorf("never repeated before Retry-After: calls=%d waits=%v", calls, *waits)
	}
}

func TestRetryAfterAsHTTPDate(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if d := retryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now); d != 90*time.Second {
		t.Errorf("date: %v", d)
	}
	if d := retryAfter("17", now); d != 17*time.Second {
		t.Errorf("seconds: %v", d)
	}
	if d := retryAfter("soon", now); d != 0 {
		t.Errorf("unreadable: %v", d)
	}
}

func TestRateLimitHeadersAreRead(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Limit", "100")
		w.Header().Set("RateLimit-Remaining", "0")
		w.Header().Set("RateLimit-Reset", "42")
		_, _ = io.WriteString(w, `{"balance":{"cents":1,"amount":0.01,"currency":"EUR","locked":false}}`)
	})
	b, err := c.Balance(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rl := b.RateLimit
	if rl == nil || rl.Limit != 100 || rl.Remaining != 0 || rl.Reset != 42*time.Second || b.StatusCode != 200 {
		t.Errorf("got %+v (status %d)", rl, b.StatusCode)
	}
}

func TestReinstallStartsATaskToFollow(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /servers/s1/reinstall":
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"os":"debian-13"}` {
				t.Errorf("body = %s", b)
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"ok":true,"task":{"id":"t1","serverId":"s1","kind":"reinstall","status":"pending","error":null,"createdAt":"2026-12-10T09:30:00.000Z","finishedAt":null}}`)
		case "GET /servers/s1/tasks/t1":
			_, _ = io.WriteString(w, `{"task":{"id":"t1","serverId":"s1","kind":"reinstall","status":"failed","error":"The node refused the rebuild.","createdAt":"2026-12-10T09:30:00.000Z","finishedAt":"2026-12-10T09:31:00.000Z"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	res, err := c.Reinstall(context.Background(), "s1", ReinstallRequest{OS: "debian-13"})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusAccepted || res.Finished() || res.Task == nil || res.Task.ID != "t1" || res.Task.Done() {
		t.Fatalf("got %+v", res)
	}
	env, err := c.GetTask(context.Background(), "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !env.Task.Done() || env.Task.Status != TaskFailed || env.Task.Error == nil || *env.Task.Error != "The node refused the rebuild." {
		t.Errorf("got %+v", env.Task)
	}
}

func TestAllServersFollowsNextCursor(t *testing.T) {
	pages := map[string]string{
		"":   `{"servers":[{"id":"a","access":"owner","portForwards":null}],"nextCursor":"c1"}`,
		"c1": `{"servers":[{"id":"b","access":"manager","portForwards":[{"publicPort":20022,"containerPort":22,"protocol":"tcp","label":"SSH"}]}],"nextCursor":"c2"}`,
		"c2": `{"servers":[],"nextCursor":null}`,
	}
	var seen []string
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		seen = append(seen, q.Get("cursor"))
		if q.Get("limit") != "100" || q.Get("include") != "shared" {
			t.Errorf("query = %v", q)
		}
		_, _ = io.WriteString(w, pages[q.Get("cursor")])
	})
	list, err := c.AllServers(context.Background(), ListServersOptions{IncludeShared: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Servers) != 2 || list.Servers[1].ID != "b" || !list.Servers[1].Shared() || len(list.Servers[1].PortForwards) != 1 || list.Servers[0].PortForwards != nil {
		t.Errorf("got %+v", list.Servers)
	}
	if strings.Join(seen, ",") != ",c1,c2" {
		t.Errorf("cursors sent = %v", seen)
	}
	if got := string(list.Raw); got != `{"nextCursor":null,"servers":[{"id":"a","access":"owner","portForwards":null},{"id":"b","access":"manager","portForwards":[{"publicPort":20022,"containerPort":22,"protocol":"tcp","label":"SSH"}]}]}` {
		t.Errorf("merged raw = %s", got)
	}
}

func TestAllOrdersStopsOnARepeatedCursor(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"orders":[],"nextCursor":"same"}`)
	})
	if _, err := c.AllOrders(context.Background(), ListOrdersOptions{Limit: 50}); err == nil {
		t.Error("a cursor that repeats must not loop for ever")
	}
}

func TestPlanSpecs(t *testing.T) {
	var p Plan
	if err := json.Unmarshal([]byte(`{"id":"vds-core-2","category":"vds","name":"Core-2","price":7.99,"specs":{"cores":2,"ramGb":4,"storageGb":60,"ipv4":"dedicated","traffic":"Unmetered"}}`), &p); err != nil {
		t.Fatal(err)
	}
	if n, ok := p.SpecInt("vcpu", "cores"); !ok || n != 2 {
		t.Errorf("cores = %d %v", n, ok)
	}
	if p.SpecString("traffic") != "Unmetered" {
		t.Errorf("traffic = %q", p.SpecString("traffic"))
	}
}
