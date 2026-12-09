//go:build windows

package cli

import (
	"errors"
	"os"
	"os/exec"
)

// runSSH runs ssh (the OpenSSH client that ships with Windows 10 and later)
// attached to this console and passes its exit code on.
func runSSH(path string, args []string) error {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Code: exitErr.ExitCode()}
	}
	return err
}
