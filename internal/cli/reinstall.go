package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

// taskPollInterval is how often a running task is checked.
const taskPollInterval = 10 * time.Second

func (a *app) reinstallCmd() *cobra.Command {
	var osID string
	var yes, noWait bool
	var waitFor time.Duration
	cmd := &cobra.Command{
		Use:   "reinstall <server> --os <image>",
		Short: "Erase a server and install a fresh OS image (scope servers:provision)",
		Long: `Rebuild a server from a fresh image. Everything on its disk is erased; it keeps
its IP address. The rebuild takes several minutes: velordp waits for it and
prints the new root login at the end. Ctrl+C stops the waiting, not the
rebuild.

How the new login reaches you:
  - You own the server and the token has the servers:credentials scope:
    velordp follows the rebuild, says every minute that it is still going,
    then reads the new login.
  - Otherwise velordp makes one long call that answers when the rebuild is
    done, with the new login in the answer if you may log in to the server.
Either way the password is also in the control panel, on the server's
Access tab.

--no-wait starts the rebuild and returns at once with its task id. Follow it
with 'velordp servers tasks get <server> <task-id> --wait', then show the
login with 'velordp servers credentials <server>'.

See the images for a server's product line with: velordp catalog images`,
		Example: `  velordp servers reinstall web-01 --os ubuntu-24.04
  velordp servers reinstall web-01 --os debian-13 --yes --json
  velordp servers reinstall web-01 --os debian-13 --yes --no-wait`,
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
			if osID == "" {
				msg := "add --os with the image to install"
				if cat, cerr := c.Catalog(ctx); cerr == nil {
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

			// Follow the task when the login can be read once it is done;
			// otherwise ask the API to answer at the end, login included.
			follow := noWait || a.canReadLogin(ctx, c, s)
			if !follow {
				a.printf("Rebuilding %s. If this is interrupted, the rebuild still finishes and the new password is in the control panel.\n", s.DisplayName())
			}
			res, err := c.Reinstall(ctx, s.ID, api.ReinstallRequest{OS: osID, Wait: !follow})
			if err != nil {
				if api.ErrorCode(err) == "" && ctx.Err() == nil {
					return fmt.Errorf("%w\nThe rebuild may have started. 'velordp servers get %s' shows the new OS once it is done; do not start it again before that", err, s.DisplayName())
				}
				return err
			}

			if res.Finished() {
				// The API waited for the rebuild: the login is in the answer.
				if a.json {
					writeRaw(a.env.Out, res.Raw)
					return nil
				}
				a.printReinstalled(s, osID, res.Status)
				switch {
				case res.Credentials != nil:
					a.printNewLogin(s, *res.Credentials)
				case res.CredentialsHidden:
					a.printf("A new root password was set. You may not see it: the owner can, in the control panel.\n")
				}
				return nil
			}
			if res.Task == nil {
				return fmt.Errorf("the rebuild was accepted, but the answer did not say how to follow it. 'velordp servers get %s' shows the new OS once it is done", s.DisplayName())
			}
			task := *res.Task

			if noWait {
				if a.json {
					writeRaw(a.env.Out, res.Raw)
					return nil
				}
				a.printf("Rebuild started (task %s). It runs on by itself; you can close this window.\n", task.ID)
				a.printf("Follow it with:       velordp servers tasks get %s %s --wait\n", s.DisplayName(), task.ID)
				a.printf("Then show the login:  velordp servers credentials %s\n", s.DisplayName())
				return nil
			}

			a.printf("Rebuild started (task %s). Waiting for it (up to %s); Ctrl+C stops the waiting, not the rebuild.\n", task.ID, durationText(waitFor))
			done, err := a.followTask(ctx, c, s, task, waitFor)
			if err != nil {
				return err
			}
			if done.Task.Status == api.TaskFailed {
				return taskFailed(s, done.Task)
			}

			// The server's state now: active, or pending when our team
			// finishes the rebuild by hand.
			status := ""
			if d, err := c.GetServer(ctx, s.ID); err == nil {
				s, status = d.Server, d.Server.Status
			}
			if !a.json {
				a.printReinstalled(s, osID, status)
			}
			var login *api.CredentialsResult
			var loginErr error
			if status != "pending" {
				login, loginErr = a.readLogin(ctx, c, s)
			}

			if a.json {
				out := map[string]any{"ok": true, "task": rawField(done.Raw, "task")}
				if status != "" {
					out["status"] = status
				}
				if login != nil {
					out["credentials"] = login.Credentials
					if login.Pending {
						out["credentialsPending"] = true
					}
				}
				writeJSON(a.env.Out, out)
				return nil
			}
			switch {
			case login != nil:
				a.printNewLogin(s, login.Credentials)
				if login.Pending {
					a.printf("It is still being set on the server. If it does not work yet, wait a minute and try again.\n")
				}
			case loginErr != nil:
				a.printf("The new root password cannot be shown here: %s\n", errMessage(loginErr))
				a.printf("It is in the control panel, on the server's Access tab.\n")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&osID, "os", "", "image id, such as ubuntu-24.04 (see velordp catalog images)")
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	f.BoolVar(&noWait, "no-wait", false, "start the rebuild and return at once with its task id")
	f.DurationVar(&waitFor, "wait-timeout", 20*time.Minute, "how long to follow the rebuild (it carries on if this runs out)")
	_ = cmd.RegisterFlagCompletionFunc("os", a.completeCatalog(imageIDs))
	return cmd
}

// canReadLogin reports whether the new login can be read after a rebuild:
// GET /servers/{id}/credentials is for the owner, with a token that has the
// servers:credentials scope. When the token cannot be checked, it says no,
// so the login comes back in the reinstall answer instead.
func (a *app) canReadLogin(ctx context.Context, c *api.Client, s api.Server) bool {
	if s.Access != "owner" {
		return false
	}
	info, err := c.CheckToken(ctx)
	return err == nil && info.HasScope("servers:credentials")
}

func (a *app) printReinstalled(s api.Server, osID, status string) {
	switch status {
	case "pending":
		a.printf("The rebuild was handed to our team to finish. You get an email when it is ready.\n")
	case "suspended":
		a.printf("Rebuilt, but the server is suspended because its paid period ended. Extend it to start it again: velordp servers extend %s\n", s.DisplayName())
	default:
		a.printf("Done: %s now runs %s.\n", s.DisplayName(), osID)
	}
}

// followTask checks a task every taskPollInterval until it is over, saying
// once a minute that it still runs. It gives up waiting (the task runs on)
// after limit.
func (a *app) followTask(ctx context.Context, c *api.Client, s api.Server, task api.Task, limit time.Duration) (*api.TaskEnvelope, error) {
	start := time.Now()
	var slept, lastNote time.Duration
	for {
		env, err := c.GetTask(ctx, s.ID, task.ID)
		if err != nil {
			return nil, err
		}
		if env.Task.Done() {
			return env, nil
		}
		elapsed := max(slept, time.Since(start))
		if elapsed-lastNote >= time.Minute {
			a.printf("  still running (%s so far)\n", durationText(elapsed.Truncate(time.Minute)))
			lastNote = elapsed
		}
		if elapsed >= limit {
			return nil, fmt.Errorf("the %s of %s is still running after %s. Nothing is lost: it carries on by itself. Follow it with: velordp servers tasks get %s %s --wait",
				kindText(env.Task.Kind), s.DisplayName(), durationText(limit), s.DisplayName(), task.ID)
		}
		d := pollDelay(env.RateLimit, taskPollInterval)
		if err := a.sleep(ctx, d); err != nil {
			return nil, err
		}
		slept += d
	}
}

// pollDelay is the pause before the next check: base, or longer when the
// token's per-minute budget is used up (RateLimit-Remaining 0).
func pollDelay(rl *api.RateLimit, base time.Duration) time.Duration {
	if rl != nil && rl.Remaining == 0 && rl.Reset > base {
		return rl.Reset
	}
	return base
}

func taskFailed(s api.Server, t api.Task) error {
	reason := "no reason was given"
	if t.Error != nil && strings.TrimSpace(*t.Error) != "" {
		reason = strings.TrimSuffix(strings.TrimSpace(*t.Error), ".")
	}
	return fmt.Errorf("the %s of %s did not finish: %s. Support can look into it with you: %s", kindText(t.Kind), s.DisplayName(), reason, SupportURL)
}

// kindText names a task kind in plain words: "rebuild", "password reset".
func kindText(kind string) string {
	switch kind {
	case "reinstall":
		return "rebuild"
	case "":
		return "task"
	}
	return strings.ReplaceAll(kind, "_", " ")
}

// errMessage is the API's plain-English message, or the error text.
func errMessage(err error) string {
	var apiErr *api.Error
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		return apiErr.Message
	}
	return err.Error()
}

// rawField is one field of a JSON object exactly as sent, or null.
func rawField(raw json.RawMessage, key string) json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj[key] == nil {
		return json.RawMessage("null")
	}
	return obj[key]
}

func (a *app) tasksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "tasks",
		Aliases: []string{"task"},
		Short:   "Follow what is being done to a server, such as a rebuild (scope servers:read)",
	}
	cmd.AddCommand(a.taskGetCmd())
	return cmd
}

