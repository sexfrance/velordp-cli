package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

func (a *app) sshCmd() *cobra.Command {
	var user string
	var printOnly bool
	cmd := &cobra.Command{
		Use:   "ssh [flags] <server> [ssh arguments or remote command]",
		Short: "Open an SSH session to a server with the right address and port",
		Long: `Open an SSH session to a server. velordp looks up its address and the port
that reaches SSH: 22 on servers with their own IPv4, the forwarded port on
shared-IPv4 LXC containers. Everything after <server> goes to ssh as it is.

Flags for velordp go before <server>. Needs the ssh client (OpenSSH; it ships
with Linux, macOS and Windows 10 and later).`,
		Example: `  velordp ssh web-01
  velordp ssh web-01 uptime
  velordp ssh -l deploy web-01 -i ~/.ssh/deploy_ed25519
  velordp ssh web-01 -L 8080:localhost:80
  velordp ssh --print web-01`,
		Args:              cobra.MinimumNArgs(1),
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
			sshArgs, err := sshArguments(s, user, args[1:])
			if err != nil {
				return err
			}
			if printOnly {
				if a.json {
					writeJSON(a.env.Out, map[string]any{"host": str(s.IP), "port": s.SSHPort(), "user": user, "command": append([]string{"ssh"}, sshArgs...)})
					return nil
				}
				fmt.Fprintln(a.env.Out, "ssh "+shellJoin(sshArgs))
				return nil
			}
			if s.Status != "active" {
				fmt.Fprintf(a.env.Err, "Note: %s is %s, so it may not answer.\n", s.DisplayName(), s.Status)
			}
			path, err := a.env.LookPath("ssh")
			if err != nil {
				return fmt.Errorf("the ssh client was not found. Install OpenSSH, or connect with your own client to %s port %d as %s", str(s.IP), s.SSHPort(), user)
			}
			return a.env.RunSSH(path, sshArgs)
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVarP(&user, "user", "l", api.GuestUsername, "user to log in as")
	cmd.Flags().BoolVar(&printOnly, "print", false, "print the ssh command instead of running it")
	return cmd
}

// sshArguments builds the ssh arguments for s: -p PORT (when not 22),
// user@ip, then whatever the person added.
func sshArguments(s api.Server, user string, extra []string) ([]string, error) {
	if s.Type == "ipfwd" {
		return nil, fmt.Errorf("%s is an IP Forwarding address (a WireGuard tunnel), not a server, so there is nothing to SSH into", s.DisplayName())
	}
	if s.IP == nil || *s.IP == "" {
		return nil, fmt.Errorf("%s has no address yet (it is %s). Try again once it is active", s.DisplayName(), s.Status)
	}
	if user == "" {
		user = api.GuestUsername
	}
	var args []string
	if s.SSHPort() != api.DefaultSSHPort {
		args = append(args, "-p", strconv.Itoa(s.SSHPort()))
	}
	args = append(args, user+"@"+*s.IP)
	return append(args, extra...), nil
}

// shellJoin quotes arguments for display.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`;&|<>(){}*?!#~") {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}
