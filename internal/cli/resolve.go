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

// resolveServer turns what a person typed into a server: a full id, a name,
// an IPv4, a client label or the start of an id (4 characters or more).
// Servers shared with you are found too.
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
	list, err := c.AllServers(ctx, api.ListServersOptions{IncludeShared: true})
	if err != nil {
		return api.Server{}, err
	}
	return matchServer(list.Servers, ref)
}

// matchRank orders the servers one rule matches: your live servers first,
// then live servers shared with you, then deleted or terminated ones.
func matchRank(s api.Server) int {
	rank := 0
	if s.Gone() {
		rank += 2
	}
	if s.Shared() {
		rank++
	}
	return rank
}

// matchServer picks the server ref names. The first rule that matches wins;
// within it, your own live servers win over shared ones, and live servers
// over deleted or terminated ones with the same name.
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
		var found []api.Server
		best := -1
		for _, s := range servers {
			if !rule(s) {
				continue
			}
			switch r := matchRank(s); {
			case best < 0 || r < best:
				best, found = r, []api.Server{s}
			case r == best:
				found = append(found, s)
			}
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
	return api.Server{}, fmt.Errorf("no server matches %q. Run 'velordp servers list --shared' to see yours and the ones shared with you", ref)
}

// matchByIDOrName picks the item ref names: its exact id, or its name (case
// ignored). what names the kind of item in messages ("SSH key").
func matchByIDOrName[T any](items []T, ref, what string, id, name func(T) string) (T, error) {
	var zero T
	for _, it := range items {
		if id(it) == ref {
			return it, nil
		}
	}
	var found []T
	for _, it := range items {
		if name(it) != "" && strings.EqualFold(name(it), ref) {
			found = append(found, it)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return zero, fmt.Errorf("no %s has the id or name %q", what, ref)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches %d of your %ss. Use the id of the one you mean:", ref, len(found), what)
	for _, it := range found {
		fmt.Fprintf(&b, "\n  %s  %s", id(it), name(it))
	}
	return zero, usageError{b.String()}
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
	list, err := c.AllServers(cmd.Context(), api.ListServersOptions{IncludeShared: true})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, s := range list.Servers {
		if s.Gone() {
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
