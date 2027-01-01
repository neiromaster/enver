package config

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"github.com/neiromaster/enver/internal/crypto"
	"github.com/neiromaster/enver/internal/model"
	"github.com/neiromaster/enver/internal/store"
	"github.com/neiromaster/enver/internal/yamldoc"
	"gopkg.in/yaml.v3"
)

// profilesMappingOrError distinguishes an absent profiles key (nil, nil) from
// a structurally broken one (error), so the crypt paths fail the way readers
// fail on the same input.
func profilesMappingOrError(body *yaml.Node, path string) (*yaml.Node, error) {
	if pm := yamldoc.ProfilesMapping(body); pm != nil {
		return pm, nil
	}
	if yamldoc.FindIndex(body, "profiles") >= 0 {
		return nil, fmt.Errorf("profiles is not a mapping in %s", path)
	}
	return nil, nil
}

// requireProfile checks the profile filter names an existing profile, so a
// typo cannot turn into a silent zero-value success. A nil pm (no profiles
// key at all) fails for any named profile.
func requireProfile(pm *yaml.Node, profile string) error {
	if profile == "" {
		return nil
	}
	if pm == nil || !yamldoc.HasProfile(pm, profile) {
		return fmt.Errorf("profile %q not found", profile)
	}
	return nil
}

// sameSaltEra returns the KDF parameters of the encrypted values under salt
// anywhere in the file. When the profiles being written hold no encrypted
// values of their own, new values still join the era of same-salt values in
// the rest of the file: same salt plus different params derives a different
// key, so stamping CurrentParams beside an older era would split the file
// under one passphrase. Values under other salts (stranded under a lost key)
// are skipped.
func sameSaltEra(pm *yaml.Node, salt []byte) (crypto.Argon2Params, bool, error) {
	var scan crypto.SaltScan
	err := yamldoc.ForEachEnvValue(pm, "", func(k, v string) error {
		if !crypto.IsEncrypted(v) {
			return nil
		}
		vSalt, _, err := crypto.SaltFromValue(v)
		if err != nil {
			return err
		}
		if !bytes.Equal(vSalt, salt) {
			return nil
		}
		return scan.Add(k, v)
	})
	if err != nil {
		return crypto.Argon2Params{}, false, err
	}
	if !scan.Found() {
		return crypto.Argon2Params{}, false, nil
	}
	_, p, _ := scan.Result()
	return p, true, nil
}

// EncryptFile encrypts the values ShouldEncrypt selects — ~marked keys and
// values embedding URL credentials — or every value when all is true,
// in the config at path, preserving structure and comments. profile filters
// to a single profile; empty means all. salt is shared by every value
// encrypted in this run: passphrase recovery derives the key from the first
// value in the file, so per-value salts would strand the rest. New values carry the KDF params of the encrypted values already under the write key — those in the profiles being written, else same-salt values elsewhere in the file (the header must describe how the key in play was derived). Values under a different salt are refused before anything is written: encrypting beside them would mix two keys and strand them. Values
// stranded under other profiles do not block the write. Values this build
// cannot read (foreign enc: prefixes, malformed headers) fail loudly in every
// profile, filtered or not. Returns the count of newly encrypted values.
func EncryptFile(path string, key, salt []byte, profile string, all bool) (int, error) {
	root, err := loadOrInitRoot(path)
	if err != nil {
		return 0, err
	}
	body := root.Content[0]
	pm, err := profilesMappingOrError(body, path)
	if err != nil {
		return 0, err
	}
	if err := requireProfile(pm, profile); err != nil {
		return 0, err
	}
	if pm == nil {
		return 0, nil
	}
	if err := checkReadable(pm); err != nil {
		return 0, err
	}
	var scan crypto.SaltScan
	if err := yamldoc.ForEachEnvValue(pm, profile, scan.Add); err != nil {
		return 0, err
	}
	fileSalt, fileParams, _ := scan.Result()
	if scan.Found() && !bytes.Equal(fileSalt, salt) {
		return 0, apperr.New(apperr.Key, fmt.Sprintf("existing encrypted values in %s use a different key", path)).WithHint(apperr.Hint{Text: crypto.WrongKeyHint})
	}
	params := crypto.CurrentParams
	if scan.Found() {
		params = fileParams
	} else if era, ok, err := sameSaltEra(pm, salt); err != nil {
		return 0, err
	} else if ok {
		params = era
	}
	count := 0
	err = yamldoc.ForEachEnvNode(pm, profile, func(keyNode, valNode *yaml.Node) error {
		if crypto.IsEncrypted(valNode.Value) {
			return nil
		}
		if !all && !ShouldEncrypt(keyNode.Value, valNode.Value) {
			return nil
		}
		enc, err := crypto.EncryptValue(valNode.Value, keyNode.Value, key, salt, params)
		if err != nil {
			return err
		}
		valNode.Value = enc
		valNode.Tag = "!!str"
		count++
		return nil
	})
	if err != nil {
		return count, err
	}
	if count == 0 {
		return 0, nil
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return count, err
	}
	if model.HasSnapshotFields(root) {
		if _, err := model.DecodeFile(out, path); err != nil {
			return 0, err
		}
	}
	return count, writeConfigFile(path, out, store.Config)
}

