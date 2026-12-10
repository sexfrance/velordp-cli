package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Meta is embedded in every answer. Raw is the body exactly as the API sent
// it, so --json output never loses a field this client does not know yet.
// Replayed is true when an idempotent call answered from its first run
// (header Idempotent-Replayed: true). StatusCode is the HTTP status, such as
// 202 for a reinstall that was started and not waited for. RateLimit is nil
// when the answer carried no RateLimit-* headers.
type Meta struct {
	Raw        json.RawMessage `json:"-"`
	Replayed   bool            `json:"-"`
	StatusCode int             `json:"-"`
	RateLimit  *RateLimit      `json:"-"`
}

func (m *Meta) setMeta(raw []byte, h http.Header, status int) {
	m.Raw = append(json.RawMessage(nil), raw...)
	m.Replayed = h.Get("Idempotent-Replayed") == "true"
	m.StatusCode = status
	m.RateLimit = parseRateLimit(h)
}

type metaSetter interface {
	setMeta(raw []byte, h http.Header, status int)
}

// RateLimit is what the RateLimit-Limit, RateLimit-Remaining and
// RateLimit-Reset headers say about the token's per-minute budget.
type RateLimit struct {
	Limit     int
	Remaining int
	Reset     time.Duration // until the budget is full again
}

func parseRateLimit(h http.Header) *RateLimit {
	limit, okL := headerInt(h, "RateLimit-Limit")
	remaining, okR := headerInt(h, "RateLimit-Remaining")
	reset, okS := headerInt(h, "RateLimit-Reset")
	if !okL && !okR && !okS {
		return nil
	}
	return &RateLimit{Limit: limit, Remaining: remaining, Reset: time.Duration(reset) * time.Second}
}

