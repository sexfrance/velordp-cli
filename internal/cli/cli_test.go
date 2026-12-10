package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
)

// fakeAPI is a small in-memory VeloRDP API.
type fakeAPI struct {
	mu       sync.Mutex
	requests []recorded
	balance  int64
	locked   bool
	servers  []map[string]any
	// shared are servers other accounts share with you (include=shared).
	shared []map[string]any
	orders []map[string]any
	// pageCap: pages hold at most this many items even when a bigger limit
	// is asked (0: no cap), so tests can make the client follow cursors.
	pageCap int
	scopes  []string
	// tokenScopeless: /account answers insufficient_scope.
	tokenScopeless bool
	// taskPolls: how many reads of a reinstall task answer pending first.
	taskPolls int
	taskError string // the task fails with this reason
	// credPending: how many credential reads answer pending first.
	credPending int
	deleteCode  string // DELETE /servers/{id} answers 409 with this code
	keys        []map[string]any
	webhooks    []map[string]any
	delivered   bool // POST /webhooks/{id}/test
}

type recorded struct {
	Method, Path, Key string
	Query             url.Values
	Body              map[string]any
}

// page cuts items like the API: oldest first, limit per page, the cursor is
// the index of the first item.
func (f *fakeAPI) page(items []map[string]any, q url.Values) ([]map[string]any, any) {
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		return items, nil
	}
	if f.pageCap > 0 && limit > f.pageCap {
		limit = f.pageCap
	}
	start, _ := strconv.Atoi(q.Get("cursor"))
	if start > len(items) {
		start = len(items)
	}
	end := min(start+limit, len(items))
	var next any
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[start:end], next
}

