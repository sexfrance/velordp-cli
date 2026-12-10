package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/sexfrance/velordp-cli/internal/config"
	"github.com/spf13/cobra"
)

// The API accepts Bearer velo_ followed by these characters (lib/api-auth.ts).
var tokenPattern = regexp.MustCompile(`^velo_[A-Za-z0-9_-]+$`)

func (a *app) loginCmd() *cobra.Command {
	var withToken bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Save an API token for the next commands",
		Long: `Save a VeloRDP API token. It is checked with the API first, then stored in
your config directory, readable by you only:

  Linux    ~/.config/velordp/config.json
  macOS    ~/Library/Application Support/velordp/config.json
  Windows  %AppData%\velordp\config.json

Create a token at ` + TokenURL + `. Pick the scopes you need:
servers:read to list servers, servers:power for start/stop/reboot,
servers:provision for reinstall/delete, servers:credentials to read or reset
root passwords, billing:read for the balance, orders (approved resellers) to
order, extend and upgrade, ssh-keys and webhooks to manage those. Any token
can log in; 'velordp token' shows what yours can do.

$` + EnvToken + ` or --token, when set, are used instead of the saved token.`,
		Example: `  velordp login
  velordp login --with-token < token.txt
  echo "$VELORDP_TOKEN" | velordp login --with-token`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, err := a.readLoginToken(withToken)
			if err != nil {
				return err
			}
			if !tokenPattern.MatchString(token) {
				return fmt.Errorf("that does not look like a VeloRDP API token: tokens start with velo_. Create one at %s", TokenURL)
			}

			apiURL := a.apiURL
			if apiURL == "" {
				apiURL = a.env.Getenv(EnvAPIURL)
			}
			// GET /token answers any valid token, whatever its scopes.
			c := a.newClient(apiURL, token)
			info, err := c.CheckToken(cmd.Context())
			if err != nil {
				var apiErr *api.Error
				if errors.As(err, &apiErr) {
					return fmt.Errorf("the API did not accept this token: %s Nothing was saved", strings.TrimSuffix(apiErr.Message, ".")+".")
				}
				return fmt.Errorf("could not reach the API to check the token, so nothing was saved: %w", err)
			}

			path, err := config.Path(a.env.Getenv)
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			cfg.Token = token
			if a.apiURL != "" {
				cfg.APIURL = a.apiURL
			}
			if err := config.Save(path, cfg); err != nil {
				return err
			}

			if a.json {
				writeJSON(a.env.Out, map[string]any{
					"ok":         true,
					"configPath": path,
					"account":    map[string]any{"id": info.Account.ID, "email": info.Account.Email},
					"token":      map[string]any{"name": info.Token.Name, "scopes": info.Token.Scopes, "expiresAt": info.Token.ExpiresAt},
				})
				return nil
			}
			a.printf("Logged in as %s with the token %q.\n", info.Account.Email, info.Token.Name)
			a.printf("It may use: %s\n", scopesText(info.Token.Scopes))
			if info.Token.ExpiresAt != nil {
				a.printf("It expires on %s.\n", when(*info.Token.ExpiresAt))
			}
			a.printf("Token saved to %s (readable by you only).\n", path)
			a.printf("Try: velordp servers list\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&withToken, "with-token", false, "read the token from standard input")
	return cmd
}

func (a *app) readLoginToken(fromStdin bool) (string, error) {
	if a.token != "" {
		return strings.TrimSpace(a.token), nil
	}
	if fromStdin {
		line, err := bufio.NewReader(a.env.In).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("reading the token from standard input: %w", err)
		}
		return strings.TrimSpace(line), nil
	}
	if a.env.StdinIsTerminal == nil || !a.env.StdinIsTerminal() {
		return "", usagef("no terminal to type the token in. Pipe it in with --with-token, or pass --token")
	}
	fmt.Fprintf(a.env.Err, "Create a token at %s\nPaste your API token (it starts with velo_, input is hidden): ", TokenURL)
	t, err := a.env.ReadSecret()
	fmt.Fprintln(a.env.Err)
	if err != nil {
		return "", fmt.Errorf("reading the token: %w", err)
	}
	return strings.TrimSpace(t), nil
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the saved API token from this computer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.Path(a.env.Getenv)
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			had := cfg.Token != ""
			cfg.Token = ""
			if cfg.APIURL == "" {
				err = config.Remove(path)
			} else {
				err = config.Save(path, cfg)
			}
			if err != nil {
				return err
			}
			if a.json {
				writeJSON(a.env.Out, map[string]any{"ok": true, "removed": had, "configPath": path})
				return nil
			}
			if !had {
				a.printf("No token was saved on this computer.\n")
				return nil
			}
			a.printf("Logged out: the token was removed from %s.\n", path)
			a.printf("The token itself still works until you revoke it at %s\n", TokenURL)
			return nil
		},
	}
}

func (a *app) tokenCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "token",
		Aliases: []string{"whoami"},
		Short:   "Show the token in use: its name, scopes, expiry and account (any token)",
		Long: `Show the token velordp uses: its name, what it may do (its scopes), when it
expires and the account it belongs to (the e-mail address is masked). Every
token can run this, whatever its scopes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			info, err := c.CheckToken(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, info.Raw)
				return nil
			}
			tk := info.Token
			t := newTable(a.env.Out)
			fmt.Fprintf(t, "Token\t%s (%s...)\n", tk.Name, tk.Prefix)
			fmt.Fprintf(t, "Scopes\t%s\n", scopesText(tk.Scopes))
			expires := "never"
			if tk.ExpiresAt != nil {
				expires = when(*tk.ExpiresAt)
			}
			fmt.Fprintf(t, "Expires\t%s\n", expires)
			if tk.CreatedAt != nil {
				fmt.Fprintf(t, "Created\t%s\n", when(*tk.CreatedAt))
			}
			fmt.Fprintf(t, "Account\t%s\n", info.Account.Email)
			fmt.Fprintf(t, "Account id\t%s\n", info.Account.ID)
			if err := t.Flush(); err != nil {
				return err
			}
			a.printf("\nScopes are fixed when a token is created. Need another one? Create a token at %s\n", TokenURL)
			return nil
		},
	}
}

func scopesText(scopes []string) string {
	if len(scopes) == 0 {
		return "none (it can only run 'velordp token')"
	}
	return strings.Join(scopes, ", ")
}

func (a *app) accountCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "account",
		Short: "Show the account the token belongs to, with the full e-mail address (scope account:read)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			acct, err := c.Account(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, acct.Raw)
				return nil
			}
			t := newTable(a.env.Out)
			fmt.Fprintf(t, "Email\t%s\n", acct.Email)
			fmt.Fprintf(t, "Name\t%s\n", orDash(str(acct.Name)))
			fmt.Fprintf(t, "Account id\t%s\n", acct.ID)
			return t.Flush()
		},
	}
}

func (a *app) balanceCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "balance",
		Short: "Show the balance orders, extensions and upgrades are paid from (scope billing:read or orders)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			b, err := c.Balance(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, b.Raw)
				return nil
			}
			a.printf("Balance: %s\n", eur(b.Balance.Cents))
			if b.Balance.Locked {
				a.printf("Spending from it is paused for a payment check, so orders and renewals are refused until it is lifted.\n")
				a.printf("Support can tell you more: %s\n", SupportURL)
			} else {
				a.printf("Top up at %s\n", BillingURL)
			}
			return nil
		},
	}
}