func headerInt(h http.Header, name string) (int, bool) {
	s := strings.TrimSpace(h.Get(name))
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// Account is GET /account.
type Account struct {
	Meta
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
	Role  *string `json:"role"`
}

// Server matches lib/api-serialize.ts serializeServer. Every field is always
// sent; fields that do not apply, or are not known yet, are null (nil here).
type Server struct {
	ID           string        `json:"id"`
	Name         *string       `json:"name"`
	Type         string        `json:"type"`    // lxc | kvm | vds | ipfwd
	Product      string        `json:"product"` // lxc | kvm | vds | openclaw | windows-rdp | ipfwd
	Status       string        `json:"status"`  // pending | provisioning | active | suspended | deleted | terminated
	Plan         *ServerPlan   `json:"plan"`
	Resources    Resources     `json:"resources"`
	OS           *string       `json:"os"`
	IP           *string       `json:"ip"`
	Port         *int          `json:"port"`         // shared-IPv4 containers: the public port that reaches SSH
	PortForwards []PortForward `json:"portForwards"` // shared-IPv4 containers: every forwarded port; nil otherwise
	Price        *float64      `json:"price"`
	Currency     string        `json:"currency"`
	BillingCycle *string       `json:"billingCycle"`
	CreatedAt    *string       `json:"createdAt"`
	ExpiresAt    *string       `json:"expiresAt"`
	ClientLabel  *string       `json:"clientLabel"`
	Access       string        `json:"access"` // owner | manager
}

// PortForward is one public port of a shared-IPv4 container and the port
// inside the container it reaches.
type PortForward struct {
	PublicPort    int     `json:"publicPort"`
	ContainerPort int     `json:"containerPort"`
	Protocol      string  `json:"protocol"` // tcp | udp
	Label         *string `json:"label"`
}

// Server statuses that mean the server is gone or going: terminated for
// good, or deleted in the control panel (restorable there for a while).
const (
	StatusDeleted    = "deleted"
	StatusTerminated = "terminated"
)

// Gone reports whether the server is terminated or deleted.
func (s Server) Gone() bool { return s.Status == StatusTerminated || s.Status == StatusDeleted }

// Shared reports whether someone else owns the server and shared it with you.
func (s Server) Shared() bool { return s.Access == "manager" }

// WindowsRDP reports whether the server runs Windows and is reached with
// Remote Desktop as Administrator.
func (s Server) WindowsRDP() bool { return s.Product == "windows-rdp" }

// ServerPlan is the catalogue plan of a server.
type ServerPlan struct {
	ID    string         `json:"id"`
	Name  *string        `json:"name"`
	Specs map[string]any `json:"specs"`
}

// Resources is what the server actually has, after custom builds and resizes.
type Resources struct {
	VCPU      *int `json:"vcpu"`
	RAMGB     *int `json:"ramGb"`
	StorageGB *int `json:"storageGb"`
}

// DefaultSSHPort is used for servers with their own IPv4 (port is null).
const DefaultSSHPort = 22

// GuestUsername is the login user of every image today.
const GuestUsername = "root"

// SSHPort is the port that reaches SSH: the forwarded port of a shared-IPv4
// container, or 22.
func (s Server) SSHPort() int {
	if s.Port != nil && *s.Port > 0 {
		return *s.Port
	}
	return DefaultSSHPort
}

// SharedIPv4 reports whether the server reaches SSH through a forwarded port
// on a shared address.
func (s Server) SharedIPv4() bool { return s.Port != nil && *s.Port > 0 }

// SSHAddress is "ip:port", or "" while the server has no address.
func (s Server) SSHAddress() string {
	if s.IP == nil || *s.IP == "" {
		return ""
	}
	return *s.IP + ":" + strconv.Itoa(s.SSHPort())
}

// DisplayName is the name, or the id when the server has none.
func (s Server) DisplayName() string {
	if s.Name != nil && *s.Name != "" {
		return *s.Name
	}
	return s.ID
}

// PlanID is the plan id, or "".
func (s Server) PlanID() string {
	if s.Plan == nil {
		return ""
	}
	return s.Plan.ID
}

// LiveStatus is the server's state as its host reports it right now.
type LiveStatus struct {
	State          string   `json:"state"` // running | stopped | pending | unknown
	UptimeSeconds  *int64   `json:"uptimeSeconds,omitempty"`
	CPUPercent     *float64 `json:"cpuPercent,omitempty"`
	MemUsedBytes   *int64   `json:"memUsedBytes,omitempty"`
	MemTotalBytes  *int64   `json:"memTotalBytes,omitempty"`
	DiskUsedBytes  *int64   `json:"diskUsedBytes,omitempty"`
	DiskTotalBytes *int64   `json:"diskTotalBytes,omitempty"`
	NetInBytes     *int64   `json:"netInBytes,omitempty"`
	NetOutBytes    *int64   `json:"netOutBytes,omitempty"`
}

// ServerList is GET /servers. NextCursor is the cursor of the next page, or
// nil on the last one (always nil without a limit).
type ServerList struct {
	Meta
	Servers    []Server `json:"servers"`
	NextCursor *string  `json:"nextCursor"`
}

// ServerDetail is GET /servers/{id}. Status is nil when the host cannot be
// asked, for IP Forwarding and for terminated servers.
type ServerDetail struct {
	Meta
	Server Server      `json:"server"`
	Status *LiveStatus `json:"status"`
}

// ServerEnvelope is PATCH /servers/{id}.
type ServerEnvelope struct {
	Meta
	Server Server `json:"server"`
}

// PowerResult is POST /servers/{id}/power.
type PowerResult struct {
	Meta
	OK     bool   `json:"ok"`
	Action string `json:"action"`
}

// Credentials is a login for a server: root on Linux, Administrator on
// Windows RDP.
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Task is something done to a server, as its Activity in the control panel
// shows it: a reinstall, a power action, a backup.
type Task struct {
	ID         string  `json:"id"`
	ServerID   string  `json:"serverId"`
	Kind       string  `json:"kind"`   // reinstall, start, stop, reboot, backup, restore, password_reset, ...
	Status     string  `json:"status"` // pending | ok | failed
	Error      *string `json:"error"`  // why it failed; nil unless failed
	CreatedAt  *string `json:"createdAt"`
	FinishedAt *string `json:"finishedAt"`
}

// Task statuses.
const (
	TaskPending = "pending"
	TaskOK      = "ok"
	TaskFailed  = "failed"
)

// Done reports whether the task has finished, well or not.
func (t Task) Done() bool { return t.Status == TaskOK || t.Status == TaskFailed }

// TaskEnvelope is GET /servers/{id}/tasks/{taskId}.
type TaskEnvelope struct {
	Meta
	Task Task `json:"task"`
}

// ReinstallRequest is the body of POST /servers/{id}/reinstall. Without
// Wait the API answers 202 at once with the task; with it, the call lasts
// the whole rebuild and answers 200 with the new login.
type ReinstallRequest struct {
	OS   string `json:"os"`
	Wait bool   `json:"wait,omitempty"`
}

// ReinstallResult is POST /servers/{id}/reinstall: 202 { ok, task } when
// the rebuild was started (Status is ""), or with Wait 200 { ok, status,
// task, credentials? | credentialsHidden? } once it is done.
type ReinstallResult struct {
	Meta
	OK                bool         `json:"ok"`
	Status            string       `json:"status,omitempty"` // active | pending | suspended; "" when not waited for
	Task              *Task        `json:"task,omitempty"`
	Credentials       *Credentials `json:"credentials,omitempty"`
	CredentialsHidden bool         `json:"credentialsHidden,omitempty"`
}

// Finished reports whether the rebuild is over (the call waited for it).
func (r ReinstallResult) Finished() bool { return r.Status != "" }

// CredentialsResult is GET /servers/{id}/credentials. Pending is true while
// a container's password is still on its way to it; it is set within
// seconds.
type CredentialsResult struct {
	Meta
	Credentials Credentials `json:"credentials"`
	Pending     bool        `json:"pending"`
}

// PasswordReset is POST /servers/{id}/password-reset. Password is empty and
// PasswordHidden true for someone who may not log in to the server. Pending
// is true when a container's host has the password queued and sets it
// within a minute or so.
type PasswordReset struct {
	Meta
	Username       string `json:"username"`
	Password       string `json:"password,omitempty"`
	PasswordHidden bool   `json:"passwordHidden,omitempty"`
	Pending        bool   `json:"pending"`
}

// TokenInfo is GET /token: the token making the request and its account
// (the e-mail address is masked).
type TokenInfo struct {
	Meta
	Token struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Prefix     string   `json:"prefix"`
		Scopes     []string `json:"scopes"`
		CreatedAt  *string  `json:"createdAt"`
		ExpiresAt  *string  `json:"expiresAt"`
		LastUsedAt *string  `json:"lastUsedAt"`
	} `json:"token"`
	Account struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"account"`
}

// HasScope reports whether the token was created with scope.
func (t TokenInfo) HasScope(scope string) bool {
	for _, s := range t.Token.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// MessageResult is the answer of calls that only confirm: { ok, message }.
type MessageResult struct {
	Meta
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// DeleteResult is DELETE /servers/{id}. Billing is none, cancelled or
// support, and empty when the server was already terminated.
type DeleteResult struct {
	Meta
	OK      bool   `json:"ok"`
	Status  string `json:"status"`
	Billing string `json:"billing,omitempty"`
}

// Plan is an orderable plan in GET /catalog.
type Plan struct {
	ID                  string         `json:"id"`
	Category            string         `json:"category"`
	Name                string         `json:"name"`
	Price               float64        `json:"price"` // EUR per month
	Specs               map[string]any `json:"specs"`
	BackupSlotsIncluded int            `json:"backupSlotsIncluded"`
	HourlyRateE4        *int64         `json:"hourlyRateE4"` // pay as you go, in units of 0.0001 EUR; nil when not offered
}

// SpecInt reads a whole-number spec such as vcpu, cores, ramGb or storageGb.
func (p Plan) SpecInt(keys ...string) (int, bool) {
	for _, k := range keys {
		if v, ok := p.Specs[k].(float64); ok {
			return int(v), true
		}
	}
	return 0, false
}

// SpecString reads a text spec such as ipv4 or traffic.
func (p Plan) SpecString(key string) string {
	if v, ok := p.Specs[key].(string); ok {
		return v
	}
	return ""
}

// Image is an OS image in GET /catalog. Kinds lists the product lines it can
// be installed on right now.
type Image struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Family  string   `json:"family"`
	Version string   `json:"version"`
	LTS     bool     `json:"lts"`
	Kinds   []string `json:"kinds"`
}

// AvailableFor reports whether the image can be installed on a product line.
func (i Image) AvailableFor(product string) bool {
	for _, k := range i.Kinds {
		if k == product {
			return true
		}
	}
	return false
}

// BillingCycle is a preset term from GET /catalog. Orders also accept
// custom-N (1 to 12 months) and hourly.
type BillingCycle struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	Months          int     `json:"months"`
	DiscountPercent float64 `json:"discountPercent"`
	Badge           string  `json:"badge,omitempty"`
}

// Catalog is GET /catalog.
type Catalog struct {
	Meta
	Plans         []Plan          `json:"plans"`
	Images        []Image         `json:"images"`
	Addons        json.RawMessage `json:"addons"`
	BillingCycles []BillingCycle  `json:"billingCycles"`
}

// Balance is the account balance.
type Balance struct {
	Cents    int64   `json:"cents"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Locked   bool    `json:"locked"`
}

