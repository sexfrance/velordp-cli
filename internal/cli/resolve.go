package cli

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var idPrefixPattern = regexp.MustCompile(`^[0-9a-fA-F-]{4,}$`)

// resolveServer turns what a person typed into a server: a full id (also
// for servers shared with you), or for your own servers a name, an IPv4,
// a client label or the start of an id (4 characters or more).
func (a *app) resolveServer(ctx context.Context, c *api.Client, ref string) (api.Server, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return api.Server{}, usagef("name the server: its name, id, IPv4 or client label")
	}
	if uuidPattern.MatchString(ref) {
		d, err := c.GetServer(ctx, ref)
		if err != nil {
			return api.Server{}, err
		}
		return d.Server, nil
	}
	list, err := c.ListServers(ctx, api.ListServersOptions{})
	if err != nil {
		return api.Server{}, err
	}
	return matchServer(list.Servers, ref)
}

// matchServer picks the server ref names. Live servers are preferred over
// terminated ones with the same name; the first rule that matches wins.
func matchServer(servers []api.Server, ref string) (api.Server, error) {
	lower := strings.ToLower(ref)
	rules := []func(api.Server) bool{
		func(s api.Server) bool { return strings.EqualFold(s.ID, ref) },
		func(s api.Server) bool { return strings.EqualFold(str(s.Name), ref) },
		func(s api.Server) bool { return str(s.IP) == ref },
		func(s api.Server) bool { return s.ClientLabel != nil && strings.EqualFold(*s.ClientLabel, ref) },
		func(s api.Server) bool {
			return idPrefixPattern.MatchString(ref) && strings.HasPrefix(strings.ToLower(s.ID), lower)
		},
	}
	for _, rule := range rules {
		var live, gone []api.Server
		for _, s := range servers {
			if !rule(s) {
				continue
			}
			if s.Status == "terminated" {
				gone = append(gone, s)
			} else {
				live = append(live, s)
			}
		}
		found := live
		if len(found) == 0 {
			found = gone
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		default:
			var b strings.Builder
			fmt.Fprintf(&b, "%q matches %d servers. Use the id of the one you mean:", ref, len(found))
			for _, s := range found {
				fmt.Fprintf(&b, "\n  %s  %s  %s  %s", s.ID, s.DisplayName(), orDash(str(s.IP)), s.Status)
			}
			return api.Server{}, usageError{b.String()}
		}
	}
	return api.Server{}, fmt.Errorf("no server matches %q. Run 'velordp servers list' to see yours (a server shared with you needs its full id)", ref)
}

// completeServers offers server names for shell completion. It stays quiet
// on any error: a TAB press must never print an error.
func (a *app) completeServers(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	c, err := a.client()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	list, err := c.ListServers(cmd.Context(), api.ListServersOptions{})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, s := range list.Servers {
		if s.Status == "terminated" {
			continue
		}
		desc := strings.TrimSpace(fmt.Sprintf("%s %s %s", s.PlanID(), s.Status, str(s.IP)))
		out = append(out, s.DisplayName()+"\t"+desc)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func (a *app) completeCatalog(pick func(*api.Catalog) []string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		c, err := a.client()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		cat, err := c.Catalog(cmd.Context())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return pick(cat), cobra.ShellCompDirectiveNoFileComp
	}
}

func planIDs(cat *api.Catalog) []string {
	out := make([]string, 0, len(cat.Plans))
	for _, p := range cat.Plans {
		out = append(out, fmt.Sprintf("%s\t%s %s, %.2f EUR/month", p.ID, p.Category, p.Name, p.Price))
	}
	return out
}

func imageIDs(cat *api.Catalog) []string {
	out := make([]string, 0, len(cat.Images))
	for _, i := range cat.Images {
		out = append(out, i.ID+"\t"+i.Label)
	}
	return out
}