func (a *app) taskGetCmd() *cobra.Command {
	var wait bool
	var waitFor time.Duration
	cmd := &cobra.Command{
		Use:   "get <server> <task-id>",
		Short: "Show one task of a server, such as a rebuild started with --no-wait (scope servers:read)",
		Long: `Show a task: something done to a server, as its Activity in the control panel
shows it. pending means it is still running, ok that it finished, failed that
it did not (the reason is shown). Add --wait to wait until it is over; the
command then exits with code 1 if the task failed.`,
		Example: `  velordp servers tasks get web-01 0d9c8b7a-6f5e-4d3c-2b1a-0f9e8d7c6b5a
  velordp servers tasks get web-01 0d9c8b7a-6f5e-4d3c-2b1a-0f9e8d7c6b5a --wait`,
		Args:              cobra.ExactArgs(2),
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
			var env *api.TaskEnvelope
			if wait {
				a.printf("Waiting for task %s on %s (up to %s; Ctrl+C stops the waiting, not the task)...\n", args[1], s.DisplayName(), durationText(waitFor))
				env, err = a.followTask(ctx, c, s, api.Task{ID: args[1]}, waitFor)
			} else {
				env, err = c.GetTask(ctx, s.ID, args[1])
			}
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, env.Raw)
			} else {
				printTask(a, env.Task)
				if env.Task.Kind == "reinstall" && env.Task.Status == api.TaskOK {
					a.printf("\nShow the new login with: velordp servers credentials %s\n", s.DisplayName())
				}
			}
			if wait && env.Task.Status == api.TaskFailed {
				return &ExitError{Code: ExitFailure}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until the task is over")
	cmd.Flags().DurationVar(&waitFor, "wait-timeout", 20*time.Minute, "how long --wait waits")
	return cmd
}

func printTask(a *app, t api.Task) {
	tw := newTable(a.env.Out)
	fmt.Fprintf(tw, "Task\t%s\n", t.ID)
	fmt.Fprintf(tw, "Kind\t%s\n", orDash(t.Kind))
	status := t.Status
	switch t.Status {
	case api.TaskPending:
		status += " (still running)"
	case api.TaskOK:
		status += " (finished)"
	case api.TaskFailed:
		status += " (did not finish)"
	}
	fmt.Fprintf(tw, "Status\t%s\n", status)
	if t.CreatedAt != nil {
		fmt.Fprintf(tw, "Started\t%s\n", when(*t.CreatedAt))
	}
	if t.FinishedAt != nil {
		fmt.Fprintf(tw, "Finished\t%s\n", when(*t.FinishedAt))
	}
	if t.Error != nil && *t.Error != "" {
		fmt.Fprintf(tw, "Reason\t%s\n", *t.Error)
	}
	_ = tw.Flush()
}