func (f *fakeAPI) calls(method, path string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, r := range f.requests {
		if r.Method == method && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func server(id, name, status, ip string, port any, label any) map[string]any {
	var forwards any
	if port != nil {
		forwards = []any{
			map[string]any{"publicPort": port, "containerPort": 22, "protocol": "tcp", "label": "SSH"},
			map[string]any{"publicPort": 20023, "containerPort": 80, "protocol": "tcp", "label": nil},
		}
	}
	return map[string]any{
		"id": id, "name": name, "type": "lxc", "product": "lxc", "status": status,
		"plan":      map[string]any{"id": "lxc-micro", "name": "Micro", "specs": map[string]any{"vcpu": 1}},
		"resources": map[string]any{"vcpu": 1, "ramGb": 2, "storageGb": 25},
		"os":        "ubuntu-24.04", "ip": ip, "port": port, "portForwards": forwards, "price": 1.79, "currency": "EUR",
		"billingCycle": "monthly", "createdAt": "2026-11-01T12:00:00.000Z", "expiresAt": "2026-12-01T12:00:00.000Z",
		"clientLabel": label, "access": "owner",
	}
}

func sharedServer(id, name, ip string) map[string]any {
	s := server(id, name, "active", ip, nil, nil)
	s["access"], s["price"], s["billingCycle"] = "manager", nil, nil
	return s
}

func order(id, created string) map[string]any {
	return map[string]any{"id": id, "status": "paid", "planId": "lxc-micro", "quantity": 1, "billingCycle": "monthly", "termMonths": 1,
		"amount": 1.61, "currency": "EUR", "paymentMethod": "balance", "discount": nil, "clientLabel": nil, "ready": true,
		"createdAt": created, "servers": []any{}}
}

func task(status string, errText any) map[string]any {
	finished := any(nil)
	if status != "pending" {
		finished = "2026-12-10T09:34:10.000Z"
	}
	return map[string]any{"id": "0d9c8b7a-6f5e-4d3c-2b1a-0f9e8d7c6b5a", "serverId": "9a1b2c3d-0000-4000-8000-000000000001", "kind": "reinstall",
		"status": status, "error": errText, "createdAt": "2026-12-10T09:30:00.000Z", "finishedAt": finished}
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		balance: 12550,
		servers: []map[string]any{
			server("3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13", "web-01", "active", "203.0.113.42", 20022, "ACME Ltd"),
			server("9a1b2c3d-0000-4000-8000-000000000001", "db-01", "active", "198.51.100.7", nil, nil),
			server("77777777-0000-4000-8000-000000000002", "old-01", "terminated", "198.51.100.8", nil, nil),
		},
		shared: []map[string]any{sharedServer("55555555-0000-4000-8000-000000000005", "partner-01", "192.0.2.5")},
		orders: []map[string]any{order("o-3", "2026-12-03T10:00:00.000Z"), order("o-2", "2026-12-02T10:00:00.000Z"), order("o-1", "2026-12-01T10:00:00.000Z")},
		scopes: []string{"servers:read", "servers:power", "servers:provision", "servers:credentials", "billing:read", "orders", "ssh-keys", "webhooks"},
		keys: []map[string]any{{"id": "k-1", "name": "laptop", "type": "ssh-ed25519", "bits": 256,
			"fingerprint": "SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU", "isDefault": true, "createdAt": "2026-12-01T09:30:00.000Z"}},
		webhooks: []map[string]any{{"id": "w-1", "label": "Billing system", "address": "hooks.example.com/…", "events": []string{"server.alert"},
			"enabled": true, "createdAt": "2026-12-01T09:30:00.000Z", "lastDeliveryAt": nil, "lastStatus": nil}},
		delivered: true,
	}
}

// findServer is a server of yours, or one shared with you, by id.
func (f *fakeAPI) findServer(id string) map[string]any {
	for _, s := range append(append([]map[string]any{}, f.servers...), f.shared...) {
		if s["id"] == id {
			return s
		}
	}
	return nil
}

func (f *fakeAPI) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			if len(b) > 0 {
				_ = json.Unmarshal(b, &body)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, recorded{r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"), r.URL.Query(), body})

		send := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("RateLimit-Limit", "100")
			w.Header().Set("RateLimit-Remaining", "99")
			w.Header().Set("RateLimit-Reset", "60")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(status int, code, msg string) {
			send(status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
		}
		if r.Header.Get("Authorization") == "Bearer velo_bad" {
			fail(401, "invalid_token", "Invalid API token.")
			return
		}

		path := strings.TrimPrefix(r.URL.Path, "/api/v1")
		q := r.URL.Query()
		serverID := ""
		if rest, ok := strings.CutPrefix(path, "/servers/"); ok {
			serverID, _, _ = strings.Cut(rest, "/")
		}
		switch {
		case r.Method == "GET" && path == "/token":
			send(200, map[string]any{
				"token":   map[string]any{"id": "t1", "name": "ci", "prefix": "velo_go", "scopes": f.scopes, "createdAt": "2026-12-01T09:00:00.000Z", "expiresAt": nil, "lastUsedAt": "2026-12-10T09:00:00.000Z"},
				"account": map[string]any{"id": "u1", "email": "o***@example.com"},
			})
		case r.Method == "GET" && path == "/account":
			if f.tokenScopeless {
				fail(403, "insufficient_scope", "This token is missing the required 'account:read' scope.")
				return
			}
			send(200, map[string]any{"id": "u1", "email": "ops@example.com", "name": "Ops", "role": "user"})
		case r.Method == "GET" && path == "/balance":
			send(200, map[string]any{"balance": map[string]any{"cents": f.balance, "amount": float64(f.balance) / 100, "currency": "EUR", "locked": f.locked}})
		case r.Method == "GET" && path == "/catalog":
			send(200, map[string]any{
				"plans": []any{
					map[string]any{"id": "lxc-micro", "category": "lxc", "name": "Micro", "price": 1.79, "specs": map[string]any{"vcpu": 1, "ramGb": 2, "storageGb": 25, "ipv4": "shared", "traffic": "1 TB"}, "backupSlotsIncluded": 1, "hourlyRateE4": 25},
					map[string]any{"id": "vds-core-2", "category": "vds", "name": "Core-2", "price": 7.99, "specs": map[string]any{"cores": 2, "ramGb": 4, "storageGb": 60, "ipv4": "dedicated", "traffic": "Unmetered"}, "backupSlotsIncluded": 1, "hourlyRateE4": 111},
				},
				"images": []any{
					map[string]any{"id": "ubuntu-24.04", "label": "Ubuntu 24.04 LTS", "family": "ubuntu", "version": "24.04", "lts": true, "kinds": []string{"lxc", "kvm", "vds"}},
					map[string]any{"id": "windows-2025", "label": "Windows Server 2025 (Evaluation)", "family": "windows", "version": "2025", "lts": false, "kinds": []string{"kvm"}},
				},
				"addons":        map[string]any{"dedicated_ipv4": map[string]any{"price": 1.4}},
				"billingCycles": []any{map[string]any{"id": "monthly", "label": "Monthly", "months": 1, "discountPercent": 0}, map[string]any{"id": "annually", "label": "Annually", "months": 12, "discountPercent": 16.67, "badge": "2 months free"}},
				"customBuilds":  []any{map[string]any{"id": "kvm-custom", "category": "kvm"}, map[string]any{"id": "lxc-custom", "category": "lxc"}},
				"terms":         map[string]any{"customMonths": map[string]any{"idFormat": "custom-<months>", "minMonths": 1, "maxMonths": 12}},
			})
		case r.Method == "GET" && path == "/servers":
			all := f.servers
			if q.Get("include") == "shared" {
				all = append(append([]map[string]any{}, f.servers...), f.shared...)
			}
			items, next := f.page(all, q)
			send(200, map[string]any{"servers": items, "nextCursor": next})
		case r.Method == "GET" && serverID != "" && strings.Count(path, "/") == 2:
			if s := f.findServer(serverID); s != nil {
				send(200, map[string]any{"server": s, "status": map[string]any{"state": "running", "uptimeSeconds": 90000}})
				return
			}
			fail(404, "not_found", "Server not found.")
		case r.Method == "POST" && strings.HasSuffix(path, "/power"):
			send(200, map[string]any{"ok": true, "action": body["action"]})
		case r.Method == "POST" && strings.HasSuffix(path, "/reinstall"):
			if body["wait"] == true {
				send(200, map[string]any{"ok": true, "status": "active", "task": task("ok", nil), "credentials": map[string]any{"username": "root", "password": "Xq7-waited"}})
				return
			}
			send(202, map[string]any{"ok": true, "task": task("pending", nil)})
		case r.Method == "GET" && strings.Contains(path, "/tasks/"):
			switch {
			case f.taskPolls > 0:
				f.taskPolls--
				send(200, map[string]any{"task": task("pending", nil)})
			case f.taskError != "":
				send(200, map[string]any{"task": task("failed", f.taskError)})
			default:
				send(200, map[string]any{"task": task("ok", nil)})
			}
		case r.Method == "GET" && strings.HasSuffix(path, "/credentials"):
			pending := f.credPending > 0
			if pending {
				f.credPending--
			}
			send(200, map[string]any{"credentials": map[string]any{"username": "root", "password": "Xq7-example"}, "pending": pending})
		case r.Method == "POST" && strings.HasSuffix(path, "/password-reset"):
			send(200, map[string]any{"username": "root", "password": "Np4-example", "pending": false})
		case r.Method == "DELETE" && serverID != "":
			if f.deleteCode != "" {
				fail(409, f.deleteCode, "Refused: "+f.deleteCode+".")
				return
			}
			send(200, map[string]any{"ok": true, "status": "terminated", "billing": "none"})
		case r.Method == "PATCH" && serverID != "":
			s := server(serverID, "web-01", "active", "203.0.113.42", 20022, body["clientLabel"])
			send(200, map[string]any{"server": s})
		case r.Method == "POST" && strings.HasSuffix(path, "/extend"):
			ext := map[string]any{"months": body["months"], "listCents": 179, "totalCents": 161, "discount": map[string]any{"kind": "reseller", "percent": 10, "cents": 18, "label": "Reseller: -10 %"}, "paidUntil": "2027-01-01T12:00:00.000Z"}
			if body["dryRun"] == true {
				send(200, map[string]any{"dryRun": true, "extension": ext})
				return
			}
			if r.Header.Get("Idempotency-Key") == "" {
				fail(400, "idempotency_key_required", "Send an Idempotency-Key header.")
				return
			}
			if body["expectedAmountCents"] != float64(161) {
				fail(409, "price_changed", "The price is now 1.61 EUR.")
				return
			}
			ext["paymentId"] = "pay-1"
			ext["expiresAt"] = "2027-01-01T12:00:00.000Z"
			ext["status"] = "active"
			send(200, map[string]any{"extension": ext})
		case r.Method == "POST" && path == "/orders":
			pricing := map[string]any{"planId": body["planId"], "quantity": 1, "billingCycle": "monthly", "termMonths": 1, "perMonthCents": 179, "listCents": 179, "totalCents": 161, "discount": map[string]any{"kind": "reseller", "percent": 10, "cents": 18, "label": nil}, "hourlyRateE4": nil}
			if body["dryRun"] == true {
				send(200, map[string]any{"dryRun": true, "pricing": pricing, "balance": map[string]any{"cents": f.balance, "requiredCents": 161, "coversIt": f.balance >= 161, "locked": f.locked}})
				return
			}
			if r.Header.Get("Idempotency-Key") == "" {
				fail(400, "idempotency_key_required", "Send an Idempotency-Key header.")
				return
			}
			if v, ok := body["expectedAmountCents"]; ok && v != float64(161) {
				fail(409, "price_changed", "The price is now 1.61 EUR.")
				return
			}
			send(201, map[string]any{"order": map[string]any{"id": "o-1", "status": "paid", "planId": body["planId"], "quantity": 1, "billingCycle": "monthly", "amount": 1.61, "currency": "EUR", "paymentMethod": "balance", "ready": false, "servers": []any{}}, "pricing": pricing})
		case r.Method == "GET" && path == "/orders":
			if q.Get("limit") == "" {
				q.Set("limit", "20")
			}
			items, next := f.page(f.orders, q)
			send(200, map[string]any{"orders": items, "nextCursor": next})
		case r.Method == "GET" && path == "/orders/o-1":
			s := server("aaaaaaaa-0000-4000-8000-000000000009", "new-01", "active", "203.0.113.50", 20122, nil)
			send(200, map[string]any{"order": map[string]any{"id": "o-1", "status": "paid", "planId": "lxc-micro", "quantity": 1, "amount": 1.61, "currency": "EUR", "paymentMethod": "balance", "ready": true, "servers": []any{s}}})
		case r.Method == "GET" && path == "/ssh-keys":
			send(200, map[string]any{"keys": f.keys})
		case r.Method == "POST" && path == "/ssh-keys":
			name := body["name"]
			if name == nil {
				name = "you@laptop"
			}
			k := map[string]any{"id": "k-2", "name": name, "type": "ssh-ed25519", "bits": 256, "fingerprint": "SHA256:abc", "isDefault": false, "createdAt": "2026-12-10T09:30:00.000Z"}
			f.keys = append(f.keys, k)
			send(201, map[string]any{"key": k})
		case r.Method == "DELETE" && strings.HasPrefix(path, "/ssh-keys/"):
			send(200, map[string]any{"ok": true, "message": "The SSH key was deleted."})
		case r.Method == "GET" && path == "/webhooks":
			send(200, map[string]any{"webhooks": f.webhooks})
		case r.Method == "POST" && path == "/webhooks":
			wh := map[string]any{"id": "w-2", "label": body["label"], "address": "hooks.example.com/…", "events": api.WebhookEvents,
				"enabled": true, "createdAt": "2026-12-10T09:30:00.000Z", "lastDeliveryAt": nil, "lastStatus": nil}
			send(201, map[string]any{"webhook": wh, "secret": "whsec_new-example"})
		case r.Method == "DELETE" && strings.HasPrefix(path, "/webhooks/"):
			send(200, map[string]any{"ok": true, "message": "The webhook was removed."})
		case r.Method == "POST" && strings.HasSuffix(path, "/rotate-secret"):
			send(200, map[string]any{"webhook": f.webhooks[0], "secret": "whsec_rotated-example"})
		case r.Method == "POST" && strings.HasPrefix(path, "/webhooks/") && strings.HasSuffix(path, "/test"):
			if f.delivered {
				send(200, map[string]any{"delivered": true, "httpStatus": 200, "message": "Your endpoint answered 200."})
				return
			}
			send(200, map[string]any{"delivered": false, "httpStatus": nil, "message": "No answer within 8 seconds."})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			fail(404, "not_found", "Not found.")
		}
	})
}

type run struct {
	code     int
	out, err string
}

type harness struct {
	t        *testing.T
	api      *fakeAPI
	url      string
	cfgPath  string
	terminal bool
	stdin    string
	sshRuns  [][]string
}

func newHarness(t *testing.T) *harness {
	f := newFakeAPI()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return &harness{t: t, api: f, url: srv.URL + "/api/v1", cfgPath: filepath.Join(t.TempDir(), "velordp", "config.json")}
}

func (h *harness) run(args ...string) run {
	h.t.Helper()
	var out, errb bytes.Buffer
	env := &Env{
		In:  strings.NewReader(h.stdin),
		Out: &out,
		Err: &errb,
		Getenv: func(k string) string {
			switch k {
			case EnvAPIURL:
				return h.url
			case "VELORDP_CONFIG":
				return h.cfgPath
			}
			return ""
		},
		StdinIsTerminal: func() bool { return h.terminal },
		ReadSecret:      func() (string, error) { return h.stdin, nil },
		RunSSH: func(path string, a []string) error {
			h.sshRuns = append(h.sshRuns, append([]string{path}, a...))
			return nil
		},
		LookPath: func(string) (string, error) { return "/usr/bin/ssh", nil },
		Sleep:    func(context.Context, time.Duration) error { return nil },
		ConfigureClient: func(c *api.Client) {
			c.Sleep = func(context.Context, time.Duration) error { return nil }
		},
		Build: BuildInfo{Version: "1.2.3", Commit: "abc", Date: "today"},
	}
	code := Execute(context.Background(), env, args)
	return run{code, out.String(), errb.String()}
}

func (h *harness) login() {
	h.t.Helper()
	if r := h.run("login", "--token", "velo_good"); r.code != 0 {
		h.t.Fatalf("login failed: %+v", r)
	}
}

func TestNotLoggedInSaysWhatToDo(t *testing.T) {
	h := newHarness(t)
	r := h.run("servers", "list")
	if r.code != 1 || !strings.Contains(r.err, "velordp login") || !strings.Contains(r.err, TokenURL) {
		t.Errorf("got %+v", r)
	}
}

func TestLoginSavesTokenPrivately(t *testing.T) {
	h := newHarness(t)
	h.stdin = "velo_good\n"
	r := h.run("login", "--with-token")
	if r.code != 0 || !strings.Contains(r.out, "o***@example.com") || !strings.Contains(r.out, "servers:credentials") {
		t.Fatalf("got %+v", r)
	}
	b, err := os.ReadFile(h.cfgPath)
	if err != nil || !strings.Contains(string(b), "velo_good") {
		t.Fatalf("config = %s, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(h.cfgPath)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %o", info.Mode().Perm())
		}
	}
	if r := h.run("logout"); r.code != 0 {
		t.Fatalf("logout: %+v", r)
	}
	if _, err := os.Stat(h.cfgPath); !os.IsNotExist(err) {
		t.Errorf("logout must remove the token file")
	}
}

