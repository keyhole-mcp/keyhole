package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/secrets/keyring"
	"github.com/keyhole-mcp/keyhole/internal/secrets/onepassword"
	"github.com/keyhole-mcp/keyhole/internal/subst"
)

// Replaced by tests.
var (
	keyringSet    = keyring.Set
	buildResolver = secrets.Build
)

func newSecretCmd() *cobra.Command {
	root := &cobra.Command{Use: "secret", Short: "Manage and test secrets"}
	root.AddCommand(newSecretSetCmd(), newSecretTestCmd())
	return root
}

// trimOneNewline strips exactly one trailing "\n" or "\r\n".
func trimOneNewline(s string) string {
	if t, ok := strings.CutSuffix(s, "\r\n"); ok {
		return t
	}
	return strings.TrimSuffix(s, "\n")
}

func newSecretSetCmd() *cobra.Command {
	var fromStdin bool
	cmd := &cobra.Command{
		Use:   "set <account>",
		Short: "Store a secret in the OS keyring (scheme keyring)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := cmd.InOrStdin()
			f, isFile := in.(*os.File)
			tty := isFile && term.IsTerminal(int(f.Fd()))
			var value string
			switch {
			case fromStdin:
				b, err := io.ReadAll(in)
				if err != nil {
					return fmt.Errorf("read stdin: %w", err)
				}
				value = trimOneNewline(string(b))
			case tty:
				fmt.Fprintf(cmd.ErrOrStderr(), "Value for %s: ", args[0])
				b, err := term.ReadPassword(int(f.Fd()))
				fmt.Fprintln(cmd.ErrOrStderr())
				if err != nil {
					return fmt.Errorf("read value: %w", err)
				}
				value = string(b)
			default:
				return errors.New("stdin is not a terminal; use --stdin to read the value from stdin")
			}
			if value == "" {
				return errors.New("empty value")
			}
			if err := keyringSet(args[0], value); err != nil {
				return fmt.Errorf("store secret %q: %w", args[0], err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "stored %q\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "read the value from stdin")
	return cmd
}

func newSecretTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test <ref>",
		Short: "Resolve a reference locally and report its size, never the value",
		Long: "Resolve a reference such as ${keyring:name}, ${op://Vault/Item/field} or\n" +
			"${op-env:Env/VAR} (also without ${}). An op-env reference without a variable\n" +
			"(op-env:Env) resolves the whole environment and reports the variable count.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := configPath(cmd)
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			onepassword.TokenLookup = keyring.Lookup
			r, err := buildResolver(cfg)
			if err != nil {
				return err
			}
			ref, err := parseRef(args[0])
			if err != nil {
				return err
			}
			if ref.Scheme == "op-env" && !strings.Contains(ref.Path, "/") {
				set, err := r.ResolveSet(cmd.Context(), ref.Scheme, ref.Path)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "ok (%d variables)\n", len(set))
				return nil
			}
			v, err := r.Resolve(cmd.Context(), ref)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "ok (%d bytes)\n", len(v.Reveal()))
			return nil
		},
	}
}

// parseRef accepts "${scheme:path}", "${op://...}", "scheme:path" and "op://...".
func parseRef(s string) (subst.Ref, error) {
	if !strings.HasPrefix(s, "${") {
		s = "${" + s + "}"
	}
	refs, err := subst.Parse(s)
	if err != nil {
		return subst.Ref{}, err
	}
	if len(refs) != 1 || !strings.HasSuffix(s, "}") || strings.Count(s, "${") != 1 {
		return subst.Ref{}, errors.New("expected exactly one reference")
	}
	return refs[0], nil
}