// BalanceResult is GET /balance.
type BalanceResult struct {
	Meta
	Balance Balance `json:"balance"`
}

// Discount is the one discount applied to a price.
type Discount struct {
	Kind    string  `json:"kind"` // none | coupon | loyalty | reseller
	Percent int     `json:"percent"`
	Cents   int64   `json:"cents"`
	Label   *string `json:"label,omitempty"`
}

// OrderPricing is what an order costs. Amounts are euro cents.
type OrderPricing struct {
	PlanID        string   `json:"planId"`
	Quantity      int      `json:"quantity"`
	BillingCycle  string   `json:"billingCycle"`
	TermMonths    *int     `json:"termMonths"`
	PerMonthCents int64    `json:"perMonthCents"`
	ListCents     int64    `json:"listCents"`
	TotalCents    int64    `json:"totalCents"`
	Discount      Discount `json:"discount"`
	HourlyRateE4  *int64   `json:"hourlyRateE4"` // pay as you go: one hour of one server, in units of 0.0001 EUR
}

// Order is an order and the servers it created.
type Order struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	PlanID        string    `json:"planId"`
	Quantity      int       `json:"quantity"`
	BillingCycle  *string   `json:"billingCycle"`
	TermMonths    *int      `json:"termMonths"`
	Amount        float64   `json:"amount"`
	Currency      string    `json:"currency"`
	PaymentMethod string    `json:"paymentMethod"`
	Discount      *Discount `json:"discount"`
	ClientLabel   *string   `json:"clientLabel"`
	Ready         bool      `json:"ready"`
	CreatedAt     *string   `json:"createdAt"`
	Servers       []Server  `json:"servers"`
}