func TestLoginRefusesABadTokenAndSavesNothing(t *testing.T) {
	h := newHarness(t)
	r := h.run("login", "--token", "velo_bad")
	if r.code != 1 || !strings.Contains(r.err, "Nothing was saved") {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(h.cfgPath); !os.IsNotExist(err) {
		t.Error("nothing may be saved")
	}
	r = h.run("login", "--token", "not-a-token")
	if r.code != 1 || !strings.Contains(r.err, "velo_") {
		t.Errorf("got %+v", r)
	}
}

func TestLoginAcceptsATokenWithAnyScopes(t *testing.T) {
	h := newHarness(t)
	h.api.tokenScopeless = true
	h.api.scopes = []string{}
	r := h.run("login", "--token", "velo_good")
	if r.code != 0 || !strings.Contains(r.out, "o***@example.com") || !strings.Contains(r.out, "none") {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("GET", "/api/v1/account")); n != 0 {
		t.Errorf("login checks the token with GET /token, which needs no scope; /account calls = %d", n)
	}
}

func TestTokenCommandShowsScopes(t *testing.T) {
	h := newHarness(t)
	h.login()
	for _, name := range []string{"token", "whoami"} {
		r := h.run(name)
		if r.code != 0 || !strings.Contains(r.out, "ci (velo_go...)") || !strings.Contains(r.out, "servers:credentials") || !strings.Contains(r.out, "never") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	r := h.run("token", "--json")
	var got struct{ Token struct{ Scopes []string } }
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || len(got.Token.Scopes) == 0 {
		t.Errorf("--json: %+v", r)
	}
}

func TestServersListHidesTerminated(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "list")
	if r.code != 0 || !strings.Contains(r.out, "web-01") || strings.Contains(r.out, "old-01") || !strings.Contains(r.out, "1 terminated") {
		t.Errorf("got %+v", r)
	}
	if !strings.Contains(r.out, "20022") {
		t.Errorf("the forwarded SSH port must be shown: %s", r.out)
	}

	r = h.run("servers", "list", "--json")
	var got struct{ Servers []map[string]any }
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, r.out)
	}
	if len(got.Servers) != 2 || got.Servers[0]["clientLabel"] != "ACME Ltd" {
		t.Errorf("got %+v", got)
	}

	r = h.run("servers", "list", "--all", "--json")
	if err := json.Unmarshal([]byte(r.out), &got); err != nil || len(got.Servers) != 3 {
		t.Errorf("--all: %v %d", err, len(got.Servers))
	}
}

