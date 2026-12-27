package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/keys"
	"github.com/neiromaster/enver/internal/render"
	"github.com/spf13/cobra"
)

func (en *cli) newKeyCmd() *cobra.Command {
	en.keyMoveCmd = en.newKeyMoveCmd()
	en.keyImportCmd = en.newKeyImportCmd()
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Inspect and manage the encryption key",
	}
	cmd.AddCommand(en.newKeyStatusCmd(), en.keyMoveCmd, en.newKeyExportCmd(), en.keyImportCmd)
	return cmd
}

func (en *cli) newKeyStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where the key comes from and whether it can encrypt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			k, err := app.KeyStatus(ws.Opts)
			if err != nil {
				return err
			}
			line := "key: none (run enver keygen)"
			if k.Source != keys.None {
				ability := "decrypt only"
				if k.CanSeal() {
					ability = "can encrypt"
				}
				line = fmt.Sprintf("key: available (%s), %s", k.Source, ability)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), line)
			return err
		},
	}
}

func (en *cli) newKeyMoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "move",
		Short: "Move the key to the keychain or to the key file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			msg, err := app.MoveKey(ws.Opts, app.KeyDestination(en.keyMoveTo), en.keyForce)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ %s\n", msg)
			return err
		},
	}
}

func (en *cli) newKeyExportCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "export",
		Short: "Print the key and its salt for another machine",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			data, err := app.KeyExport(ws.Opts)
			if err != nil {
				return err
			}
			// The key landing on a screen also lands in the scrollback; a
			// redirection puts it only where the user aimed it.
			if en.writerIsTTY(cmd.OutOrStdout()) {
				render.Warning(cmd.ErrOrStderr(), "this prints the master key; redirect it to a file or a pipe", en.hintSession(), nil)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", data)
			return err
		},
	}
}

func (en *cli) newKeyImportCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "import",
		Short: "Store a key read from stdin",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			data, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return apperr.Wrap(err, apperr.Key, fmt.Sprintf("cannot read the key from stdin: %v", err))
			}
			msg, err := app.ImportKey(ws.Opts, data, en.keyForce)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ %s\n", msg)
			return err
		},
	}
}

// askKeep asks a yes/no question on the terminal, with def shown in capitals
// as the answer Enter takes. Bytes are read one at a time up to the line end,
// so nothing typed after the answer is swallowed from the input a child will
// inherit.
func (en *cli) askKeep(msg string, def bool) (bool, error) {
	mark := "y/N"
	if def {
		mark = "Y/n"
	}
	if _, err := fmt.Fprintf(en.trustOut, "%s [%s] ", msg, mark); err != nil {
		return false, err
	}
	answer, err := answerLine(en.trustIn, 16)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return def, nil
	}
}

// answerLine reads one line from in without a line buffer, so a byte typed
// before the read still reaches it. Anything past limit bytes is dropped.
func answerLine(in io.Reader, limit int) (string, error) {
	var answer strings.Builder
	var b [1]byte
	for {
		n, err := in.Read(b[:])
		if n == 1 {
			if b[0] == '\n' || b[0] == '\r' {
				break
			}
			if answer.Len() < limit {
				answer.WriteByte(b[0])
			}
			continue
		}
		if n == 0 && err == nil {
			continue
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return "", err
			}
			break
		}
	}
	return strings.TrimSpace(answer.String()), nil
}

// chooseProtection asks how the new key should be protected. Enter takes the
// passphrase, the default, and 2 takes a random key.
func (en *cli) chooseProtection() (bool, error) {
	_, err := fmt.Fprint(en.trustOut, "How should the key be protected?\n"+
		"  1. Passphrase — recover it on any machine\n"+
		"  2. Random    — stronger, but you must keep the key yourself\n"+
		"Choose [1]: ")
	if err != nil {
		return false, err
	}
	answer, err := answerLine(en.trustIn, 64)
	if err != nil {
		return false, err
	}
	return answer == "2", nil
}

func (en *cli) initKeycmd() {
	en.keyMoveCmd.Flags().StringVar(&en.keyMoveTo, "to", string(app.KeyDestinationKeychain), "where to move the key: keychain or file")
	en.keyMoveCmd.Flags().BoolVar(&en.keyForce, "force", false, "replace a different key already stored at the target")
	en.keyImportCmd.Flags().BoolVar(&en.keyForce, "force", false, "replace an existing key")
}