// Size is a custom build's size.
type Size struct {
	VCPU      int `json:"vcpu"`
	RAMGB     int `json:"ramGb"`
	StorageGB int `json:"storageGb"`
}

// OrderAddons are add-ons per server, as in GET /catalog.
type OrderAddons struct {
	DedicatedIPv4    *int  `json:"dedicatedIpv4,omitempty"`
	ExtraNvmeGB      *int  `json:"extraNvmeGb,omitempty"`
	ExtraTrafficTB   *int  `json:"extraTrafficTb,omitempty"`
	BackupSlots      *int  `json:"backupSlots,omitempty"`
	ManagedSupport   *bool `json:"managedSupport,omitempty"`
	UnmeteredTraffic *bool `json:"unmeteredTraffic,omitempty"`
	ExtraPortBlocks  *int  `json:"extraPortBlocks,omitempty"`
}

// OrderIPv6 are the IPv6 options of an order.
type OrderIPv6 struct {
	IPv6Only *bool `json:"ipv6Only,omitempty"`
	Extra64  *int  `json:"extra64,omitempty"`
	Routed56 *int  `json:"routed56,omitempty"`
}

// OrderRequest is the body of POST /orders. Only PlanID is required.
type OrderRequest struct {
	PlanID       string       `json:"planId"`
	BillingCycle string       `json:"billingCycle,omitempty"`
	OS           string       `json:"os,omitempty"`
	Hostname     string       `json:"hostname,omitempty"`
	Quantity     int          `json:"quantity,omitempty"`
	Custom       *Size        `json:"custom,omitempty"`
	Addons       *OrderAddons `json:"addons,omitempty"`
	IPv6         *OrderIPv6   `json:"ipv6,omitempty"`
	SSHKeyIDs    []string     `json:"sshKeyIds,omitempty"`
	SSHKeyOnly   bool         `json:"sshKeyOnly,omitempty"`
	Apps         []string     `json:"apps,omitempty"`
	ClientLabel  string       `json:"clientLabel,omitempty"`
	PromoCode    string       `json:"promoCode,omitempty"`
	// ExpectedAmountCents is the total you agreed to pay (pricing.totalCents
	// of a dry run). Any other total is refused with 409 price_changed and
	// nothing is charged.
	ExpectedAmountCents *int64 `json:"expectedAmountCents,omitempty"`
	DryRun              bool   `json:"dryRun,omitempty"`
}

