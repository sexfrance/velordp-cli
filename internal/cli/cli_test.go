package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
)

// fakeAPI is a small in-memory VeloRDP API.
type fakeAPI struct {
	mu       sync.Mutex
	requests []recorded
	balance  int64
	servers  []map[string]any
	// tokenScopeless: /account answers insufficient_scope.
	tokenScopeless bool
}

type recorded struct {
	Method, Path, Key string
	Body              map[string]any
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
	return map[string]any{
		"id": id, "name": name, "type": "lxc", "product": "lxc", "status": status,
		"plan":      map[string]any{"id": "lxc-micro", "name": "Micro", "specs": map[string]any{"vcpu": 1}},
		"resources": map[string]any{"vcpu": 1, "ramGb": 2, "storageGb": 25},
		"os":        "ubuntu-24.04", "ip": ip, "port": port, "price": 1.79, "currency": "EUR",
		"billingCycle": "monthly", "createdAt": "2026-11-01T12:00:00.000Z", "expiresAt": "2026-12-01T12:00:00.000Z",
		"clientLabel": label, "access": "owner",
	}
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		balance: 12550,
		servers: []map[string]any{
			server("3f6c2a1e-8b4d-4c7a-9e21-5d0f7b9a6c13", "web-01", "active", "203.0.113.42", 20022, "ACME Ltd"),
			server("9a1b2c3d-0000-4000-8000-000000000001", "db-01", "active", "198.51.100.7", nil, nil),
			server("77777777-0000-4000-8000-000000000002", "old-01", "terminated", "198.51.100.8", nil, nil),
		},
	}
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
		f.requests = append(f.requests, recorded{r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"), body})
		f.mu.Unlock()

		send := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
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
		switch {
		case r.Method == "GET" && path == "/account":
			if f.tokenScopeless {
				fail(403, "insufficient_scope", "This token is missing the required 'account:read' scope.")
				return
			}
			send(200, map[string]any{"id": "u1", "email": "ops@example.com", "name": "Ops", "role": "user"})
		case r.Method == "GET" && path == "/balance":
			send(200, map[string]any{"balance": map[string]any{"cents": f.balance, "amount": float64(f.balance) / 100, "currency": "EUR", "locked": false}})
		case r.Method == "GET" && path == "/catalog":
			send(200, map[string]any{
				"plans": []any{
					map[string]any{"id": "lxc-micro", "category": "lxc", "name": "Micro", "price": 1.79, "specs": map[string]any{"vcpu": 1, "ramGb": 2, "storageGb": 25, "ipv4": "shared", "traffic": "1 TB"}, "backupSlotsIncluded": 1},
					map[string]any{"id": "vds-core-2", "category": "vds", "name": "Core-2", "price": 7.99, "specs": map[string]any{"cores": 2, "ramGb": 4, "storageGb": 60, "ipv4": "dedicated", "traffic": "Unmetered"}, "backupSlotsIncluded": 1},
				},
				"images": []any{
					map[string]any{"id": "ubuntu-24.04", "label": "Ubuntu 24.04 LTS", "family": "ubuntu", "version": "24.04", "lts": true, "kinds": []string{"lxc", "kvm", "vds"}},
					map[string]any{"id": "windows-2025", "label": "Windows Server 2025 (Evaluation)", "family": "windows", "version": "2025", "lts": false, "kinds": []string{"kvm"}},
				},
				"addons":        map[string]any{"dedicated_ipv4": map[string]any{"price": 1.4}},
				"billingCycles": []any{map[string]any{"id": "monthly", "label": "Monthly", "months": 1, "discountPercent": 0}, map[string]any{"id": "annually", "label": "Annually", "months": 12, "discountPercent": 16.67, "badge": "2 months free"}},
			})
		case r.Method == "GET" && path == "/servers":
			send(200, map[string]any{"servers": f.servers})
		case r.Method == "GET" && strings.HasPrefix(path, "/servers/") && strings.Count(path, "/") == 2:
			id := strings.TrimPrefix(path, "/servers/")
			for _, s := range f.servers {
				if s["id"] == id {
					send(200, map[string]any{"server": s, "status": map[string]any{"state": "running", "uptimeSeconds": 90000}})
					return
				}
			}
			fail(404, "not_found", "Server not found.")
		case r.Method == "POST" && strings.HasSuffix(path, "/power"):
			send(200, map[string]any{"ok": true, "action": body["action"]})
		case r.Method == "POST" && strings.HasSuffix(path, "/reinstall"):
			send(200, map[string]any{"ok": true, "status": "active", "credentials": map[string]any{"username": "root", "password": "Xq7-example"}})
		case r.Method == "DELETE" && strings.HasPrefix(path, "/servers/"):
			send(200, map[string]any{"ok": true, "status": "terminated", "billing": "none"})
		case r.Method == "PATCH" && strings.HasPrefix(path, "/servers/"):
			s := server(strings.TrimPrefix(path, "/servers/"), "web-01", "active", "203.0.113.42", 20022, body["clientLabel"])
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
			pricing := map[string]any{"planId": body["planId"], "quantity": 1, "billingCycle": "monthly", "termMonths": 1, "perMonthCents": 179, "listCents": 179, "totalCents": 161, "discount": map[string]any{"kind": "reseller", "percent": 10, "cents": 18}, "hourlyRateE4": nil}
			if body["dryRun"] == true {
				send(200, map[string]any{"dryRun": true, "pricing": pricing, "balance": map[string]any{"cents": f.balance, "coversIt": f.balance >= 161}})
				return
			}
			if r.Header.Get("Idempotency-Key") == "" {
				fail(400, "idempotency_key_required", "Send an Idempotency-Key header.")
				return
			}
			send(201, map[string]any{"order": map[string]any{"id": "o-1", "status": "paid", "planId": body["planId"], "quantity": 1, "billingCycle": "monthly", "amount": 1.61, "currency": "EUR", "paymentMethod": "balance", "ready": false, "servers": []any{}}, "pricing": pricing})
		case r.Method == "GET" && path == "/orders/o-1":
			s := server("aaaaaaaa-0000-4000-8000-000000000009", "new-01", "active", "203.0.113.50", 20122, nil)
			send(200, map[string]any{"order": map[string]any{"id": "o-1", "status": "paid", "planId": "lxc-micro", "quantity": 1, "amount": 1.61, "currency": "EUR", "paymentMethod": "balance", "ready": true, "servers": []any{s}}})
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
	if r.code != 0 || !strings.Contains(r.out, "ops@example.com") {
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

func TestLoginAcceptsATokenWithoutAccountScope(t *testing.T) {
	h := newHarness(t)
	h.api.tokenScopeless = true
	r := h.run("login", "--token", "velo_good")
	if r.code != 0 || !strings.Contains(r.out, "account:read") {
		t.Errorf("got %+v", r)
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

func TestReinstallConfirmsAndShowsPasswordOnce(t *testing.T) {
	h := newHarness(t)
	h.login()
	r := h.run("servers", "reinstall", "db-01", "--os", "debian-13")
	if r.code != ExitCancelled {
		t.Errorf("must not run without confirmation: %+v", r)
	}
	r = h.run("servers", "reinstall", "db-01", "--os", "debian-13", "--yes")
	if r.code != 0 || !strings.Contains(r.out, "Xq7-example") || !strings.Contains(r.out, "ssh root@198.51.100.7") {
		t.Errorf("got %+v", r)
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