func TestResolveServerByNameIPLabelAndPrefix(t *testing.T) {
	h := newHarness(t)
	h.login()
	for _, ref := range []string{"web-01", "203.0.113.42", "acme ltd", "3f6c2a"} {
		r := h.run("servers", "get", ref, "--json")
		if r.code != 0 || !strings.Contains(r.out, "3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13") {
			t.Errorf("%q: %+v", ref, r)
		}
	}
	r := h.run("servers", "get", "nope")
	if r.code != 1 || !strings.Contains(r.err, "no server matches") {
		t.Errorf("got %+v", r)
	}
}

func TestMatchServerAmbiguity(t *testing.T) {
	a, b := "same", "same"
	servers := []api.Server{{ID: "1111aaaa-0000", Name: &a, Status: "active"}, {ID: "2222bbbb-0000", Name: &b, Status: "active"}}
	if _, err := matchServer(servers, "same"); err == nil || !strings.Contains(err.Error(), "matches 2 servers") {
		t.Errorf("got %v", err)
	}
	// A live server wins over a terminated one with the same name.
	servers[1].Status = "terminated"
	s, err := matchServer(servers, "same")
	if err != nil || s.ID != "1111aaaa-0000" {
		t.Errorf("got %v %v", s.ID, err)
	}
}

