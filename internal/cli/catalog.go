package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

var categories = []string{"lxc", "kvm", "vds", "openclaw", "ipfwd"}

func (a *app) catalogCmd() *cobra.Command {
	var category string
	show := func(plans, images, cycles bool) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, _ []string) error {
			if category != "" && !contains(categories, category) {
				return usagef("--category must be one of %s", strings.Join(categories, ", "))
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			cat, err := c.Catalog(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				return a.catalogJSON(cat, category, plans, images, cycles)
			}
			if plans {
				a.printPlans(cat.Plans, category)
			}
			if images {
				if plans {
					fmt.Fprintln(a.env.Out)
				}
				a.printImages(cat.Images, category)
			}
			if cycles {
				fmt.Fprintln(a.env.Out)
				t := newTable(a.env.Out)
				fmt.Fprintln(t, "BILLING CYCLE\tMONTHS\tDISCOUNT")
				for _, b := range cat.BillingCycles {
					disc := "-"
					if b.DiscountPercent > 0 {
						disc = fmt.Sprintf("%.2f %%", b.DiscountPercent)
						if b.Badge != "" {
							disc += " (" + b.Badge + ")"
						}
					}
					fmt.Fprintf(t, "%s\t%d\t%s\n", b.ID, b.Months, disc)
				}
				_ = t.Flush()
				a.printf("Orders also take custom-N (N months, 1 to 12) and hourly (pay as you go).\n")
			}
			return nil
		}
	}
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Show plans, OS images and billing cycles you can order (scope servers:read)",
		Example: `  velordp catalog
  velordp catalog plans --category lxc
  velordp catalog images --category kvm
  velordp catalog --json`,
		Args: cobra.NoArgs,
		RunE: show(true, true, true),
	}
	cmd.PersistentFlags().StringVar(&category, "category", "", "only this product line: "+strings.Join(categories, ", "))
	_ = cmd.RegisterFlagCompletionFunc("category", cobra.FixedCompletions(categories, cobra.ShellCompDirectiveNoFileComp))
	cmd.AddCommand(
		&cobra.Command{Use: "plans", Short: "Show the plans", Args: cobra.NoArgs, RunE: show(true, false, false)},
		&cobra.Command{Use: "images", Short: "Show the OS images and where each one can be installed", Args: cobra.NoArgs, RunE: show(false, true, false)},
	)
	return cmd
}

func (a *app) catalogJSON(cat *api.Catalog, category string, plans, images, cycles bool) error {
	if category == "" && plans && images && cycles {
		writeRaw(a.env.Out, cat.Raw)
		return nil
	}
	// Keep every item exactly as the API sent it.
	var env struct {
		Plans         []json.RawMessage `json:"plans"`
		Images        []json.RawMessage `json:"images"`
		Addons        json.RawMessage   `json:"addons"`
		BillingCycles json.RawMessage   `json:"billingCycles"`
		CustomBuilds  []json.RawMessage `json:"customBuilds"`
		Terms         json.RawMessage   `json:"terms"`
	}
	if err := json.Unmarshal(cat.Raw, &env); err != nil {
		return err
	}
	out := map[string]any{}
	if plans {
		kept := []json.RawMessage{}
		for i, p := range cat.Plans {
			if (category == "" || p.Category == category) && i < len(env.Plans) {
				kept = append(kept, env.Plans[i])
			}
		}
		out["plans"] = kept
	}
	if images {
		kept := []json.RawMessage{}
		for i, img := range cat.Images {
			if (category == "" || img.AvailableFor(category)) && i < len(env.Images) {
				kept = append(kept, env.Images[i])
			}
		}
		out["images"] = kept
	}
	if cycles {
		out["addons"] = env.Addons
		out["billingCycles"] = env.BillingCycles
		if env.Terms != nil {
			out["terms"] = env.Terms
		}
		if env.CustomBuilds != nil {
			kept := []json.RawMessage{}
			for _, b := range env.CustomBuilds {
				var cb struct {
					Category string `json:"category"`
				}
				if json.Unmarshal(b, &cb) == nil && (category == "" || cb.Category == category) {
					kept = append(kept, b)
				}
			}
			out["customBuilds"] = kept
		}
	}
	writeJSON(a.env.Out, out)
	return nil
}

func (a *app) printPlans(plans []api.Plan, category string) {
	t := newTable(a.env.Out)
	fmt.Fprintln(t, "PLAN\tLINE\tNAME\tPRICE/MONTH\tCPU\tRAM\tDISK\tIPV4\tTRAFFIC")
	for _, p := range plans {
		if category != "" && p.Category != category {
			continue
		}
		cpu := "-"
		if n, ok := p.SpecInt("vcpu"); ok {
			cpu = fmt.Sprintf("%d vCPU", n)
		} else if n, ok := p.SpecInt("cores"); ok {
			cpu = fmt.Sprintf("%d cores", n)
		}
		ram := "-"
		if n, ok := p.SpecInt("ramGb"); ok {
			ram = fmt.Sprintf("%d GB", n)
		}
		disk := "-"
		if n, ok := p.SpecInt("storageGb"); ok {
			disk = fmt.Sprintf("%d GB", n)
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Category, p.Name, eurAmount(p.Price), cpu, ram, disk,
			orDash(p.SpecString("ipv4")), orDash(p.SpecString("traffic")))
	}
	_ = t.Flush()
}

func (a *app) printImages(images []api.Image, category string) {
	t := newTable(a.env.Out)
	fmt.Fprintln(t, "IMAGE\tNAME\tAVAILABLE ON")
	for _, i := range images {
		if category != "" && !i.AvailableFor(category) {
			continue
		}
		kinds := strings.Join(i.Kinds, ", ")
		if kinds == "" {
			kinds = "not available right now"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\n", i.ID, i.Label, kinds)
	}
	_ = t.Flush()
}
