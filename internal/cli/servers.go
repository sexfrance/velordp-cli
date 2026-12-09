package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

var serverStatuses = []string{"pending", "provisioning", "active", "suspended", "terminated"}

func (a *app) serversCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "servers",
		Aliases: []string{"server", "s"},
		Short:   "List and manage your servers",
		Long: `List and manage your servers. Wherever a command takes <server>, you can give
its name, its IPv4, its client label, its full id or the first characters of
its id (4 or more). A server shared with you needs its full id.`,
	}
	cmd.AddCommand(
		a.serversListCmd(),
		a.serversGetCmd(),
		a.powerCmd("start", "Start a stopped server", "Starting"),
		a.powerCmd("stop", "Stop a server (clean shutdown first, power off after a minute)", "Stopping"),
		a.powerCmd("reboot", "Reboot a server", "Rebooting"),
		a.reinstallCmd(),
		a.deleteCmd(),
		a.extendCmd(),
		a.upgradeCmd(),
		a.labelCmd(),
	)
	return cmd
}

func (a *app) serversListCmd() *cobra.Command {
	var status, label, query string
	var all, noLabel bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your servers (scope servers:read)",
		Long: `List the servers on your account, oldest first. Terminated servers are
hidden unless you add --all or --status terminated. Servers shared with you
by someone else are not listed; open them with 'velordp servers get <id>'.`,
		Example: `  velordp servers list
  velordp servers list --status active --label "ACME Ltd"
  velordp servers list --search 203.0.113 --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if status != "" && !contains(serverStatuses, status) {
				return usagef("--status must be one of %s", strings.Join(serverStatuses, ", "))
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			opts := api.ListServersOptions{Status: status, Query: query}
			if cmd.Flags().Changed("label") {
				opts.ClientLabel = &label
			} else if noLabel {
				empty := ""
				opts.ClientLabel = &empty
			}
			list, err := c.ListServers(cmd.Context(), opts)
			if err != nil {
				return err
			}
			hideTerminated := !all && status == ""

			if a.json {
				if !hideTerminated {
					writeRaw(a.env.Out, list.Raw)
					return nil
				}
				// Keep each server exactly as the API sent it.
				var env struct {
					Servers []json.RawMessage `json:"servers"`
				}
				if err := json.Unmarshal(list.Raw, &env); err != nil {
					return err
				}
				kept := []json.RawMessage{}
				for i, s := range list.Servers {
					if s.Status != "terminated" && i < len(env.Servers) {
						kept = append(kept, env.Servers[i])
					}
				}
				writeJSON(a.env.Out, map[string]any{"servers": kept})
				return nil
			}

			t := newTable(a.env.Out)
			fmt.Fprintln(t, "NAME\tID\tPLAN\tSTATUS\tIPV4\tSSH PORT\tOS\tPAID UNTIL\tLABEL")
			shown, hidden := 0, 0
			for _, s := range list.Servers {
				if hideTerminated && s.Status == "terminated" {
					hidden++
					continue
				}
				shown++
				fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
					s.DisplayName(), shortID(s.ID), orDash(s.PlanID()), s.Status, orDash(str(s.IP)),
					s.SSHPort(), orDash(str(s.OS)), orDash(day(s.ExpiresAt)), orDash(str(s.ClientLabel)))
			}
			if shown == 0 {
				if hidden > 0 {
					a.printf("No live servers (%d terminated; add --all to see them).\n", hidden)
				} else {
					a.printf("No servers yet. See what you can order with: velordp catalog\n")
				}
				return nil
			}
			if err := t.Flush(); err != nil {
				return err
			}
			if hidden > 0 {
				a.printf("\n%d terminated server(s) hidden; add --all to see them.\n", hidden)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&status, "status", "", "only this status: "+strings.Join(serverStatuses, ", "))
	f.StringVar(&label, "label", "", "only servers with exactly this client label (case ignored)")
	f.BoolVar(&noLabel, "no-label", false, "only servers without a client label")
	f.StringVar(&query, "search", "", "only servers whose label, name, hostname or IP contains this")
	f.BoolVar(&all, "all", false, "include terminated servers")
	_ = cmd.RegisterFlagCompletionFunc("status", cobra.FixedCompletions(serverStatuses, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func (a *app) serversGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "get <server>",
		Aliases:           []string{"show"},
		Short:             "Show a server and its live state (scope servers:read)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			d, err := c.GetServer(cmd.Context(), s.ID)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, d.Raw)
				return nil
			}
			printServer(a, d.Server, d.Status)
			return nil
		},
	}
}

func printServer(a *app, s api.Server, live *api.LiveStatus) {
	t := newTable(a.env.Out)
	state := s.Status
	if live != nil && live.State != "" {
		state += " (" + live.State
		if live.State == "running" && live.UptimeSeconds != nil {
			state += ", up " + uptimeText(*live.UptimeSeconds)
		}
		state += ")"
	}
	fmt.Fprintf(t, "Name\t%s\n", orDash(str(s.Name)))
	fmt.Fprintf(t, "ID\t%s\n", s.ID)
	fmt.Fprintf(t, "Status\t%s\n", state)
	product := s.Type
	if s.Product != "" && s.Product != s.Type {
		product += " (" + s.Product + ")"
	}
	fmt.Fprintf(t, "Type\t%s\n", product)
	if s.Plan != nil {
		name := s.Plan.ID
		if s.Plan.Name != nil {
			name += " (" + *s.Plan.Name + ")"
		}
		fmt.Fprintf(t, "Plan\t%s\n", name)
	}
	if size := sizeText(s.Resources.VCPU, s.Resources.RAMGB, s.Resources.StorageGB); size != "" {
		fmt.Fprintf(t, "Resources\t%s\n", size)
	}
	if s.OS != nil {
		fmt.Fprintf(t, "OS\t%s\n", *s.OS)
	}
	fmt.Fprintf(t, "IPv4\t%s\n", orDash(str(s.IP)))
	if s.Type != "ipfwd" {
		if cmdText := sshCommandText(s, api.GuestUsername); cmdText != "" {
			note := ""
			if s.SharedIPv4() {
				note = "   (shared IPv4: SSH is on a forwarded port)"
			}
			fmt.Fprintf(t, "SSH\t%s%s\n", cmdText, note)
		}
	}
	if s.Price != nil {
		price := eurAmount(*s.Price) + " a month"
		if s.BillingCycle != nil {
			price += ", billed " + *s.BillingCycle
		}
		fmt.Fprintf(t, "Price\t%s\n", price)
	}
	if s.CreatedAt != nil {
		fmt.Fprintf(t, "Created\t%s\n", day(s.CreatedAt))
	}
	if s.ExpiresAt != nil {
		fmt.Fprintf(t, "Paid until\t%s\n", when(*s.ExpiresAt))
	}
	if s.ClientLabel != nil {
		fmt.Fprintf(t, "Label\t%s\n", *s.ClientLabel)
	}
	fmt.Fprintf(t, "Access\t%s\n", s.Access)
	if live != nil {
		if live.CPUPercent != nil {
			fmt.Fprintf(t, "CPU\t%.1f %%\n", *live.CPUPercent)
		}
		if live.MemUsedBytes != nil && live.MemTotalBytes != nil {
			fmt.Fprintf(t, "Memory\t%s of %s\n", bytesText(*live.MemUsedBytes), bytesText(*live.MemTotalBytes))
		}
		if live.DiskUsedBytes != nil && live.DiskTotalBytes != nil {
			fmt.Fprintf(t, "Disk\t%s of %s\n", bytesText(*live.DiskUsedBytes), bytesText(*live.DiskTotalBytes))
		}
	}
	_ = t.Flush()
}

func (a *app) powerCmd(action, short, verb string) *cobra.Command {
	return &cobra.Command{
		Use:               action + " <server>",
		Short:             short + " (scope servers:power)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			a.printf("%s %s...\n", verb, s.DisplayName())
			res, err := c.Power(cmd.Context(), s.ID, action)
			if err != nil {
				if api.ErrorCode(err) == "" && cmd.Context().Err() == nil {
					return fmt.Errorf("%w\nThe action may still have run. Check with: velordp servers get %s", err, s.DisplayName())
				}
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("Done: %s %s.\n", s.DisplayName(), map[string]string{"start": "is started", "stop": "is stopped", "reboot": "was rebooted"}[action])
			return nil
		},
	}
}

func (a *app) reinstallCmd() *cobra.Command {
	var osID string
	var yes bool
	cmd := &cobra.Command{
		Use:   "reinstall <server> --os <image>",
		Short: "Erase a server and install a fresh OS image (scope servers:provision)",
		Long: `Rebuild a server from a fresh image. Everything on its disk is erased; it keeps
its IP address. The rebuild takes several minutes and the new root password
is printed once at the end (it is also shown in the control panel).

See the images for a server's product line with: velordp catalog images`,
		Example: `  velordp servers reinstall web-01 --os ubuntu-24.04
  velordp servers reinstall web-01 --os debian-13 --yes --json`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			if osID == "" {
				msg := "add --os with the image to install"
				if cat, cerr := c.Catalog(cmd.Context()); cerr == nil {
					var ids []string
					for _, img := range cat.Images {
						if img.AvailableFor(s.Product) {
							ids = append(ids, img.ID)
						}
					}
					if len(ids) > 0 {
						msg += ". Images for " + s.Product + ": " + strings.Join(ids, ", ")
					}
				}
				return usagef("%s", msg)
			}

			a.printf("Reinstall %s (%s) with %s.\n", s.DisplayName(), orDash(str(s.IP)), osID)
			a.printf("Everything on its disk is erased. It keeps its IP address. This takes several minutes.\n")
			if err := a.confirm(yes, "Erase "+s.DisplayName()+" and reinstall it?"); err != nil {
				return err
			}
			a.printf("Rebuilding %s. If this is interrupted, the rebuild still finishes and the new password is in the control panel.\n", s.DisplayName())
			res, err := c.Reinstall(cmd.Context(), s.ID, osID)
			if err != nil {
				if api.ErrorCode(err) == "" && cmd.Context().Err() == nil {
					return fmt.Errorf("%w\nThe rebuild may still be running. 'velordp servers get %s' shows the new OS once it is done; do not start it again before that", err, s.DisplayName())
				}
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			switch res.Status {
			case "pending":
				a.printf("The rebuild was handed to our team to finish. You get an email when it is ready.\n")
			case "suspended":
				a.printf("Rebuilt, but the server is suspended because its paid period ended. Extend it to start it again: velordp servers extend %s\n", s.DisplayName())
			default:
				a.printf("Done: %s now runs %s.\n", s.DisplayName(), osID)
			}
			if res.Credentials != nil {
				a.printf("\nNew login (store it now, it is shown only this once):\n")
				a.printf("  user:     %s\n  password: %s\n", res.Credentials.Username, res.Credentials.Password)
				if cmdText := sshCommandText(s, res.Credentials.Username); cmdText != "" {
					a.printf("  connect:  %s\n", cmdText)
				}
			} else if res.CredentialsHidden {
				a.printf("A new root password was set. You may not see it: the owner can, in the control panel.\n")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&osID, "os", "", "image id, such as ubuntu-24.04 (see velordp catalog images)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	_ = cmd.RegisterFlagCompletionFunc("os", a.completeCatalog(imageIDs))
	return cmd
}

func (a *app) deleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <server>",
		Aliases: []string{"terminate", "rm"},
		Short:   "Terminate a server for good (scope servers:provision)",
		Long: `Terminate a server. The server and its disk are destroyed straight away and
this cannot be undone: unlike Delete in the control panel, there is no
restore window. Copy off anything you need first. Only the owner can do this.

A card subscription that pays only for this server is cancelled with it.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			if s.Status == "terminated" {
				a.printf("%s is already terminated. Nothing to do.\n", s.DisplayName())
				if a.json {
					writeJSON(a.env.Out, map[string]any{"ok": true, "status": "terminated"})
				}
				return nil
			}
			a.printf("Terminate %s (%s, %s, %s).\n", s.DisplayName(), orDash(s.PlanID()), orDash(str(s.IP)), s.ID)
			a.printf("The server and its disk are destroyed straight away. This cannot be undone.\n")
			if err := a.confirm(yes, "Terminate "+s.DisplayName()+" for good?"); err != nil {
				return err
			}
			res, err := c.DeleteServer(cmd.Context(), s.ID)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("Terminated %s.\n", s.DisplayName())
			switch res.Billing {
			case "cancelled":
				a.printf("Its card subscription was cancelled with it.\n")
			case "support":
				a.printf("Its card subscription could not be cancelled automatically. Support was told and cancels it for you.\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func (a *app) extendCmd() *cobra.Command {
	var months int
	var dryRun, yes bool
	var key string
	cmd := &cobra.Command{
		Use:     "extend <server>",
		Aliases: []string{"renew"},
		Short:   "Pay for more months of a server from your balance (scope orders, resellers)",
		Long: `Extend (renew) a server by 1 to 12 months, paid from your balance with the same
price and discount as the Extend button. A server suspended because its paid
period ended starts again.

The price is shown first and you confirm it. It is then sent along with the
payment, so you are never charged a different amount. The call carries an
Idempotency-Key, so a retry after a network error charges once.`,
		Example: `  velordp servers extend web-01
  velordp servers extend web-01 --months 3 --dry-run
  velordp servers extend web-01 --months 12 --yes --json`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			if months < 1 || months > 12 {
				return usagef("--months must be from 1 to 12")
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			quote, err := c.Extend(cmd.Context(), s.ID, api.ExtendRequest{Months: months, DryRun: true}, "")
			if err != nil {
				return err
			}
			if dryRun {
				if a.json {
					writeRaw(a.env.Out, quote.Raw)
					return nil
				}
			}
			e := quote.Extension
			a.printf("Extend %s by %d month(s): %s.\n", s.DisplayName(), e.Months, priceLine(e.TotalCents, e.ListCents, e.Discount))
			a.printf("Paid until %s afterwards.\n", when(e.PaidUntil))
			a.balanceNote(cmd, c, e.TotalCents)
			if dryRun {
				a.printf("Dry run: nothing was charged.\n")
				return nil
			}
			if err := a.confirm(yes, fmt.Sprintf("Pay %s from your balance?", eur(e.TotalCents))); err != nil {
				return err
			}
			if key == "" {
				key = api.NewIdempotencyKey()
			}
			total := e.TotalCents
			res, err := c.Extend(cmd.Context(), s.ID, api.ExtendRequest{Months: months, ExpectedAmountCents: &total}, key)
			if err != nil {
				return withKeyHint(err, key)
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			paidUntil := res.Extension.PaidUntil
			if res.Extension.ExpiresAt != nil {
				paidUntil = *res.Extension.ExpiresAt
			}
			a.printf("Done: %s is paid until %s.\n", s.DisplayName(), when(paidUntil))
			if res.Extension.PaymentID != nil {
				a.printf("Payment %s (it is on your receipts).\n", *res.Extension.PaymentID)
			}
			if res.Replayed {
				a.printf("(This request had already been carried out; nothing was charged twice.)\n")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.IntVar(&months, "months", 1, "months to add, 1 to 12")
	f.BoolVar(&dryRun, "dry-run", false, "show the price only")
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	f.StringVar(&key, "idempotency-key", "", "reuse the key of an interrupted run so it is charged once (default: a new one)")
	return cmd
}

func (a *app) upgradeCmd() *cobra.Command {
	var plan string
	var vcpu, ram, storage int
	var dryRun, yes bool
	var key string
	cmd := &cobra.Command{
		Use:   "upgrade <server> [--plan <plan> | --vcpu N --ram GB --storage GB]",
		Short: "List upgrades or upgrade a server, paid from your balance (scope orders, resellers)",
		Long: `Without --plan or a size, list what the server can be upgraded to, priced now.

With --plan (fixed plans) or --vcpu/--ram/--storage (custom builds), upgrade
it for the rest of its paid period, paid from your balance and applied at
once. The price is shown first and you confirm it. A virtual machine (KVM,
VDS) needs a restart for more CPU and memory; you are told when.`,
		Example: `  velordp servers upgrade web-01
  velordp servers upgrade web-01 --plan kvm-plus
  velordp servers upgrade build-01 --vcpu 4 --ram 8 --storage 120 --dry-run`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			sizeSet := cmd.Flags().Changed("vcpu") || cmd.Flags().Changed("ram") || cmd.Flags().Changed("storage")
			if plan != "" && sizeSet {
				return usagef("use either --plan or --vcpu/--ram/--storage, not both")
			}
			if sizeSet && (vcpu <= 0 || ram <= 0 || storage <= 0) {
				return usagef("a custom size needs all three: --vcpu, --ram and --storage")
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}

			if plan == "" && !sizeSet {
				opts, err := c.UpgradeOptions(cmd.Context(), s.ID)
				if err != nil {
					return err
				}
				if a.json {
					writeRaw(a.env.Out, opts.Raw)
					return nil
				}
				return printUpgradeOptions(a, s, opts.Options)
			}

			req := api.UpgradeRequest{PlanID: plan, DryRun: true}
			if sizeSet {
				req = api.UpgradeRequest{Size: &api.Size{VCPU: vcpu, RAMGB: ram, StorageGB: storage}, DryRun: true}
			}
			quote, err := c.Upgrade(cmd.Context(), s.ID, req, "")
			if err != nil {
				return err
			}
			if dryRun && a.json {
				writeRaw(a.env.Out, quote.Raw)
				return nil
			}
			u := quote.Upgrade
			target := u.PlanID
			if target == "" {
				target = "a custom size"
			}
			a.printf("Upgrade %s to %s (%d vCPU, %d GB RAM, %d GB disk).\n", s.DisplayName(), target, u.Size.VCPU, u.Size.RAMGB, u.Size.StorageGB)
			disc := api.Discount{}
			if u.Discount != nil {
				disc = *u.Discount
			}
			a.printf("Due now, for the rest of the paid period: %s. Then %s a month.\n", priceLine(u.DueNowCents, u.ListCents, disc), eur(u.NewMonthlyCents))
			a.balanceNote(cmd, c, u.DueNowCents)
			if dryRun {
				a.printf("Dry run: nothing was charged.\n")
				return nil
			}
			if err := a.confirm(yes, fmt.Sprintf("Pay %s from your balance and upgrade now?", eur(u.DueNowCents))); err != nil {
				return err
			}
			if key == "" {
				key = api.NewIdempotencyKey()
			}
			due := u.DueNowCents
			req.DryRun = false
			req.ExpectedAmountCents = &due
			res, err := c.Upgrade(cmd.Context(), s.ID, req, key)
			if err != nil {
				return withKeyHint(err, key)
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			r := res.Upgrade.Result
			switch {
			case r == nil || r.State == "applied":
				a.printf("Done: %s is upgraded.\n", s.DisplayName())
			case r.State == "pending":
				a.printf("Paid. The upgrade is queued and applied within a few minutes.\n")
			default:
				a.printf("Paid, but the upgrade could not be applied automatically. Our team was told and applies it for you.\n")
			}
			if r != nil && r.Message != nil && *r.Message != "" {
				a.printf("%s\n", *r.Message)
			}
			if r != nil && r.NeedsReboot {
				a.printf("Restart it to use the new CPU and memory: velordp servers reboot %s\n", s.DisplayName())
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&plan, "plan", "", "plan to upgrade to (see the list without flags)")
	f.IntVar(&vcpu, "vcpu", 0, "custom builds: vCPU cores")
	f.IntVar(&ram, "ram", 0, "custom builds: memory in GB")
	f.IntVar(&storage, "storage", 0, "custom builds: disk in GB")
	f.BoolVar(&dryRun, "dry-run", false, "show the price only")
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	f.StringVar(&key, "idempotency-key", "", "reuse the key of an interrupted run so it is charged once (default: a new one)")
	return cmd
}

func printUpgradeOptions(a *app, s api.Server, o api.UpgradeOptions) error {
	if o.Mode == "custom" {
		a.printf("%s is a custom build. Pick a bigger size with --vcpu, --ram and --storage.\n", s.DisplayName())
		if len(o.Current) > 0 && string(o.Current) != "null" {
			a.printf("Current size: ")
			writeRaw(a.human(), o.Current)
		}
		if len(o.Limits) > 0 && string(o.Limits) != "null" {
			a.printf("Limits (min, max, step):\n")
			writeRaw(a.human(), o.Limits)
		}
		return nil
	}
	if len(o.Plans) == 0 {
		a.printf("%s cannot be upgraded to a bigger plan right now.\n", s.DisplayName())
		return nil
	}
	t := newTable(a.env.Out)
	fmt.Fprintln(t, "PLAN\tNAME\tSIZE\tTRAFFIC\tMONTHLY AFTER\tDUE NOW")
	for _, p := range o.Plans {
		traffic := "unmetered"
		if p.Traffic != nil {
			traffic = *p.Traffic
		}
		fmt.Fprintf(t, "%s\t%s\t%d vCPU, %d GB, %d GB\t%s\t%s\t%s\n", p.PlanID, p.Name, p.Size.VCPU, p.Size.RAMGB, p.Size.StorageGB, traffic, eur(p.NewMonthlyCents), eur(p.DueNowCents))
	}
	if err := t.Flush(); err != nil {
		return err
	}
	a.printf("\nUpgrade with: velordp servers upgrade %s --plan <plan>\n", s.DisplayName())
	return nil
}

// balanceNote says whether the balance covers an amount. Best effort: a
// token that cannot read the balance just skips it.
func (a *app) balanceNote(cmd *cobra.Command, c *api.Client, cents int64) {
	b, err := c.Balance(cmd.Context())
	if err != nil {
		return
	}
	if b.Balance.Cents >= cents {
		a.printf("Your balance is %s, which covers it.\n", eur(b.Balance.Cents))
		return
	}
	a.printf("Your balance is %s, which does not cover it. Top up at %s first; nothing is charged until then.\n", eur(b.Balance.Cents), BillingURL)
}

// withKeyHint tells the person how to repeat a money call safely when the
// answer never arrived.
func withKeyHint(err error, key string) error {
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		return err
	}
	return fmt.Errorf("%w\nThe answer did not arrive, so it is not known whether it went through. Repeat the same command with --idempotency-key %s: it is carried out once at most", err, key)
}

func (a *app) labelCmd() *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:   "label <server> [<label>]",
		Short: "Set or clear your client label on a server (scope orders or servers:provision)",
		Long: `Set your own reference for the client a server is for (up to 80 characters),
or remove it with --clear. Only you see it; people you share the server with
do not. Filter by it with: velordp servers list --label "<label>"`,
		Example: `  velordp servers label web-01 "ACME Ltd"
  velordp servers label web-01 --clear`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			var label *string
			switch {
			case clear && len(args) == 2:
				return usagef("give a label or --clear, not both")
			case !clear && len(args) == 1:
				return usagef("give the label to set, or --clear to remove it")
			case !clear:
				l := args[1]
				label = &l
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			res, err := c.SetLabel(cmd.Context(), s.ID, label)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			if res.Server.ClientLabel == nil {
				a.printf("Removed the label from %s.\n", s.DisplayName())
			} else {
				a.printf("Labelled %s: %s\n", s.DisplayName(), *res.Server.ClientLabel)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "remove the label")
	return cmd
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