func TestPowerActions(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "reboot", "web-01")
	if r.code != 0 || !strings.Contains(r.out, "rebooted") {
		t.Errorf("got %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/servers/3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13/power")
	if len(calls) != 1 || calls[0].Body["action"] != "reboot" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestOrderPricesFirstAndNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.login()

	// No terminal and no --yes: priced, never ordered.
	r := h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--cycle", "monthly")
	if r.code != ExitCancelled || !strings.Contains(r.out, "1.61 EUR") || !strings.Contains(r.err, "--yes") {
		t.Errorf("got %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/orders")
	if len(calls) != 1 || calls[0].Body["dryRun"] != true || calls[0].Key != "" {
		t.Fatalf("only a dry run may be sent: %+v", calls)
	}

	// Answered no at the terminal.
	h.terminal, h.stdin = true, "n\n"
	r = h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04")
	if r.code != ExitCancelled || !strings.Contains(r.err, "Nothing was changed") {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("POST", "/api/v1/orders")); n != 2 {
		t.Fatalf("calls = %d", n)
	}

	// Answered yes.
	h.stdin = "y\n"
	r = h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--wait")
	if r.code != 0 || !strings.Contains(r.out, "o-1") || !strings.Contains(r.out, "ssh -p 20122 root@203.0.113.50") {
		t.Errorf("got %+v", r)
	}
	calls = h.api.calls("POST", "/api/v1/orders")
	last := calls[len(calls)-1]
	if last.Key == "" || last.Body["dryRun"] != nil || last.Body["planId"] != "lxc-micro" || last.Body["os"] != "ubuntu-24.04" || last.Body["billingCycle"] != "monthly" {
		t.Errorf("real order = %+v", last)
	}
}

func TestOrderDryRunJSON(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--dry-run", "--json")
	var got map[string]any
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || got["dryRun"] != true {
		t.Errorf("got %+v", r)
	}
}

func TestOrderStopsWhenBalanceIsShort(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.balance = 100
	r := h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--yes")
	if r.code != 1 || !strings.Contains(r.err, "Top up") || !strings.Contains(r.err, "Nothing was charged") {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("POST", "/api/v1/orders")); n != 1 {
		t.Errorf("only the dry run may be sent, got %d calls", n)
	}
}

func TestExtendSendsTheQuotedPrice(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "extend", "web-01", "--months", "1", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "paid until 2027-01-01") {
		t.Errorf("got %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/servers/3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13/extend")
	if len(calls) != 2 || calls[1].Body["expectedAmountCents"] != float64(161) || calls[1].Key == "" {
		t.Errorf("calls = %+v", calls)
	}
}

const (
	dbID     = "9a1b2c3d-0000-4000-8000-000000000001"
	taskID   = "0d9c8b7a-6f5e-4d3c-2b1a-0f9e8d7c6b5a"
	taskPath = "/api/v1/servers/" + dbID + "/tasks/" + taskID
)

func TestReinstallFollowsTheTaskThenShowsTheLogin(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "reinstall", "db-01", "--os", "debian-13")
	if r.code != ExitCancelled || len(h.api.calls("POST", "/api/v1/servers/"+dbID+"/reinstall")) != 0 {
		t.Fatalf("must not run without confirmation: %+v", r)
	}

	// 202 { ok, task }, then the task is pending for 7 reads (70 seconds).
	h.api.taskPolls, h.api.credPending = 7, 1
	r = h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes")
	if r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	for _, want := range []string{"Rebuild started (task " + taskID, "still running (1 minute so far)", "Done: db-01 now runs debian-13", "Xq7-example", "ssh root@198.51.100.7"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("output lacks %q:\n%s", want, r.out)
		}
	}
	posts := h.api.calls("POST", "/api/v1/servers/"+dbID+"/reinstall")
	if len(posts) != 1 || posts[0].Body["os"] != "debian-13" || posts[0].Body["wait"] != nil {
		t.Errorf("one POST without wait is sent: %+v", posts)
	}
	if n := len(h.api.calls("GET", taskPath)); n != 8 {
		t.Errorf("task reads = %d, want 8 (7 pending, then ok)", n)
	}
	if n := len(h.api.calls("GET", "/api/v1/servers/"+dbID+"/credentials")); n != 2 {
		t.Errorf("credential reads = %d, want 2 (pending, then set)", n)
	}

	// --json: one object shaped like the waited answer.
	h.api.taskPolls = 1
	r = h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes", "--json")
	var got struct {
		OK          bool
		Status      string
		Task        struct{ Status string }
		Credentials struct{ Password string }
	}
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || !got.OK || got.Status != "active" || got.Task.Status != "ok" || got.Credentials.Password != "Xq7-example" {
		t.Errorf("--json: %+v", r)
	}
}

func TestReinstallWaitsInTheCallWhenTheLoginCannotBeReadAfter(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.scopes = []string{"servers:read", "servers:provision"} // no servers:credentials
	r := h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "Xq7-waited") || !strings.Contains(r.out, "Done: db-01 now runs debian-13") {
		t.Errorf("got %+v", r)
	}
	posts := h.api.calls("POST", "/api/v1/servers/"+dbID+"/reinstall")
	if len(posts) != 1 || posts[0].Body["wait"] != true {
		t.Errorf("the login comes back in the answer only with wait: true: %+v", posts)
	}
	if n := len(h.api.calls("GET", taskPath)) + len(h.api.calls("GET", "/api/v1/servers/"+dbID+"/credentials")); n != 0 {
		t.Errorf("nothing to poll: %d calls", n)
	}
}

func TestReinstallNoWaitAndTasksGet(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes", "--no-wait")
	if r.code != 0 || !strings.Contains(r.out, taskID) || !strings.Contains(r.out, "velordp servers tasks get db-01 "+taskID+" --wait") || !strings.Contains(r.out, "velordp servers credentials db-01") {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("GET", taskPath)); n != 0 {
		t.Errorf("--no-wait must not poll: %d", n)
	}

	h.api.taskPolls = 2
	r = h.run("servers", "tasks", "get", "db-01", taskID)
	if r.code != 0 || !strings.Contains(r.out, "pending (still running)") {
		t.Errorf("get: %+v", r)
	}
	r = h.run("servers", "tasks", "get", "db-01", taskID, "--wait")
	if r.code != 0 || !strings.Contains(r.out, "ok (finished)") || !strings.Contains(r.out, "velordp servers credentials db-01") {
		t.Errorf("get --wait: %+v", r)
	}

	h.api.taskError = "The node refused the rebuild."
	r = h.run("servers", "tasks", "get", "db-01", taskID, "--wait")
	if r.code != ExitFailure || !strings.Contains(r.out, "The node refused the rebuild.") {
		t.Errorf("a failed task exits 1: %+v", r)
	}
}

func TestReinstallTaskFailureSaysWhy(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.taskPolls, h.api.taskError = 1, "The node refused the rebuild."
	r := h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes")
	if r.code != ExitFailure || !strings.Contains(r.err, "the rebuild of db-01 did not finish: The node refused the rebuild") || !strings.Contains(r.err, SupportURL) {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("GET", "/api/v1/servers/"+dbID+"/credentials")); n != 0 {
		t.Errorf("no login to read after a failed rebuild: %d", n)
	}
}