// OrderBalance is the balance check of a dry run. RequiredCents is what the
// balance must hold to place the order: the total, or for pay as you go the
// first hour of every server. Locked is true while the balance is on hold
// for a payment check; orders are refused until it is lifted.
type OrderBalance struct {
	Cents         int64 `json:"cents"`
	RequiredCents int64 `json:"requiredCents"`
	CoversIt      bool  `json:"coversIt"`
	Locked        bool  `json:"locked"`
}

// OrderResult is POST /orders: 201 { order, pricing }, or for a dry run
// 200 { dryRun: true, pricing, balance }.
type OrderResult struct {
	Meta
	DryRun  bool          `json:"dryRun,omitempty"`
	Order   *Order        `json:"order,omitempty"`
	Pricing *OrderPricing `json:"pricing"`
	Balance *OrderBalance `json:"balance,omitempty"`
}

// OrderList is GET /orders, newest first. NextCursor is the cursor of the
// next page, or nil on the last one.
type OrderList struct {
	Meta
	Orders     []Order `json:"orders"`
	NextCursor *string `json:"nextCursor"`
}

// OrderEnvelope is GET /orders/{id}.
type OrderEnvelope struct {
	Meta
	Order Order `json:"order"`
}

// ExtendRequest is the body of POST /servers/{id}/extend.
type ExtendRequest struct {
	Months              int    `json:"months"`
	ExpectedAmountCents *int64 `json:"expectedAmountCents,omitempty"`
	DryRun              bool   `json:"dryRun,omitempty"`
}

// Extension is the price of an extension and, once paid, its result.
type Extension struct {
	Months     int      `json:"months"`
	ListCents  int64    `json:"listCents"`
	TotalCents int64    `json:"totalCents"`
	Discount   Discount `json:"discount"`
	PaidUntil  string   `json:"paidUntil"`
	PaymentID  *string  `json:"paymentId,omitempty"`
	ExpiresAt  *string  `json:"expiresAt,omitempty"`
	Status     *string  `json:"status,omitempty"`
}

// ExtendResult is POST /servers/{id}/extend.
type ExtendResult struct {
	Meta
	DryRun    bool      `json:"dryRun,omitempty"`
	Extension Extension `json:"extension"`
}

// UpgradeOption is a size a server can be upgraded to, priced now.
type UpgradeOption struct {
	PlanID          string    `json:"planId"`
	Name            string    `json:"name"`
	Size            Size      `json:"size"`
	Traffic         *string   `json:"traffic"`
	NewMonthlyCents int64     `json:"newMonthlyCents"`
	ListCents       int64     `json:"listCents"`
	DueNowCents     int64     `json:"dueNowCents"`
	Discount        *Discount `json:"discount"`
}

// SizeRange is the range of one size slider: min, max and the step between.
type SizeRange struct {
	Min  int `json:"min"`
	Max  int `json:"max"`
	Step int `json:"step"`
}

// UpgradeCurrent is the server's size now, and its plan id.
type UpgradeCurrent struct {
	VCPU      int     `json:"vcpu"`
	RAMGB     int     `json:"ramGb"`
	StorageGB int     `json:"storageGb"`
	PlanID    *string `json:"planId"`
}

// UpgradeLimits are the sizes a custom build can grow to.
type UpgradeLimits struct {
	VCPU      SizeRange `json:"vcpu"`
	RAMGB     SizeRange `json:"ramGb"`
	StorageGB SizeRange `json:"storageGb"`
}

// UpgradeOptions is what GET /servers/{id}/upgrade answers in "options".
// Limits is nil for a fixed plan, or when the limits cannot be read.
type UpgradeOptions struct {
	Mode    string          `json:"mode"` // plans | custom
	Current *UpgradeCurrent `json:"current"`
	Plans   []UpgradeOption `json:"plans"`
	Limits  *UpgradeLimits  `json:"limits"`
}

