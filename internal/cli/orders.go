package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

var billingCycles = []string{"monthly", "quarterly", "annually", "hourly", "custom-1", "custom-2", "custom-6"}

func (a *app) ordersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "orders",
		Aliases: []string{"order"},
		Short:   "Order servers paid from your balance, and follow your orders",
	}
	cmd.AddCommand(a.ordersCreateCmd(), a.ordersListCmd(), a.ordersGetCmd())
	return cmd
}

func (a *app) ordersCreateCmd() *cobra.Command {
	var (
		req        api.OrderRequest
		addonsJSON string
		vcpu       int
		ram        int
		storage    int
		dryRun     bool
		yes        bool
		wait       bool
		waitFor    time.Duration
		key        string
	)
	cmd := &cobra.Command{
		Use:   "create --plan <plan> --os <image> [--cycle monthly]",
		Short: "Order servers, paid from your balance (scope orders, approved resellers)",
		Long: `Order servers paid from your balance, through the same checks and prices as
the checkout page. The exact price, with your discount, is shown first and you
confirm it (--yes skips the question; --dry-run only shows the price).

The order carries an Idempotency-Key, so a retry after a network error places
it once. Its servers are then set up, which takes a few minutes: add --wait
to follow it until they are ready.

Ordering through the API is for approved resellers (apply in the dashboard
under Reseller). Servers ordered this way start at once.

Billing cycles: monthly, quarterly, annually, custom-N (N months, 1 to 12) or
hourly (pay as you go, charged from the balance as it runs).`,
		Example: `  velordp orders create --plan lxc-micro --os ubuntu-24.04 --cycle monthly
  velordp orders create --plan kvm-basic --os debian-13 --hostname web-01 --label "ACME Ltd" --wait
  velordp orders create --plan lxc-micro --os ubuntu-24.04 --dry-run --json
  velordp orders create --plan kvm-custom --vcpu 4 --ram 8 --storage 120 --os ubuntu-24.04
  velordp orders create --plan lxc-small --os ubuntu-24.04 --addons '{"dedicatedIpv4":1}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if req.PlanID == "" {
				return usagef("add --plan (see the plans with: velordp catalog plans)")
			}
			if req.Quantity < 1 || req.Quantity > 100 {
				return usagef("--quantity must be from 1 to 100")
			}
			if cmd.Flags().Changed("vcpu") || cmd.Flags().Changed("ram") || cmd.Flags().Changed("storage") {
				if vcpu <= 0 || ram <= 0 || storage <= 0 {
					return usagef("a custom build needs all three: --vcpu, --ram and --storage")
				}
				req.Custom = &api.Size{VCPU: vcpu, RAMGB: ram, StorageGB: storage}
			}
			if addonsJSON != "" {
				dec := json.NewDecoder(bytes.NewReader([]byte(addonsJSON)))
				dec.DisallowUnknownFields()
				var addons api.OrderAddons
				if err := dec.Decode(&addons); err != nil {
					return usagef("--addons is not valid: %v. Keys: dedicatedIpv4, extraNvmeGb, extraTrafficTb, backupSlots, managedSupport, unmeteredTraffic, extraPortBlocks", err)
				}
				req.Addons = &addons
			}
			if req.Quantity == 1 {
				req.Quantity = 0 // the API default; keeps the body minimal
			}

			c, err := a.client()
			if err != nil {
				return err
			}

			// 1. Price it. Nothing is stored or charged.
			priceReq := req
			priceReq.DryRun = true
			quote, err := c.CreateOrder(cmd.Context(), priceReq, "")
			if err != nil {
				return err
			}
			if dryRun && a.json {
				writeRaw(a.env.Out, quote.Raw)
				return nil
			}
			a.printOrderQuote(req, quote)
			if dryRun {
				a.printf("Dry run: nothing was ordered or charged.\n")
				return nil
			}
			if quote.Balance != nil && !quote.Balance.CoversIt {
				return fmt.Errorf("your balance (%s) does not cover this order. Top up at %s, then run the same command again. Nothing was charged", eur(quote.Balance.Cents), BillingURL)
			}

			// 2. Confirm, then place it once.
			question := "Place this order?"
			if quote.Pricing != nil && quote.Pricing.TotalCents > 0 {
				question = fmt.Sprintf("Pay %s from your balance and place the order?", eur(quote.Pricing.TotalCents))
			}
			if err := a.confirm(yes, question); err != nil {
				return err
			}
			if key == "" {
				key = api.NewIdempotencyKey()
			}
			res, err := c.CreateOrder(cmd.Context(), req, key)
			if err != nil {
				return withKeyHint(err, key)
			}
			if res.Order == nil {
				return fmt.Errorf("the order was accepted but the answer did not include it. Check with: velordp orders list")
			}
			o := *res.Order
			if !wait && a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("Ordered: order %s, %s from your balance.\n", o.ID, eurAmount(o.Amount))
			if res.Replayed {
				a.printf("(This order had already been placed by an earlier run with the same key; nothing was charged twice.)\n")
			}
			if !wait {
				a.printf("Your server is being set up; this usually takes a few minutes.\n")
				a.printf("Follow it with: velordp orders get %s --wait\n", o.ID)
				return nil
			}
			return a.waitForOrder(cmd.Context(), c, o.ID, waitFor)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.PlanID, "plan", "", "plan id, such as lxc-micro or kvm-basic (see velordp catalog plans)")
	f.StringVar(&req.OS, "os", "", "image id, such as ubuntu-24.04 (see velordp catalog images)")
	f.StringVar(&req.BillingCycle, "cycle", "monthly", "monthly, quarterly, annually, custom-N (1-12 months) or hourly")
	f.StringVar(&req.Hostname, "hostname", "", "hostname (one is made up when left out)")
	f.IntVar(&req.Quantity, "quantity", 1, "number of servers")
	f.StringVar(&req.ClientLabel, "label", "", "your client label, set on every server of the order")
	f.StringSliceVar(&req.SSHKeyIDs, "ssh-key-id", nil, "id of an SSH key saved in the dashboard (repeatable)")
	f.BoolVar(&req.SSHKeyOnly, "ssh-key-only", false, "turn password login off (keys only)")
	f.StringSliceVar(&req.Apps, "app", nil, "one-click app to install once the server is ready (repeatable)")
	f.IntVar(&vcpu, "vcpu", 0, "custom builds: vCPU cores")
	f.IntVar(&ram, "ram", 0, "custom builds: memory in GB")
	f.IntVar(&storage, "storage", 0, "custom builds: disk in GB")
	f.StringVar(&addonsJSON, "addons", "", `add-ons per server as JSON, such as '{"dedicatedIpv4":1,"backupSlots":2}'`)
	f.BoolVar(&dryRun, "dry-run", false, "show the price only; nothing is ordered")
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	f.BoolVar(&wait, "wait", false, "wait until every server of the order is ready")
	f.DurationVar(&waitFor, "wait-timeout", 20*time.Minute, "how long --wait waits")
	f.StringVar(&key, "idempotency-key", "", "reuse the key of an interrupted run so the order is placed once (default: a new one)")
	_ = cmd.RegisterFlagCompletionFunc("plan", a.completeCatalog(planIDs))
	_ = cmd.RegisterFlagCompletionFunc("os", a.completeCatalog(imageIDs))
	_ = cmd.RegisterFlagCompletionFunc("cycle", cobra.FixedCompletions(billingCycles, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func (a *app) printOrderQuote(req api.OrderRequest, q *api.OrderResult) {
	p := q.Pricing
	if p == nil {
		return
	}
	what := fmt.Sprintf("%d x %s", p.Quantity, p.PlanID)
	if req.OS != "" {
		what += ", " + req.OS
	}
	what += ", " + p.BillingCycle
	if req.Hostname != "" {
		what += ", hostname " + req.Hostname
	}
	a.printf("Order: %s\n", what)
	if p.HourlyRateE4 != nil && p.TotalCents == 0 {
		a.printf("Price: pay as you go, %s per server, charged from your balance as it runs.\n", hourly(*p.HourlyRateE4))
	} else {
		a.printf("Price: %s now.\n", priceLine(p.TotalCents, p.ListCents, p.Discount))
	}
	if q.Balance != nil {
		if q.Balance.CoversIt {
			a.printf("Your balance is %s, which covers it.\n", eur(q.Balance.Cents))
		} else {
			a.printf("Your balance is %s, which does not cover it.\n", eur(q.Balance.Cents))
		}
	}
}

// waitForOrder polls GET /orders/{id} until every server is active.
func (a *app) waitForOrder(ctx context.Context, c *api.Client, id string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	a.printf("Waiting for the servers to be ready (up to %s; Ctrl+C stops waiting, not the order)...\n", limit)
	lastState := ""
	for {
		env, err := c.GetOrder(ctx, id)
		if err != nil {
			return err
		}
		o := env.Order
		if o.Ready && len(o.Servers) > 0 {
			if a.json {
				writeRaw(a.env.Out, env.Raw)
				return nil
			}
			a.printf("Ready.\n\n")
			a.printOrderServers(o)
			return nil
		}
		state := orderProgress(o)
		if state != lastState {
			a.printf("  %s\n", state)
			lastState = state
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the servers are not ready after %s. They are still being set up; nothing is lost. Check again with: velordp orders get %s --wait", limit, id)
		}
		if err := a.sleep(ctx, 10*time.Second); err != nil {
			return err
		}
	}
}

func (a *app) sleep(ctx context.Context, d time.Duration) error {
	if a.env.Sleep != nil {
		return a.env.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func orderProgress(o api.Order) string {
	if len(o.Servers) == 0 {
		return "paid, setup is starting"
	}
	counts := map[string]int{}
	for _, s := range o.Servers {
		counts[s.Status]++
	}
	var parts []string
	for _, st := range []string{"pending", "provisioning", "active", "suspended", "terminated"} {
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, st))
		}
	}
	return strings.Join(parts, ", ")
}

func (a *app) printOrderServers(o api.Order) {
	t := newTable(a.env.Out)
	fmt.Fprintln(t, "NAME\tID\tSTATUS\tIPV4\tCONNECT")
	for _, s := range o.Servers {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", s.DisplayName(), s.ID, s.Status, orDash(str(s.IP)), orDash(sshCommandText(s, api.GuestUsername)))
	}
	_ = t.Flush()
	a.printf("\nThe root password is in the control panel and in your email. Or connect with: velordp ssh <name>\n")
}

func (a *app) ordersListCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your latest orders (scope orders or billing:read)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 || limit > 100 {
				return usagef("--limit must be from 1 to 100")
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			list, err := c.ListOrders(cmd.Context(), limit)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, list.Raw)
				return nil
			}
			if len(list.Orders) == 0 {
				a.printf("No orders yet.\n")
				return nil
			}
			t := newTable(a.env.Out)
			fmt.Fprintln(t, "ID\tDATE\tPLAN\tQTY\tCYCLE\tAMOUNT\tPAID WITH\tSTATUS\tREADY\tLABEL")
			for _, o := range list.Orders {
				fmt.Fprintf(t, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%v\t%s\n", o.ID, orDash(day(o.CreatedAt)), o.PlanID, o.Quantity,
					orDash(str(o.BillingCycle)), eurAmount(o.Amount), o.PaymentMethod, o.Status, o.Ready, orDash(str(o.ClientLabel)))
			}
			return t.Flush()
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "how many, 1 to 100")
	return cmd
}

func (a *app) ordersGetCmd() *cobra.Command {
	var wait bool
	var waitFor time.Duration
	cmd := &cobra.Command{
		Use:   "get <order-id>",
		Short: "Show an order and its servers (scope orders or billing:read)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			if wait {
				return a.waitForOrder(cmd.Context(), c, args[0], waitFor)
			}
			env, err := c.GetOrder(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, env.Raw)
				return nil
			}
			o := env.Order
			t := newTable(a.env.Out)
			fmt.Fprintf(t, "Order\t%s\n", o.ID)
			fmt.Fprintf(t, "Status\t%s\n", o.Status)
			fmt.Fprintf(t, "Plan\t%d x %s, %s\n", o.Quantity, o.PlanID, orDash(str(o.BillingCycle)))
			fmt.Fprintf(t, "Amount\t%s (%s)\n", eurAmount(o.Amount), o.PaymentMethod)
			if o.ClientLabel != nil {
				fmt.Fprintf(t, "Label\t%s\n", *o.ClientLabel)
			}
			if o.CreatedAt != nil {
				fmt.Fprintf(t, "Created\t%s\n", when(*o.CreatedAt))
			}
			fmt.Fprintf(t, "Ready\t%v\n", o.Ready)
			_ = t.Flush()
			if len(o.Servers) > 0 {
				a.printf("\n")
				a.printOrderServers(o)
			} else {
				a.printf("\nIts servers appear here in a moment, once setup starts.\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until every server of the order is ready")
	cmd.Flags().DurationVar(&waitFor, "wait-timeout", 20*time.Minute, "how long --wait waits")
	return cmd
}