func TestCredentialsAndPasswordReset(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "credentials", "web-01")
	if r.code != 0 || !strings.Contains(r.out, "Xq7-example") || !strings.Contains(r.out, "ssh -p 20022 root@203.0.113.42") {
		t.Errorf("credentials: %+v", r)
	}
	r = h.run("servers", "password-reset", "web-01")
	if r.code != ExitCancelled || len(h.api.calls("POST", "/api/v1/servers/3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13/password-reset")) != 0 {
		t.Errorf("a reset needs confirmation: %+v", r)
	}
	r = h.run("servers", "password-reset", "web-01", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "Np4-example") || !strings.Contains(r.out, "in place now") {
		t.Errorf("reset: %+v", r)
	}
}

func TestDeleteNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.login()
	if r := h.run("servers", "delete", "db-01"); r.code != ExitCancelled {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("DELETE", "/api/v1/servers/9a1b2c3d-0000-4000-8000-000000000001")); n != 0 {
		t.Fatalf("deleted without confirmation")
	}
	if r := h.run("servers", "delete", "db-01", "--yes"); r.code != 0 || !strings.Contains(r.out, "Terminated db-01") {
		t.Errorf("got %+v", r)
	}
}

func TestLabelSetAndClear(t *testing.T) {
	h := newHarness(t)
	h.login()
	if r := h.run("servers", "label", "web-01", "Globex"); r.code != 0 || !strings.Contains(r.out, "Globex") {
		t.Errorf("got %+v", r)
	}
	if r := h.run("servers", "label", "web-01", "--clear"); r.code != 0 || !strings.Contains(r.out, "Removed") {
		t.Errorf("got %+v", r)
	}
	calls := h.api.calls("PATCH", "/api/v1/servers/3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13")
	if len(calls) != 2 || calls[0].Body["clientLabel"] != "Globex" || calls[1].Body["clientLabel"] != nil {
		t.Errorf("calls = %+v", calls)
	}
	if r := h.run("servers", "label", "web-01"); r.code != ExitUsage {
		t.Errorf("missing label must be a usage error: %+v", r)
	}
}

func TestSSHUsesForwardedPortOnSharedIPv4(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("ssh", "--print", "web-01")
	if r.code != 0 || strings.TrimSpace(r.out) != "ssh -p 20022 root@203.0.113.42" {
		t.Errorf("got %q", r.out)
	}
	r = h.run("ssh", "-l", "deploy", "db-01", "uptime")
	if r.code != 0 || len(h.sshRuns) != 1 {
		t.Fatalf("got %+v", r)
	}
	want := []string{"/usr/bin/ssh", "deploy@198.51.100.7", "uptime"}
	if strings.Join(h.sshRuns[0], " ") != strings.Join(want, " ") {
		t.Errorf("ssh args = %v, want %v", h.sshRuns[0], want)
	}
}

func TestSSHRefusesIPForwarding(t *testing.T) {
	ip := "203.0.113.1"
	if _, err := sshArguments(api.Server{ID: "x", Type: "ipfwd", IP: &ip}, "root", nil); err == nil {
		t.Error("ipfwd has nothing to SSH into")
	}
	if _, err := sshArguments(api.Server{ID: "x", Type: "kvm", Status: "provisioning"}, "root", nil); err == nil {
		t.Error("no address yet must be an error")
	}
}

func TestAPIErrorsShowAHint(t *testing.T) {
	h := newHarness(t)
	r := h.run("servers", "list", "--token", "velo_bad")
	if r.code != 1 || !strings.Contains(r.err, "Invalid API token.") || !strings.Contains(r.err, "velordp login") {
		t.Errorf("got %+v", r)
	}
	r = h.run("servers", "list", "--token", "velo_bad", "--json")
	var env struct{ Error struct{ Code string } }
	if json.Unmarshal([]byte(r.err), &env) != nil || env.Error.Code != "invalid_token" {
		t.Errorf("--json errors must be JSON: %q", r.err)
	}
}

func TestBalanceAndCatalog(t *testing.T) {
	h := newHarness(t)
	h.login()
	if r := h.run("balance"); r.code != 0 || !strings.Contains(r.out, "125.50 EUR") {
		t.Errorf("got %+v", r)
	}
	r := h.run("catalog")
	if r.code != 0 || !strings.Contains(r.out, "lxc-micro") || !strings.Contains(r.out, "2 cores") || !strings.Contains(r.out, "2 months free") {
		t.Errorf("got %+v", r)
	}
	r = h.run("catalog", "images", "--category", "lxc", "--json")
	var got struct{ Images []map[string]any }
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || len(got.Images) != 1 || got.Images[0]["id"] != "ubuntu-24.04" {
		t.Errorf("got %+v", r)
	}
	// Reinstall without --os lists the images for the server's line.
	r = h.run("servers", "reinstall", "web-01")
	if r.code != ExitUsage || !strings.Contains(r.err, "ubuntu-24.04") || strings.Contains(r.err, "windows-2025") {
		t.Errorf("got %+v", r)
	}
}

func TestCompletionScripts(t *testing.T) {
	h := newHarness(t)
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		r := h.run("completion", shell)
		if r.code != 0 || len(r.out) < 100 {
			t.Errorf("%s: %+v", shell, r.code)
		}
	}
}

func TestUsageErrorsExit2(t *testing.T) {
	h := newHarness(t)
	if r := h.run("servers", "frobnicate"); r.code != ExitUsage && r.code != 0 {
		t.Errorf("got %+v", r)
	}
	if r := h.run("servers", "get"); r.code != ExitUsage {
		t.Errorf("got %+v", r)
	}
	if r := h.run("version"); r.code != 0 || !strings.Contains(r.out, "1.2.3") {
		t.Errorf("got %+v", r)
	}
}

