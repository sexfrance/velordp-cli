package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
)

// writeJSON prints v as indented JSON.
func writeJSON(w io.Writer, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(w, "{\"error\":{\"code\":\"cli_error\",\"message\":%q}}\n", err.Error())
		return
	}
	fmt.Fprintln(w, string(b))
}

// writeRaw prints the API's own JSON, indented, so no field is lost.
func writeRaw(w io.Writer, raw json.RawMessage) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		fmt.Fprintln(w, string(raw))
		return
	}
	fmt.Fprintln(w, buf.String())
}

// human is where text goes: stdout normally, stderr when stdout carries JSON,
// so `velordp ... --json | jq` still sees prompts and progress.
func (a *app) human() io.Writer {
	if a.json {
		return a.env.Err
	}
	return a.env.Out
}

func (a *app) printf(format string, args ...any) { fmt.Fprintf(a.human(), format, args...) }

func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

// eur formats euro cents as "8.10 EUR".
func eur(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d EUR", sign, cents/100, cents%100)
}

// eurAmount formats a euro amount (a float from the API) as "4.29 EUR".
func eurAmount(v float64) string {
	return eur(int64(v*100 + 0.5))
}

// hourly formats a pay-as-you-go rate in units of 0.0001 EUR.
func hourly(e4 int64) string {
	return fmt.Sprintf("%d.%04d EUR an hour", e4/10000, e4%10000)
}

func discountText(d api.Discount) string {
	if d.Kind == "" || d.Kind == "none" || d.Cents <= 0 {
		return ""
	}
	if d.Label != nil && *d.Label != "" {
		return *d.Label
	}
	return fmt.Sprintf("%s discount -%d %%", d.Kind, d.Percent)
}

// priceLine: "8.10 EUR (list 9.00 EUR, Reseller: -10 %)".
func priceLine(total, list int64, d api.Discount) string {
	s := eur(total)
	var extra []string
	if list > total {
		extra = append(extra, "list "+eur(list))
	}
	if t := discountText(d); t != "" {
		extra = append(extra, t)
	}
	if len(extra) > 0 {
		s += " (" + strings.Join(extra, ", ") + ")"
	}
	return s
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// day turns an API timestamp into YYYY-MM-DD.
func day(p *string) string {
	if p == nil || *p == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, *p); err == nil {
		return t.UTC().Format("2006-01-02")
	}
	return *p
}

// when turns an API timestamp into "2026-12-01 12:00 UTC".
func when(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format("2006-01-02 15:04 UTC")
	}
	return s
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func sizeText(vcpu, ram, storage *int) string {
	var parts []string
	if vcpu != nil {
		parts = append(parts, fmt.Sprintf("%d vCPU", *vcpu))
	}
	if ram != nil {
		parts = append(parts, fmt.Sprintf("%d GB RAM", *ram))
	}
	if storage != nil {
		parts = append(parts, fmt.Sprintf("%d GB disk", *storage))
	}
	return strings.Join(parts, ", ")
}

func bytesText(n int64) string {
	const gb = 1 << 30
	const mb = 1 << 20
	if n >= gb {
		return fmt.Sprintf("%.1f GB", float64(n)/gb)
	}
	return fmt.Sprintf("%.0f MB", float64(n)/mb)
}

func uptimeText(sec int64) string {
	d := time.Duration(sec) * time.Second
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// sshCommandText is the ssh command a person would type for s.
func sshCommandText(s api.Server, user string) string {
	if s.IP == nil || *s.IP == "" {
		return ""
	}
	if s.SSHPort() != api.DefaultSSHPort {
		return fmt.Sprintf("ssh -p %d %s@%s", s.SSHPort(), user, *s.IP)
	}
	return fmt.Sprintf("ssh %s@%s", user, *s.IP)
}
