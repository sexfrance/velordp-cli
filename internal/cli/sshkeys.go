package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sexfrance/velordp-cli/internal/api"
	"github.com/spf13/cobra"
)

// defaultPublicKeys are tried, in this order, when ssh-keys add gets no key.
var defaultPublicKeys = []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"}

func (a *app) sshKeysCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "ssh-keys",
		Aliases: []string{"ssh-key", "keys"},
		Short:   "List, add and delete the SSH keys saved on your account",
		Long: `The SSH public keys saved on your account, the ones saved in the dashboard
included. Give their ids to 'velordp orders create --ssh-key-id' to install
them on new servers.`,
	}
	cmd.AddCommand(a.sshKeysListCmd(), a.sshKeysAddCmd(), a.sshKeysDeleteCmd())
	return cmd
}

func (a *app) sshKeysListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your saved SSH keys (scope ssh-keys or orders)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			list, err := c.ListSSHKeys(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, list.Raw)
				return nil
			}
			if len(list.Keys) == 0 {
				a.printf("No SSH keys saved yet. Add yours with: velordp ssh-keys add\n")
				return nil
			}
			t := newTable(a.env.Out)
			fmt.Fprintln(t, "ID\tNAME\tTYPE\tFINGERPRINT\tADDED")
			for _, k := range list.Keys {
				kind := k.Type
				if k.Bits != nil {
					kind += fmt.Sprintf(" (%d)", *k.Bits)
				}
				fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", k.ID, k.Name, kind, k.Fingerprint, orDash(day(&k.CreatedAt)))
			}
			if err := t.Flush(); err != nil {
				return err
			}
			a.printf("\nInstall a key on new servers with: velordp orders create ... --ssh-key-id <id>\n")
			return nil
		},
	}
}

func (a *app) sshKeysAddCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "add [<file.pub> | <key> | -]",
		Short: "Save an SSH public key on your account (scope ssh-keys)",
		Long: `Save an SSH public key, with the same checks as the dashboard. Give its .pub
file, the key itself, or - to read it from standard input. Without an
argument velordp takes your own key: the first of ~/.ssh/id_ed25519.pub,
id_ecdsa.pub and id_rsa.pub that exists.

Ed25519, RSA (2048 to 16384 bits), ECDSA and security keys are accepted, and
the format PuTTYgen saves. Only a public key is ever sent: velordp refuses a
private key before anything leaves your computer.`,
		Example: `  velordp ssh-keys add
  velordp ssh-keys add ~/.ssh/id_ed25519.pub --name laptop
  cat deploy.pub | velordp ssh-keys add - --name deploy`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, from, err := a.readPublicKey(args)
			if err != nil {
				return err
			}
			if strings.Contains(key, "PRIVATE KEY") {
				return fmt.Errorf("%s holds a private key, so nothing was sent: keep it secret. Add the public key instead, the .pub file next to it (for example id_ed25519.pub)", from)
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			req := api.SSHKeyRequest{PublicKey: key}
			if cmd.Flags().Changed("name") {
				req.Name = &name
			}
			res, err := c.CreateSSHKey(cmd.Context(), req)
			if err != nil {
				return withHint(err, "See your saved keys with: velordp ssh-keys list", "already_exists", "limit_reached")
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			k := res.Key
			a.printf("Saved %q from %s (%s, %s).\n", k.Name, from, k.Type, k.Fingerprint)
			a.printf("Install it on new servers with: velordp orders create ... --ssh-key-id %s\n", k.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "your name for it (default: the key's comment, such as you@laptop)")
	return cmd
}

// readPublicKey gets the key to add and says where it came from.
func (a *app) readPublicKey(args []string) (key, from string, err error) {
	if len(args) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", usagef("give the .pub file of the key to add")
		}
		for _, n := range defaultPublicKeys {
			path := filepath.Join(home, ".ssh", n)
			if b, err := os.ReadFile(path); err == nil {
				return strings.TrimSpace(string(b)), path, nil
			}
		}
		return "", "", usagef("no key was found in %s. Give the .pub file of the key to add, or make one with: ssh-keygen -t ed25519", filepath.Join(home, ".ssh"))
	}
	arg := strings.TrimSpace(args[0])
	switch {
	case arg == "-":
		b, err := io.ReadAll(io.LimitReader(a.env.In, 64<<10))
		if err != nil {
			return "", "", fmt.Errorf("reading the key from standard input: %w", err)
		}
		return strings.TrimSpace(string(b)), "standard input", nil
	case strings.ContainsAny(arg, " \t") &&
		(strings.HasPrefix(arg, "ssh-") || strings.HasPrefix(arg, "ecdsa-") || strings.HasPrefix(arg, "sk-")):
		// "ssh-ed25519 AAAA... you@laptop": the key itself, not a file name.
		return arg, "the command line", nil
	}
	path := arg
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", fmt.Errorf("could not read the key file: %w", err)
	}
	return strings.TrimSpace(string(b)), path, nil
}

func (a *app) sshKeysDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "delete <id-or-name>",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a saved SSH key (scope ssh-keys)",
		Long: `Delete a saved SSH key, named by its id or its name. It is no longer offered
for new servers. Servers that already have it keep it: remove it from
~/.ssh/authorized_keys on the server itself.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeSSHKeys,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			id := args[0]
			if list, lerr := c.ListSSHKeys(cmd.Context()); lerr == nil {
				k, err := matchByIDOrName(list.Keys, id, "SSH key",
					func(k api.SSHKey) string { return k.ID }, func(k api.SSHKey) string { return k.Name })
				if err != nil {
					return fmt.Errorf("%w. See your keys with: velordp ssh-keys list", err)
				}
				id = k.ID
			}
			res, err := c.DeleteSSHKey(cmd.Context(), id)
			if err != nil {
				return err
			}
			if a.json {
				writeRaw(a.env.Out, res.Raw)
				return nil
			}
			a.printf("%s\n", res.Message)
			a.printf("Servers that already have this key keep it.\n")
			return nil
		},
	}
}

func (a *app) completeSSHKeys(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	c, err := a.client()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	list, err := c.ListSSHKeys(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	out := make([]string, 0, len(list.Keys))
	for _, k := range list.Keys {
		out = append(out, k.ID+"\t"+k.Name+" "+k.Type)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