// DecryptFile reverses EncryptFile for the encrypted values it finds. The key is pre-verified against the first encrypted value in the target profiles, so a wrong key fails once with the recovery path instead of mid-run. Foreign enc: values fail loudly in every profile, filtered or not. The rewritten file is left 0600 — it now holds plaintext secrets, and WriteFile's perm only applies at creation. Returns the count of decrypted values.
func DecryptFile(path string, key []byte, profile string) (int, error) {
	root, err := loadOrInitRoot(path)
	if err != nil {
		return 0, err
	}
	body := root.Content[0]
	pm, err := profilesMappingOrError(body, path)
	if err != nil {
		return 0, err
	}
	if err := requireProfile(pm, profile); err != nil {
		return 0, err
	}
	if pm == nil {
		return 0, nil
	}
	if err := yamldoc.ForEachEnvValue(pm, "", func(_, v string) error {
		if p := crypto.ForeignEncPrefix(v); p != "" {
			return crypto.ForeignEncError(p)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	// The key is verified against the first encrypted value in the target
	// profiles before anything is decrypted: a wrong key fails once with the
	// recovery path in the message, not per value mid-run. Stranded values in
	// profiles this run does not touch stay out of scope, mirroring EncryptFile.
	var verify crypto.SaltScan
	if err := yamldoc.ForEachEnvValue(pm, profile, verify.Add); err != nil {
		return 0, err
	}
	if verify.Found() {
		if _, _, sample := verify.Result(); !sample.Opens(key) {
			fact := fmt.Sprintf("the key does not decrypt the existing values in %s (or %s was encrypted for a different key name)", path, strings.TrimPrefix(sample.Name, "~"))
			return 0, apperr.New(apperr.Key, fact).WithHint(apperr.Hint{Text: crypto.WrongKeyHint})
		}
	}
	count := 0
	err = yamldoc.ForEachEnvNode(pm, profile, func(keyNode, valNode *yaml.Node) error {
		if !crypto.IsEncrypted(valNode.Value) {
			return nil
		}
		plain, err := crypto.DecryptValue(valNode.Value, keyNode.Value, key)
		if err != nil {
			return fmt.Errorf("decrypt %s: %w", strings.TrimPrefix(keyNode.Value, "~"), err)
		}
		if yamldoc.FindIndex(body, "sealed") >= 0 && !strings.HasPrefix(keyNode.Value, "~") {
			keyNode.Value = "~" + keyNode.Value
		}
		valNode.Value = plain
		valNode.Tag = "!!str"
		count++
		return nil
	})
	if err != nil {
		return count, err
	}
	if count == 0 {
		return 0, nil
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return count, err
	}
	// Decrypted values sit in plaintext now: the file is treated as secret, so
	// a copy others could read is narrowed to the owner.
	if model.HasSnapshotFields(root) {
		if _, err := model.DecodeFile(out, path); err != nil {
			return 0, err
		}
	}
	return count, writeConfigFile(path, out, store.Secret)
}

// ScanCrypt walks every env value in the config at path through salts.Add.
// Foreign enc: values and encrypted values disagreeing on salt or KDF parameters
// are errors, so a scan that returns nil saw values from a single key era.
func ScanCrypt(path string, salts *crypto.SaltScan) error {
	return ScanTargetCrypt(path, salts, false)
}

func ScanTargetCrypt(path string, salts *crypto.SaltScan, explicit bool) error {
	c, err := LoadTarget(path, explicit)
	if err != nil {
		return err
	}
	for _, prof := range c.Profiles {
		for k, v := range prof.Env {
			if err := salts.Add(k, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// FirstSaltAndSample returns the salt, KDF parameters, and sample of the
// first encrypted value the map iteration reaches in the config at path, or a
// nil salt when none exists.
// Used to recover the salt and params for passphrase key derivation. Foreign
// enc: values, malformed encrypted values, and values disagreeing on salt or
// params are errors: recovery must not silently pick from what it cannot
// fully read.
func FirstSaltAndSample(path string) (salt []byte, p crypto.Argon2Params, sample crypto.Sample, err error) {
	return TargetSaltAndSample(path, false)
}

func TargetSaltAndSample(path string, explicit bool) (salt []byte, p crypto.Argon2Params, sample crypto.Sample, err error) {
	var scan crypto.SaltScan
	if err := ScanTargetCrypt(path, &scan, explicit); err != nil {
		return nil, crypto.Argon2Params{}, crypto.Sample{}, err
	}
	salt, p, sample = scan.Result()
	return salt, p, sample, nil
}

// checkReadable fails on the first value in pm this build cannot read.
func checkReadable(pm *yaml.Node) error {
	return yamldoc.ForEachEnvValue(pm, "", func(_, v string) error { return crypto.CheckReadable(v) })
}
