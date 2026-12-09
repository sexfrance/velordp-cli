//go:build !windows

package cli

import (
	"os"
	"syscall"
)

// runSSH replaces this process with ssh, so the terminal, signals and the
// exit code all belong to ssh.
func runSSH(path string, args []string) error {
	return syscall.Exec(path, append([]string{"ssh"}, args...), os.Environ())
}
