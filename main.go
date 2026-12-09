// Command velordp manages VeloRDP servers from the terminal.
//
// Install: https://github.com/sexfrance/velordp-cli#install
// API docs: https://velordp.cloud/docs/api
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/sexfrance/velordp-cli/internal/cli"
)

// Set by goreleaser through -ldflags.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Execute(ctx, cli.DefaultEnv(cli.BuildInfo{Version: version, Commit: commit, Date: date}), os.Args[1:])
	stop()
	os.Exit(code)
}