func TestServersListFollowsEveryPage(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.pageCap = 1 // one server per page: three pages
	r := h.run("servers", "list", "--all")
	if r.code != 0 || !strings.Contains(r.out, "web-01") || !strings.Contains(r.out, "db-01") || !strings.Contains(r.out, "old-01") {
		t.Fatalf("got %+v", r)
	}
	calls := h.api.calls("GET", "/api/v1/servers")
	if len(calls) != 3 {
		t.Fatalf("pages read = %d, want 3", len(calls))
	}
	for i, want := range []string{"", "1", "2"} {
		if calls[i].Query.Get("cursor") != want || calls[i].Query.Get("limit") != "100" {
			t.Errorf("page %d query = %v", i, calls[i].Query)
		}
	}

	// --json is one answer with every server as sent, and no next page.
	r = h.run("servers", "list", "--all", "--json")
	var got struct {
		Servers    []map[string]any
		NextCursor *string
	}
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || len(got.Servers) != 3 || got.NextCursor != nil {
		t.Errorf("--json: %+v", r)
	}
	if got.Servers[0]["portForwards"] == nil {
		t.Errorf("servers must be passed on as sent: %v", got.Servers[0])
	}
}

func TestSharedServersAreListedOnRequestAndFoundByName(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "list")
	if r.code != 0 || strings.Contains(r.out, "partner-01") {
		t.Errorf("shared servers only with --shared: %+v", r)
	}
	if q := h.api.calls("GET", "/api/v1/servers")[0].Query; q.Get("include") != "" {
		t.Errorf("query = %v", q)
	}
	r = h.run("servers", "list", "--shared")
	if r.code != 0 || !strings.Contains(r.out, "partner-01") || !strings.Contains(r.out, "shared with you") {
		t.Errorf("--shared: %+v", r)
	}
	r = h.run("servers", "get", "partner-01")
	if r.code != 0 || !strings.Contains(r.out, "55555555-0000-4000-8000-000000000005") {
		t.Errorf("a shared server is found by name: %+v", r)
	}
}

func TestMatchServerPrefersYourOwnServer(t *testing.T) {
	name := "web"
	mine := api.Server{ID: "1111aaaa-0000", Name: &name, Status: "active", Access: "owner"}
	theirs := api.Server{ID: "2222bbbb-0000", Name: &name, Status: "active", Access: "manager"}
	gone := api.Server{ID: "3333cccc-0000", Name: &name, Status: "deleted", Access: "owner"}
	if s, err := matchServer([]api.Server{theirs, gone, mine}, "web"); err != nil || s.ID != mine.ID {
		t.Errorf("got %v %v", s.ID, err)
	}
	if s, err := matchServer([]api.Server{theirs, gone}, "web"); err != nil || s.ID != theirs.ID {
		t.Errorf("a live shared server wins over a deleted one: %v %v", s.ID, err)
	}
}

func TestServerShowsForwardedPorts(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "get", "web-01")
	if r.code != 0 || !strings.Contains(r.out, "20022 -> 22/tcp  SSH") || !strings.Contains(r.out, "20023 -> 80/tcp") {
		t.Errorf("got %+v", r)
	}
	r = h.run("servers", "get", "db-01")
	if r.code != 0 || strings.Contains(r.out, "Forwarded ports") {
		t.Errorf("a server with its own IPv4 has no forwarded ports: %+v", r)
	}
}

func TestOrdersListPages(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("orders", "list", "--limit", "2")
	if r.code != 0 || !strings.Contains(r.out, "o-3") || !strings.Contains(r.out, "o-2") || strings.Contains(r.out, "o-1 ") || !strings.Contains(r.out, "--cursor 2") {
		t.Errorf("first page: %+v", r)
	}
	r = h.run("orders", "list", "--limit", "2", "--cursor", "2")
	if r.code != 0 || !strings.Contains(r.out, "o-1") || strings.Contains(r.out, "--cursor") {
		t.Errorf("last page: %+v", r)
	}
	before := len(h.api.calls("GET", "/api/v1/orders"))
	r = h.run("orders", "list", "--limit", "2", "--all", "--json")
	var got struct {
		Orders     []map[string]any
		NextCursor *string
	}
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || len(got.Orders) != 3 || got.NextCursor != nil {
		t.Errorf("--all: %+v", r)
	}
	if n := len(h.api.calls("GET", "/api/v1/orders")) - before; n != 2 {
		t.Errorf("--all read %d pages, want 2", n)
	}
}

func TestDeleteConflicts(t *testing.T) {
	h := newHarness(t)
	h.login()
	cases := []struct {
		code string
		exit int
		want string
	}{
		{"task_running", ExitTryLater, "velordp servers get db-01"},
		{"still_provisioning", ExitTryLater, "Refused: still_provisioning."},
		{"subscription_shared", ExitFailure, BillingURL},
	}
	for _, c := range cases {
		h.api.deleteCode = c.code
		r := h.run("servers", "delete", "db-01", "--yes")
		if r.code != c.exit || !strings.Contains(r.err, c.want) {
			t.Errorf("%s: %+v", c.code, r)
		}
	}

	// Deleted in the panel already: nothing more to do, so not an error.
	h.api.deleteCode = "already_deleted"
	r := h.run("servers", "delete", "db-01", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "Refused: already_deleted.") {
		t.Errorf("already_deleted: %+v", r)
	}
	h.api.servers[1]["status"] = "deleted"
	before := len(h.api.calls("DELETE", "/api/v1/servers/"+dbID))
	r = h.run("servers", "delete", "db-01", "--json")
	var got map[string]any
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || got["status"] != "deleted" {
		t.Errorf("deleted server: %+v", r)
	}
	if n := len(h.api.calls("DELETE", "/api/v1/servers/"+dbID)); n != before {
		t.Errorf("a deleted server needs no call and no confirmation")
	}
}

func TestOrderSendsTheConfirmedPriceAndPromoCode(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--promo-code", "WINTER26", "--yes")
	if r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/orders")
	if len(calls) != 2 || calls[0].Body["promoCode"] != "WINTER26" || calls[1].Body["promoCode"] != "WINTER26" {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Body["expectedAmountCents"] != nil || calls[1].Body["expectedAmountCents"] != float64(161) {
		t.Errorf("the real order carries the quoted total: %+v", calls[1].Body)
	}

	// --expected-amount: a different price stops before anything is ordered.
	r = h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--expected-amount", "1.50", "--yes")
	if r.code != ExitFailure || !strings.Contains(r.err, "1.61 EUR, not the 1.50 EUR") || !strings.Contains(r.err, "nothing was ordered") {
		t.Errorf("mismatch: %+v", r)
	}
	if n := len(h.api.calls("POST", "/api/v1/orders")); n != 3 {
		t.Errorf("only the dry run may be sent: %d calls", n)
	}
	r = h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--expected-amount", "1.61", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "Ordered: order o-1") {
		t.Errorf("match: %+v", r)
	}
	if r := h.run("orders", "create", "--plan", "lxc-micro", "--expected-amount", "1.6.1"); r.code != ExitUsage {
		t.Errorf("a bad amount is a usage error: %+v", r)
	}
}

