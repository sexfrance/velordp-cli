package api

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// Meta is embedded in every answer. Raw is the body exactly as the API sent
// it, so --json output never loses a field this client does not know yet.
// Replayed is true when an idempotent call answered from its first run
// (header Idempotent-Replayed: true).
type Meta struct {
	Raw      json.RawMessage `json:"-"`
	Replayed bool            `json:"-"`
}

func (m *Meta) setMeta(raw []byte, h http.Header) {
	m.Raw = append(json.RawMessage(nil), raw...)
	m.Replayed = h.Get("Idempotent-Replayed") == "true"
}

type metaSetter interface {
	setMeta(raw []byte, h http.Header)
}

// Account is GET /account.
type Account struct {
	Meta
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
	Role  *string `json:"role"`
}

// Server matches lib/api-serialize.ts serializeServer. Fields that do not
// apply, or are not known yet, are null (nil here).
type Server struct {
	ID           string      `json:"id"`
	Name         *string     `json:"name"`
	Type         string      `json:"type"`    // lxc | kvm | vds | ipfwd
	Product      string      `json:"product"` // lxc | kvm | vds | openclaw | ipfwd
	Status       string      `json:"status"`  // pending | provisioning | active | suspended | deleted | terminated
	Plan         *ServerPlan `json:"plan"`
	Resources    Resources   `json:"resources"`
	OS           *string     `json:"os"`
	IP           *string     `json:"ip"`
	Port         *int        `json:"port"` // shared-IPv4 containers: the public port that reaches SSH
	Price        *float64    `json:"price"`
	Currency     string      `json:"currency"`
	BillingCycle *string     `json:"billingCycle"`
	CreatedAt    *string     `json:"createdAt"`
	ExpiresAt    *string     `json:"expiresAt"`
	ClientLabel  *string     `json:"clientLabel"`
	Access       string      `json:"access"` // owner | manager
}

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

// ServerList is GET /servers.
type ServerList struct {
	Meta
	Servers []Server `json:"servers"`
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

// Credentials is a login for a server. Shown only once.
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// ReinstallResult is POST /servers/{id}/reinstall.
type ReinstallResult struct {
	Meta
	OK                bool         `json:"ok"`
	Status            string       `json:"status"` // active | pending | suspended
	Credentials       *Credentials `json:"credentials,omitempty"`
	CredentialsHidden bool         `json:"credentialsHidden,omitempty"`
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
	DryRun       bool         `json:"dryRun,omitempty"`
}

// OrderBalance is the balance check of a dry run.
type OrderBalance struct {
	Cents    int64 `json:"cents"`
	CoversIt bool  `json:"coversIt"`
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

// OrderList is GET /orders.
type OrderList struct {
	Meta
	Orders []Order `json:"orders"`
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

// UpgradeOptions is what GET /servers/{id}/upgrade answers in "options".
type UpgradeOptions struct {
	Mode    string          `json:"mode"` // plans | custom
	Current json.RawMessage `json:"current"`
	Plans   []UpgradeOption `json:"plans"`
	Limits  json.RawMessage `json:"limits"`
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
