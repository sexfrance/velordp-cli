// Package cli is the velordp command line: cobra commands on top of
// internal/api. Everything a command touches outside the process (stdin,
// stdout, environment, ssh, clock) comes through Env, so tests can run every
// command against an httptest server.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/sexfrance/velordp-cli/internal/config"
	"github.com/spf13/cobra"
)

// Links shown in messages.
const (
	TokenURL   = "https://velordp.cloud/settings?tab=api"
	BillingURL = "https://velordp.cloud/dashboard/billing"
	DocsURL    = "https://velordp.cloud/docs/api"
	SupportURL = "https://velordp.cloud/dashboard/support"
)

// Environment variables.
const (
	EnvToken  = "VELORDP_TOKEN"
	EnvAPIURL = "VELORDP_API_URL"
)

// Build information, set by main from -ldflags.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// Env is everything a command uses from outside the process.
type Env struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer

	Getenv func(string) string
	// StdinIsTerminal reports whether prompts can be answered.
	StdinIsTerminal func() bool
	// ReadSecret reads one line from the terminal without echo.
	ReadSecret func() (string, error)
	// RunSSH runs (or execs into) ssh with the given arguments.
	RunSSH   func(path string, args []string) error
	LookPath func(string) (string, error)
	Sleep    func(ctx context.Context, d time.Duration) error
	// ConfigureClient lets tests adjust the API client (no waits, etc.).
	ConfigureClient func(*api.Client)

	Build BuildInfo
}

// ExitError carries a process exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// errCancelled: the person answered no (or there was nobody to ask).
var errCancelled = errors.New("cancelled")

// Exit codes.
const (
	ExitOK        = 0
	ExitFailure   = 1
	ExitUsage     = 2
	ExitCancelled = 3
	// ExitTryLater: nothing was changed and the same command can simply be
	// run again later (the server is busy or still being set up, or a rate
	// limit is reached).
	ExitTryLater = 4
)

// tryLaterCodes are the API errors that pass with time.
var tryLaterCodes = []string{"still_provisioning", "task_running", "rate_limited", "idempotency_in_progress"}

type app struct {
	env    *Env
	json   bool
	token  string
	apiURL string
}

// NewRootCmd builds the command tree.
func NewRootCmd(env *Env) *cobra.Command {
	a := &app{env: env}
	root := &cobra.Command{
		Use:   "velordp",
		Short: "Manage VeloRDP servers from your terminal",
		Long: `velordp manages your VeloRDP Linux servers (LXC containers, KVM VPS and VDS
in Amsterdam) from the terminal: list, start, stop, reboot, reinstall, extend,
upgrade and label servers, read or reset their root password, order new ones
paid from your balance, manage your SSH keys and webhooks, read the catalogue
and your balance, and SSH in with the right address and port.

Start with:  velordp login
Docs:        ` + DocsURL,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       env.Build.Version,
	}
	root.SetIn(env.In)
	root.SetOut(env.Out)
	root.SetErr(env.Err)
	root.SetVersionTemplate("velordp {{.Version}}\n")

	pf := root.PersistentFlags()
	pf.BoolVar(&a.json, "json", false, "print the API's JSON answer instead of text")
	pf.StringVar(&a.token, "token", "", "API token to use (default: $"+EnvToken+", then the one saved by login)")
	pf.StringVar(&a.apiURL, "api-url", "", "API address (default: $"+EnvAPIURL+", then "+api.DefaultBaseURL+")")
	_ = pf.MarkHidden("api-url")

	root.AddCommand(
		a.loginCmd(),
		a.logoutCmd(),
		a.tokenCmd(),
		a.accountCmd(),
		a.serversCmd(),
		a.ordersCmd(),
		a.catalogCmd(),
		a.balanceCmd(),
		a.sshCmd(),
		a.sshKeysCmd(),
		a.webhooksCmd(),
		a.versionCmd(),
	)
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, env *Env, args []string) int {
	root := NewRootCmd(env)
	root.SetArgs(args)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return ExitOK
	}
	a := &app{env: env}
	if f := root.PersistentFlags().Lookup("json"); f != nil && f.Value.String() == "true" {
		a.json = true
	}
	return a.report(cmd, err)
}