func TestOrderStopsWhenBalanceIsLocked(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.locked = true
	r := h.run("orders", "create", "--plan", "lxc-micro", "--os", "ubuntu-24.04", "--yes")
	if r.code != ExitFailure || !strings.Contains(r.err, "on hold") || !strings.Contains(r.err, "nothing was ordered or charged") {
		t.Errorf("got %+v", r)
	}
	if n := len(h.api.calls("POST", "/api/v1/orders")); n != 1 {
		t.Errorf("only the dry run may be sent, got %d calls", n)
	}
}

func TestSSHKeys(t *testing.T) {
	h := newHarness(t)
	h.login()
	if r := h.run("ssh-keys", "list"); r.code != 0 || !strings.Contains(r.out, "laptop") || !strings.Contains(r.out, "ssh-ed25519 (256)") {
		t.Errorf("list: %+v", r)
	}

	dir := t.TempDir()
	pub := filepath.Join(dir, "id_ed25519.pub")
	if err := os.WriteFile(pub, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIexample you@laptop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := h.run("ssh-keys", "add", pub, "--name", "ci")
	if r.code != 0 || !strings.Contains(r.out, "--ssh-key-id k-2") {
		t.Errorf("add: %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/ssh-keys")
	if len(calls) != 1 || calls[0].Body["publicKey"] != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIexample you@laptop" || calls[0].Body["name"] != "ci" {
		t.Errorf("calls = %+v", calls)
	}

	// A private key never leaves the computer.
	priv := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(priv, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nb3Blbn\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = h.run("ssh-keys", "add", priv)
	if r.code != ExitFailure || !strings.Contains(r.err, "private key") || len(h.api.calls("POST", "/api/v1/ssh-keys")) != 1 {
		t.Errorf("private key: %+v", r)
	}

	// Delete by name sends the id.
	if r := h.run("ssh-keys", "delete", "Laptop"); r.code != 0 || !strings.Contains(r.out, "deleted") {
		t.Errorf("delete: %+v", r)
	}
	if n := len(h.api.calls("DELETE", "/api/v1/ssh-keys/k-1")); n != 1 {
		t.Errorf("DELETE k-1 calls = %d", n)
	}
}

func TestWebhooks(t *testing.T) {
	h := newHarness(t)
	h.login()
	if r := h.run("webhooks", "list"); r.code != 0 || !strings.Contains(r.out, "Billing system") || !strings.Contains(r.out, "server.alert") {
		t.Errorf("list: %+v", r)
	}
	r := h.run("webhooks", "add", "https://hooks.example.com/velordp", "--label", "CRM", "--event", "server.alert", "--event", "server.recovered")
	if r.code != 0 || !strings.Contains(r.out, "whsec_new-example") || !strings.Contains(r.out, "shown only this once") {
		t.Errorf("add: %+v", r)
	}
	calls := h.api.calls("POST", "/api/v1/webhooks")
	if len(calls) != 1 || calls[0].Body["url"] != "https://hooks.example.com/velordp" || calls[0].Body["label"] != "CRM" || len(calls[0].Body["events"].([]any)) != 2 {
		t.Errorf("calls = %+v", calls)
	}

	if r := h.run("webhooks", "test", "Billing system"); r.code != 0 || !strings.Contains(r.out, "Delivered") {
		t.Errorf("test: %+v", r)
	}
	h.api.delivered = false
	if r := h.run("webhooks", "test", "w-1"); r.code != ExitFailure || !strings.Contains(r.out, "Not delivered") {
		t.Errorf("test, not delivered: %+v", r)
	}

	if r := h.run("webhooks", "rotate-secret", "w-1"); r.code != ExitCancelled {
		t.Errorf("rotate needs confirmation: %+v", r)
	}
	if r := h.run("webhooks", "rotate-secret", "w-1", "--yes"); r.code != 0 || !strings.Contains(r.out, "whsec_rotated-example") {
		t.Errorf("rotate: %+v", r)
	}
	if r := h.run("webhooks", "delete", "w-1"); r.code != ExitCancelled || len(h.api.calls("DELETE", "/api/v1/webhooks/w-1")) != 0 {
		t.Errorf("delete needs confirmation: %+v", r)
	}
	if r := h.run("webhooks", "delete", "w-1", "--yes"); r.code != 0 || len(h.api.calls("DELETE", "/api/v1/webhooks/w-1")) != 1 {
		t.Errorf("delete: %+v", r)
	}
}

func TestLongRateLimitIsNotWaitedOut(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"code":"rate_limited","message":"Too many orders: 60 an hour."}}`)
	}))
	t.Cleanup(srv.Close)
	h := newHarness(t)
	h.url = srv.URL
	r := h.run("balance", "--token", "velo_good")
	if r.code != ExitTryLater || !strings.Contains(r.err, "Try again in 2 minutes") {
		t.Errorf("got %+v", r)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("a wait longer than a minute is not sat out: %d calls", n)
	}
}

func TestEURAmounts(t *testing.T) {
	for in, want := range map[string]int64{"1.61": 161, "12": 1200, "1.5": 150, "1,61 EUR": 161, "0.07": 7} {
		if got, err := parseEUR(in); err != nil || got != want {
			t.Errorf("parseEUR(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "1.611", "abc"} {
		if _, err := parseEUR(in); err == nil {
			t.Errorf("parseEUR(%q) must fail", in)
		}
	}
	if eurPlain(161) != "1.61" || durationText(90*time.Second) != "2 minutes" || durationText(3660*time.Second) != "1 hour 1 minute" {
		t.Errorf("eurPlain/durationText")
	}
}
