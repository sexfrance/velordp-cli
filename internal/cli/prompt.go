package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

// confirm asks a yes/no question on the terminal. --yes answers it in
// advance. Without a terminal and without --yes it refuses, so a script never
// hangs on a prompt and never moves money by accident.
func (a *app) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if a.env.StdinIsTerminal == nil || !a.env.StdinIsTerminal() {
		fmt.Fprintln(a.env.Err, "Nothing was changed: there is no terminal to confirm in. Add --yes to go ahead in scripts.")
		return &ExitError{Code: ExitCancelled}
	}
	fmt.Fprintf(a.env.Err, "%s [y/N] ", question)
	line, err := bufio.NewReader(a.env.In).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(a.env.Err)
		return errCancelled
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return errCancelled
}

func stdinIsTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

func readSecret() (string, error) {
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	return string(b), err
}

func lookPath(name string) (string, error) { return exec.LookPath(name) }