// UpgradeOptionsResult is GET /servers/{id}/upgrade.
type UpgradeOptionsResult struct {
	Meta
	Options UpgradeOptions `json:"options"`
}

// UpgradeRequest is the body of POST /servers/{id}/upgrade: PlanID for a
// fixed plan, or Size for a custom build.
type UpgradeRequest struct {
	PlanID              string `json:"planId,omitempty"`
	Size                *Size  `json:"size,omitempty"`
	ExpectedAmountCents *int64 `json:"expectedAmountCents,omitempty"`
	DryRun              bool   `json:"dryRun,omitempty"`
}

// UpgradeOutcome says whether the upgrade is live.
type UpgradeOutcome struct {
	State       string  `json:"state"` // applied | pending | failed
	NeedsReboot bool    `json:"needsReboot"`
	Message     *string `json:"message"`
}

// Upgrade is the priced (or applied) upgrade.
type Upgrade struct {
	UpgradeOption
	PaymentID *string         `json:"paymentId,omitempty"`
	Result    *UpgradeOutcome `json:"result,omitempty"`
}

// UpgradeResult is POST /servers/{id}/upgrade.
type UpgradeResult struct {
	Meta
	DryRun  bool    `json:"dryRun,omitempty"`
	Upgrade Upgrade `json:"upgrade"`
}

// SSHKey is an SSH public key saved on the account. The key itself is not
// sent back, only its fingerprint.
type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"` // ssh-ed25519, ssh-rsa, ecdsa-sha2-nistp256, sk-...@openssh.com
	Bits        *int   `json:"bits"`
	Fingerprint string `json:"fingerprint"` // SHA256:..., as ssh-keygen -l prints it
	IsDefault   bool   `json:"isDefault"`
	CreatedAt   string `json:"createdAt"`
}

// SSHKeyList is GET /ssh-keys, oldest first.
type SSHKeyList struct {
	Meta
	Keys []SSHKey `json:"keys"`
}

// SSHKeyRequest is the body of POST /ssh-keys. A nil Name uses the key's
// comment (such as you@laptop).
type SSHKeyRequest struct {
	PublicKey string  `json:"publicKey"`
	Name      *string `json:"name,omitempty"`
}

// SSHKeyEnvelope is POST /ssh-keys.
type SSHKeyEnvelope struct {
	Meta
	Key SSHKey `json:"key"`
}

// WebhookEvents are the event types a webhook can pick.
var WebhookEvents = []string{
	"server.alert", "server.recovered", "server.created", "server.deleted",
	"backup.finished", "backup.failed", "invoice.paid", "balance.low",
	"server.suspended", "server.unsuspended", "server.renewed", "server.upgraded",
}

// Webhook is an https address that gets a signed POST for each event it
// picked. Its full address and its signing secret are never sent back.
type Webhook struct {
	ID             string   `json:"id"`
	Label          *string  `json:"label"`
	Address        string   `json:"address"` // masked: the host, and "/…" when there is a path
	Events         []string `json:"events"`  // empty: it gets only tests
	Enabled        bool     `json:"enabled"`
	CreatedAt      string   `json:"createdAt"`
	LastDeliveryAt *string  `json:"lastDeliveryAt"`
	LastStatus     *string  `json:"lastStatus"` // ok | failed; nil before the first delivery
}

// WebhookList is GET /webhooks.
type WebhookList struct {
	Meta
	Webhooks []Webhook `json:"webhooks"`
}

// WebhookRequest is the body of POST /webhooks. Without Events it gets
// every event type.
type WebhookRequest struct {
	URL    string   `json:"url"`
	Label  *string  `json:"label,omitempty"`
	Events []string `json:"events,omitempty"`
}

// WebhookSecret is POST /webhooks and POST /webhooks/{id}/rotate-secret.
// Secret (whsec_...) is shown only in this answer.
type WebhookSecret struct {
	Meta
	Webhook Webhook `json:"webhook"`
	Secret  string  `json:"secret"`
}

// WebhookTest is POST /webhooks/{id}/test. HTTPStatus is nil when no answer
// came (timeout, refused connection, bad certificate).
type WebhookTest struct {
	Meta
	Delivered  bool   `json:"delivered"`
	HTTPStatus *int   `json:"httpStatus"`
	Message    string `json:"message"`
}
