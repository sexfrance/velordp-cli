package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

func (a *app) webhooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "webhooks",
		Aliases: []string{"webhook", "hooks"},
		Short:   "List, add, test and remove webhooks (scope webhooks)",
		Long: `A webhook is an https address of yours that gets a signed POST for each event
it picks. Check the X-VeloRDP-Signature header of every delivery with the
webhook's signing secret. Wherever a command takes <webhook>, give its id or
its label.

Event types: ` + strings.Join(api.WebhookEvents, ", ") + `.`,
	}
	cmd.AddCommand(
		a.webhooksListCmd(),
		a.webhooksAddCmd(),
		a.webhooksDeleteCmd(),
		a.webhooksRotateCmd(),
		a.webhooksTestCmd(),
	)
	return cmd
}

func (a *app) webhooksListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your webhooks (scope webhooks)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			list, err := c.ListWebhooks(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, list.Raw)
				return nil
			}
			if len(list.Webhooks) == 0 {
				a.printf("No webhooks yet. Add one with: velordp webhooks add <https-url>\n")
				return nil
			}
			t := newTable(a.env.Out)
			fmt.Fprintln(t, "ID\tLABEL\tADDRESS\tEVENTS\tSTATE\tLAST DELIVERY")
			for _, w := range list.Webhooks {
				state := "on"
				if !w.Enabled {
					state = "paused"
				}
				last := "-"
				if w.LastDeliveryAt != nil {
					last = when(*w.LastDeliveryAt)
					if w.LastStatus != nil {
						last += ", " + *w.LastStatus
					}
				}
				fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", w.ID, orDash(str(w.Label)), w.Address, eventsText(w.Events), state, last)
			}
			return t.Flush()
		},
	}
}

// eventsText: "all", "tests only", or the event types.
func eventsText(events []string) string {
	switch {
	case len(events) == 0:
		return "tests only"
	case len(events) >= len(api.WebhookEvents):
		return "all"
	}
	return strings.Join(events, ", ")
}

func (a *app) webhooksAddCmd() *cobra.Command {
	var label string
	var events []string
	cmd := &cobra.Command{
		Use:   "add <https-url>",
		Short: "Add a webhook; its signing secret is shown once (scope webhooks)",
		Long: `Add an https address that gets a signed POST for each event it picks: every
event type, unless you name some with --event. The address must be reachable
from the internet; a typo in its host name shows at once.

The signing secret is shown only in this answer: store it, and check the
X-VeloRDP-Signature header of every delivery with it. Lost it? Make a new
one with 'velordp webhooks rotate-secret <webhook>'.`,
		Example: `  velordp webhooks add https://hooks.example.com/velordp --label "Billing system"
  velordp webhooks add https://hooks.example.com/velordp --event server.alert --event server.recovered`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			req := api.WebhookRequest{URL: strings.TrimSpace(args[0]), Events: events}
			if cmd.Flags().Changed("label") {
				req.Label = &label
			}
			res, err := c.CreateWebhook(cmd.Context(), req)
			if err != nil {
				return withHint(err, "See your webhooks with: velordp webhooks list", "limit_reached")
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			w := res.Webhook
			a.printf("Added webhook %s (%s, events: %s).\n", w.ID, w.Address, eventsText(w.Events))
			a.printSecret(res.Secret)
			a.printf("Check that deliveries reach you: velordp webhooks test %s\n", w.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "your name for it")
	cmd.Flags().StringSliceVar(&events, "event", nil, "an event type it gets (repeatable; default: all)")
	_ = cmd.RegisterFlagCompletionFunc("event", cobra.FixedCompletions(api.WebhookEvents, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func (a *app) printSecret(secret string) {
	a.printf("\nSigning secret (shown only this once, store it now):\n  %s\n\n", secret)
}

// resolveWebhook finds a webhook by its id or its label.
func (a *app) resolveWebhook(ctx context.Context, c *api.Client, ref string) (api.Webhook, error) {
	list, err := c.ListWebhooks(ctx)
	if err != nil {
		return api.Webhook{}, err
	}
	w, err := matchByIDOrName(list.Webhooks, strings.TrimSpace(ref), "webhook",
		func(w api.Webhook) string { return w.ID }, func(w api.Webhook) string { return str(w.Label) })
	if err != nil {
		return api.Webhook{}, fmt.Errorf("%w. See your webhooks with: velordp webhooks list", err)
	}
	return w, nil
}

func webhookName(w api.Webhook) string {
	if w.Label != nil && *w.Label != "" {
		return fmt.Sprintf("%q (%s)", *w.Label, w.Address)
	}
	return w.Address
}

func (a *app) webhooksDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "delete <webhook>",
		Aliases:           []string{"rm", "remove"},
		Short:             "Remove a webhook and its delivery log (scope webhooks)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeWebhooks,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			w, err := a.resolveWebhook(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			a.printf("Remove the webhook %s. Its delivery log goes with it, and deliveries waiting to be tried again are dropped.\n", webhookName(w))
			if err := a.confirm(yes, "Remove this webhook?"); err != nil {
				return err
			}
			res, err := c.DeleteWebhook(cmd.Context(), w.ID)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("%s\n", res.Message)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func (a *app) webhooksRotateCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "rotate-secret <webhook>",
		Short: "Make a new signing secret for a webhook (scope webhooks)",
		Long: `Make a new signing secret, shown only this once. The current one stops working
at once: every delivery from now on, retries of earlier events included, is
signed with the new one. Update your receiver right after.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeWebhooks,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			w, err := a.resolveWebhook(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			a.printf("Make a new signing secret for %s. The current secret stops working at once; update your receiver right after.\n", webhookName(w))
			if err := a.confirm(yes, "Make a new secret?"); err != nil {
				return err
			}
			res, err := c.RotateWebhookSecret(cmd.Context(), w.ID)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("New secret made. Deliveries are signed with it from now on.\n")
			a.printSecret(res.Secret)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func (a *app) webhooksTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test <webhook>",
		Short: "Send the test event to a webhook now (scope webhooks)",
		Long: `Send the test event to a webhook and wait for its answer (about 8 seconds at
most). It is signed like every event, sent once, and listed in the
dashboard's delivery log; paused webhooks get it too. The command exits with
code 1 when it did not arrive.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeWebhooks,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			w, err := a.resolveWebhook(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			res, err := c.TestWebhook(cmd.Context(), w.ID)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
			} else if res.Delivered {
				a.printf("Delivered to %s: %s\n", w.Address, res.Message)
			} else {
				a.printf("Not delivered to %s: %s\n", w.Address, res.Message)
			}
			if !res.Delivered {
				return &ExitError{Code: ExitFailure}
			}
			return nil
		},
	}
}

func (a *app) completeWebhooks(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	c, err := a.client()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	list, err := c.ListWebhooks(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	out := make([]string, 0, len(list.Webhooks))
	for _, w := range list.Webhooks {
		out = append(out, w.ID+"\t"+strings.TrimSpace(str(w.Label)+" "+w.Address))
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
