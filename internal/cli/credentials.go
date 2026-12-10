package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

// How long velordp waits for a container's password to reach it.
const (
	loginPollInterval = 5 * time.Second
	loginPollTries    = 12
)

func (a *app) credentialsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "credentials <server>",
		Aliases: []string{"password"},
		Short:   "Show the root login of a server you own (scope servers:credentials)",
		Long: `Show the root login of a server you own (Administrator on Windows RDP), as the
control panel shows it on the Access tab. Each read is noted in the server's
Activity log.

Just after a rebuild or a password reset, a container's password can take a
few seconds to reach it; velordp waits for that (up to a minute).

Only the owner can read the password through the API. If a server is shared
with you with the Console / SSH permission, you see it in the control panel.`,
		Example: `  velordp servers credentials web-01
  velordp servers credentials web-01 --json | jq -r .credentials.password`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(ctx, c, args[0])
			if err != nil {
				return err
			}
			login, err := a.readLogin(ctx, c, s)
			if err != nil {
				return withHint(err, "Set a new one (your files are not touched): velordp servers password-reset "+s.DisplayName(), "no_credentials", "credentials_unavailable")
			}
			if a.json {
				writeRaw(a.env.Out, login.Raw)
				return nil
			}
			a.printLogin(s, login.Credentials)
			if login.Pending {
				a.printf("It is still being set on the server. If it does not work yet, wait a minute and try again.\n")
			}
			return nil
		},
	}
}

// readLogin reads the stored login, waiting while a container's password is
// still on its way to it.
func (a *app) readLogin(ctx context.Context, c *api.Client, s api.Server) (*api.CredentialsResult, error) {
	for try := 1; ; try++ {
		res, err := c.Credentials(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		if !res.Pending || try >= loginPollTries {
			return res, nil
		}
		if try == 1 {
			a.printf("The password is still on its way to %s; waiting a moment...\n", s.DisplayName())
		}
		if err := a.sleep(ctx, loginPollInterval); err != nil {
			return nil, err
		}
	}
}

func (a *app) printLogin(s api.Server, cr api.Credentials) {
	a.printf("  user:     %s\n  password: %s\n", cr.Username, cr.Password)
	switch {
	case s.WindowsRDP():
		if s.IP != nil && *s.IP != "" {
			a.printf("  connect:  Remote Desktop (RDP) to %s\n", *s.IP)
		}
	default:
		if cmdText := sshCommandText(s, cr.Username); cmdText != "" {
			a.printf("  connect:  %s\n", cmdText)
		}
	}
}

// printNewLogin shows a login that was just set.
func (a *app) printNewLogin(s api.Server, cr api.Credentials) {
	a.printf("\nNew login (also in the control panel, on the server's Access tab):\n")
	a.printLogin(s, cr)
}

func (a *app) passwordResetCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "password-reset <server>",
		Aliases: []string{"reset-password"},
		Short:   "Set a new root password on a server (scope servers:credentials)",
		Long: `Set a new root password (Administrator on Windows RDP) on a running server,
like Reset root password in the control panel. Files, programs and settings
are not touched. The old password stops working.

The server must be active and switched on. The new password is printed if
you may log in to the server (you own it, or it is shared with you with the
Console / SSH permission); otherwise the owner sees it in the control panel.
A container can take a minute or so to get it; velordp says when that is
the case.`,
		Example: `  velordp servers password-reset web-01
  velordp servers password-reset web-01 --yes --json`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServers,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := a.client()
			if err != nil {
				return err
			}
			s, err := a.resolveServer(ctx, c, args[0])
			if err != nil {
				return err
			}
			a.printf("Set a new root password on %s (%s). Files, programs and settings are not touched; the current password stops working.\n", s.DisplayName(), orDash(str(s.IP)))
			if err := a.confirm(yes, "Reset the root password of "+s.DisplayName()+"?"); err != nil {
				return err
			}
			res, err := c.ResetPassword(ctx, s.ID)
			if err != nil {
				if api.ErrorCode(err) == "" && ctx.Err() == nil {
					return fmt.Errorf("%w\nIt is not known whether a new password was set; your files are not touched. Wait a minute and run it again: the newest password is the one that counts", err)
				}
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			switch {
			case res.Password != "":
				a.printNewLogin(s, api.Credentials{Username: res.Username, Password: res.Password})
			case res.PasswordHidden:
				a.printf("A new password was set. You may not see it: the owner can, in the control panel.\n")
			}
			if res.Pending {
				a.printf("The server's host sets it within a minute or so. The owner can check with: velordp servers credentials %s\n", s.DisplayName())
			} else {
				a.printf("It is in place now.\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}
