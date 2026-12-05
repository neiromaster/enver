package main

import (
	"errors"
	"fmt"

	"github.com/neiromaster/enver/internal/app"
	"github.com/neiromaster/enver/internal/config"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/workspace"
	"github.com/spf13/cobra"
)

func (en *cli) newKeygenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "keygen",
		Short: "Generate the encryption key from a passphrase",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			force := en.keygenForce
			err := app.Keygen(app.KeygenOptions{
				Path:        keygenPath(ws),
				Random:      en.keygenRandom,
				Force:       force,
				Scan:        func() (app.CryptScan, error) { return scanCryptForApp(ws) },
				Confirm:     en.uiConfirm,
				Stderr:      hintWriter{cmd.ErrOrStderr(), hintFlagsFor(ws)},
				Interactive: ws.Opts.Interactive,
				Prompt:      ws.Opts.Prompt,
			})
			if errors.Is(err, app.ErrAborted) {
				return aborted(cmd.OutOrStdout())
			}
			if err != nil {
				return err
			}
			fmt.Printf("✓ key cache written to %s (mode 0600)\n", keygenPath(ws))
			if en.keygenRandom {
				fmt.Println("Keep this file private. Commit encrypted configs, never the key.")
			} else {
				fmt.Printf("Recovery: on a new machine, run `%s` and enter your passphrase when prompted.\n", hint(ws, "x", "<profile>", "--", "<command>"))
			}
			return nil
		},
	}
}

// keygenPath is the file keygen writes: --key when given, else the default.
// The guard and the write share it so a forced overwrite judges the same key it
// replaces.
func keygenPath(ws *workspace.Workspace) string {
	if ws.KeyPath != "" {
		return ws.KeyPath
	}
	return store.KeyPath()
}

// scanCryptForApp adapts the salt scan to the app.Keygen seam: the global and
// local configs always take part, and a --file file joins them, because the
// key cache is machine-wide and a new key is judged against every config's
// ciphertext, not just the one the command names. A scan error already names
// the configs; the wrap here would only repeat it.
func scanCryptForApp(ws *workspace.Workspace) (app.CryptScan, error) {
	var salts crypto.SaltScan
	paths := []string{store.GlobalPath(ws.ConfigPath), store.LocalPath()}
	if ws.File != "" {
		paths = append(paths, ws.File)
	}
	for _, p := range paths {
		if err := config.ScanCrypt(p, &salts); err != nil {
			return app.CryptScan{}, err
		}
	}
	salt, params, sample := salts.Result()
	return app.CryptScan{Salt: salt, Params: params, Sample: sample}, nil
}

func (en *cli) newEncryptCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "encrypt [profile]",
		Short:             "Encrypt secret candidates in the config",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			all, _ := cmd.Flags().GetBool("all")
			profile := ""
			if len(args) > 0 {
				profile = args[0]
			}
			if upgrade, _ := cmd.Flags().GetBool("upgrade"); upgrade {
				return runUpgrade(ws, profile)
			}
			ws, err := en.target(ws, profile)
			if err != nil {
				return err
			}
			path, err := requireWriteTargetProfile(ws, profile, "encrypt")
			if err != nil {
				return err
			}
			key, salt, err := requireKey(ws, profile)
			if err != nil {
				return err
			}
			if salt == nil {
				return fmt.Errorf("ENVER_KEY carries no salt, so it cannot encrypt; run `enver keygen` or pass --key <key cache>")
			}
			n, err := config.EncryptFile(path, key, salt, profile, all)
			if err != nil {
				return err
			}
			fmt.Printf("✓ encrypted %d value(s) in %s\n", n, displayPath(path))
			return nil
		},
	}
}

// runUpgrade is encrypt --upgrade: every enc:v3 value in the configs the
// session loads is rewritten as enc:v4, bound to its key name.
func runUpgrade(ws *workspace.Workspace, profile string) error {
	done, err := app.Upgrade(ws.Opts, profile)
	if err != nil {
		return err
	}
	if len(done) == 0 {
		fmt.Println("no enc:v3 values found")
		return nil
	}
	for _, u := range done {
		fmt.Printf("✓ upgraded %d value(s) in %s\n", u.Count, displayPath(u.Path))
	}
	return nil
}

func (en *cli) newDecryptCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "decrypt [profile]",
		Short:             "Decrypt values back to plaintext",
		Args:              cobra.MaximumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: en.completeProfileInTarget,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := en.wsOf(cmd)
			profile := ""
			if len(args) > 0 {
				profile = args[0]
			}
			ws, err := en.target(ws, profile)
			if err != nil {
				return err
			}
			path, err := requireWriteTargetProfile(ws, profile, "decrypt")
			if err != nil {
				return err
			}
			key, _, err := requireKey(ws, profile)
			if err != nil {
				return err
			}
			n, err := config.DecryptFile(path, key, profile)
			if err != nil {
				return err
			}
			fmt.Printf("✓ decrypted %d value(s) in %s\n", n, displayPath(path))
			return nil
		},
	}
}

// requireKey resolves the key for encrypt/decrypt, recovering it from a
// passphrase when no key is configured. The recovery salt and KDF parameters
// come from the write target, the same file the commands rewrite. A missing key
// names the ciphertext it blocked, like the read paths do; an unreadable target
// leaves the bare sentinel, which callers still recognize.
func requireKey(ws *workspace.Workspace, profile string) ([]byte, []byte, error) {
	path := ws.WriteTarget()
	key, salt, err := app.ResolveKeyOrPrompt(ws.Opts, func() ([]byte, crypto.Argon2Params, crypto.Sample, error) {
		return config.FirstSaltAndSample(path)
	})
	if errors.Is(err, app.ErrNoKey) {
		return nil, nil, app.WithEncryptedKeys(err, encryptedKeys(path, profile))
	}
	return key, salt, err
}

// encryptedKeys names the ciphertext in the write target for profile, or across
// every profile when it is empty — the same set EncryptFile and DecryptFile
// touch. Nil when the target cannot be read: a config problem must not replace
// the key error.
func encryptedKeys(path, profile string) []string {
	cfg, err := config.LoadFile(path)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var keys []string
	for name, p := range cfg.Profiles {
		if profile != "" && name != profile {
			continue
		}
		for k, v := range p.Env {
			if crypto.IsEncrypted(v) && !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys
}

func (en *cli) initCryptcmd() {
	en.keygenCmd.Flags().BoolVar(&en.keygenForce, "force", false, "overwrite an existing key")
	en.keygenCmd.Flags().BoolVar(&en.keygenRandom, "random", false, "generate a random key instead of deriving from a passphrase")
	en.encryptCmd.Flags().Bool("all", false, "encrypt every value, not just secret candidates")
	en.encryptCmd.Flags().Bool("upgrade", false, "rewrite enc:v3 values as enc:v4 in every config you own")
	en.encryptCmd.MarkFlagsMutuallyExclusive("all", "upgrade")
}