// report prints err the way a person (or --json script) can act on it.
func (a *app) report(cmd *cobra.Command, err error) int {
	var exit *ExitError
	if errors.As(err, &exit) && exit.Err == nil {
		return exit.Code
	}
	if errors.Is(err, errCancelled) {
		fmt.Fprintln(a.env.Err, "Nothing was changed.")
		return ExitCancelled
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(a.env.Err, "Stopped.")
		return 130
	}

	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		if a.json {
			writeJSON(a.env.Err, map[string]any{"error": map[string]any{"code": apiErr.Code, "message": apiErr.Message, "status": apiErr.Status}})
		} else {
			fmt.Fprintf(a.env.Err, "Error: %s\n", apiErr.Message)
			var h *hintedError
			if errors.As(err, &h) {
				fmt.Fprintln(a.env.Err, h.hint)
			} else if hint := hintFor(apiErr); hint != "" {
				fmt.Fprintln(a.env.Err, hint)
			}
		}
		if contains(tryLaterCodes, apiErr.Code) {
			return ExitTryLater
		}
		return ExitFailure
	}

	if isUsageError(err) {
		fmt.Fprintf(a.env.Err, "Error: %s\n", err)
		if cmd != nil {
			fmt.Fprintf(a.env.Err, "Run '%s --help' for usage.\n", cmd.CommandPath())
		}
		return ExitUsage
	}
	if a.json {
		writeJSON(a.env.Err, map[string]any{"error": map[string]any{"code": "cli_error", "message": err.Error()}})
	} else {
		fmt.Fprintf(a.env.Err, "Error: %s\n", err)
	}
	if exit != nil {
		return exit.Code
	}
	return ExitFailure
}

func isUsageError(err error) bool {
	msg := err.Error()
	for _, p := range []string{"unknown command", "unknown flag", "unknown shorthand flag", "accepts ", "requires at least", "required flag", "invalid argument", "flag needs an argument"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	var u usageError
	return errors.As(err, &u)
}

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

// hintFor adds the next step for the errors people can fix themselves.
func hintFor(e *api.Error) string {
	switch e.Code {
	case "unauthorized", "invalid_token", "token_expired":
		return "Create a token at " + TokenURL + " and run: velordp login"
	case "insufficient_scope":
		return "Scopes cannot be added to a token. Create one that includes it at " + TokenURL + ", then run: velordp login"
	case "insufficient_balance":
		return "Top up at " + BillingURL + ", then run the same command again."
	case "rate_limited":
		if e.RetryAfter > 0 {
			return fmt.Sprintf("Nothing was changed. Try again in %s.", durationText(e.RetryAfter))
		}
		return "Nothing was changed. Try again in a minute."
	case "subscription_shared":
		return "Billing: " + BillingURL + "\nSupport: " + SupportURL
	case "balance_locked":
		return "Support can tell you more: " + SupportURL
	case "price_changed":
		return "Run the same command again to see the new price."
	case "internal_error", "provider_error", "unavailable", "credentials_unavailable":
		return "If it keeps happening, support can look into it: " + SupportURL
	}
	return ""
}

// hintedError is an API error with a next step only the command knows,
// such as a command to run with the server's name in it.
type hintedError struct {
	err  error
	hint string
}

func (h *hintedError) Error() string { return h.err.Error() }
func (h *hintedError) Unwrap() error { return h.err }

// withHint attaches hint to err when err is an API error with one of codes.
func withHint(err error, hint string, codes ...string) error {
	if err == nil || !contains(codes, api.ErrorCode(err)) {
		return err
	}
	return &hintedError{err: err, hint: hint}
}

// client builds the API client from flags, environment and saved config.
func (a *app) client() (*api.Client, error) {
	token := a.token
	if token == "" {
		token = a.env.Getenv(EnvToken)
	}
	apiURL := a.apiURL
	if apiURL == "" {
		apiURL = a.env.Getenv(EnvAPIURL)
	}
	if token == "" || apiURL == "" {
		path, err := config.Path(a.env.Getenv)
		if err != nil {
			return nil, err
		}
		cfg, err := config.Load(path)
		if err != nil {
			return nil, err
		}
		if token == "" {
			token = cfg.Token
		}
		if apiURL == "" {
			apiURL = cfg.APIURL
		}
	}
	if token == "" {
		return nil, fmt.Errorf("you are not logged in yet. Create a token at %s, then run: velordp login", TokenURL)
	}
	return a.newClient(apiURL, token), nil
}

func (a *app) newClient(apiURL, token string) *api.Client {
	c := api.New(apiURL, token, fmt.Sprintf("velordp-cli/%s (%s/%s; +https://github.com/sexfrance/velordp-cli)", a.env.Build.Version, runtime.GOOS, runtime.GOARCH))
	if a.env.ConfigureClient != nil {
		a.env.ConfigureClient(c)
	}
	return c
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the velordp version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b := a.env.Build
			if a.json {
				writeJSON(a.env.Out, map[string]string{"version": b.Version, "commit": b.Commit, "date": b.Date, "os": runtime.GOOS, "arch": runtime.GOARCH})
				return nil
			}
			fmt.Fprintf(a.env.Out, "velordp %s (commit %s, built %s, %s/%s)\n", b.Version, b.Commit, b.Date, runtime.GOOS, runtime.GOARCH)
			return nil
		},
	}
}

// DefaultEnv is the real process environment.
func DefaultEnv(build BuildInfo) *Env {
	return &Env{
		In:              os.Stdin,
		Out:             os.Stdout,
		Err:             os.Stderr,
		Getenv:          os.Getenv,
		StdinIsTerminal: stdinIsTerminal,
		ReadSecret:      readSecret,
		RunSSH:          runSSH,
		LookPath:        lookPath,
		Sleep:           nil,
		Build:           build,
	}
}
