// Package crypto encrypts and decrypts secret values at rest with
// argon2id-derived keys and AES-256-GCM. The value header carries its own
// KDF parameters, bounded at parse time so a hostile config cannot inflate
// the derivation cost. An enc:v4 value is bound to the name of the key it is
// written under, so its ciphertext moved under another key does not decrypt.
// Values in any earlier format are refused, never read. Config readers decrypt
// transparently; the master key file is created and written here.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/neiromaster/enver/internal/apperr"
	"golang.org/x/crypto/argon2"
)

// prefixV4 starts every encrypted value this build reads and writes.
const prefixV4 = "enc:v4:"

// retiredPrefixV3 starts a value in the format releases before enc:v4 wrote:
// well-formed, and bound to no key name. It gets its own advice, since the
// way back from it differs from the way back from the older formats.
const retiredPrefixV3 = "enc:v3:"

// aadPrefix starts the additional authenticated data of an enc:v4 value; the
// key name follows it.
const aadPrefix = "enver:v4:"

const keySize = 32

// argon2id parameters (RFC 9106).
const (
	kdfTime    = 3
	kdfMemory  = 256 * 1024 // KiB
	kdfThreads = 4
	saltSize   = 16
)

// Bounds on the KDF parameters an encrypted value may carry. The header is
// attacker-controllable input: passphrase recovery derives with whatever it
// says, so the bounds keep a committed config from turning each attempt into
// a multi-gigabyte, minute-long computation. maxKDFCost caps t*m, the dominant
// argon2id cost, at 4x CurrentParams.
const (
	maxKDFTime    = 32
	maxKDFMemory  = 1048576 // KiB (1 GiB)
	maxKDFThreads = 32
	maxKDFCost    = 3145728 // t*m
)

// SaltSize is the length of the argon2id salt in bytes.
const SaltSize = saltSize

// KeySize is the length of a key in bytes.
const KeySize = keySize

// Argon2Params are the argon2id parameters carried in every encrypted value.
type Argon2Params struct {
	Time    uint32
	Memory  uint32 // KiB
	Threads uint8
}

// CurrentParams are the parameters a new key is derived with. A value written
// under an existing key carries that key's parameters instead.
var CurrentParams = Argon2Params{kdfTime, kdfMemory, kdfThreads}

// DecodeKey base64-decodes an inline key string (e.g. from ENVER_KEY). A key
// that cannot be used is a key problem, so the error carries that exit class.
func DecodeKey(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.Key, fmt.Sprintf("invalid key (expected base64): %v", err))
	}
	if len(key) != keySize {
		return nil, apperr.New(apperr.Key, fmt.Sprintf("invalid key length: got %d bytes, want %d", len(key), keySize))
	}
	return key, nil
}

// EncodeKey base64-encodes key bytes into the inline ENVER_KEY form, the
// inverse of DecodeKey.
func EncodeKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}

// IsEncrypted reports whether v is an encrypted value this build reads and
// writes: enc:v4. A value in an earlier format is not encrypted, as far as
// this build is concerned: it is a value this build cannot read
// (ForeignEncPrefix).
func IsEncrypted(v string) bool {
	return strings.HasPrefix(v, prefixV4)
}

// aad is the additional authenticated data binding an enc:v4 value to name:
// the key exactly as written in the file, without the leading ~ that marks a
// secret. Case is kept, so the binding is the same on every OS.
func aad(name string) []byte {
	return []byte(aadPrefix + strings.TrimPrefix(name, "~"))
}

// EncryptValue seals plain as an enc:v4 value bound to the key name, with
// the KDF parameters embedded in the header so decryption and passphrase
// recovery never depend on the compile-time constants.
func EncryptValue(plain, name string, key, salt []byte, p Argon2Params) (string, error) {
	if len(salt) != saltSize {
		return "", fmt.Errorf("salt must be %d bytes, got %d", saltSize, len(salt))
	}
	if err := checkParams(p); err != nil {
		return "", err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(plain), aad(name))
	payload := make([]byte, 0, len(salt)+len(nonce)+len(sealed))
	payload = append(payload, salt...)
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)
	header := fmt.Sprintf("%sargon2id:%d:%d:%d:", prefixV4, p.Time, p.Memory, p.Threads)
	return header + base64.StdEncoding.EncodeToString(payload), nil
}

// checkParams applies the header parameter bounds to p. parseHeader and
// EncryptValue share it, so the writer can never emit a header the reader
// rejects — the bounds drift together or not at all.
func checkParams(p Argon2Params) error {
	if p.Time < 1 {
		return errors.New("malformed encrypted value header field t: must be >= 1")
	}
	if p.Time > maxKDFTime {
		return fmt.Errorf("malformed encrypted value header field t: must be <= %d", maxKDFTime)
	}
	if p.Threads < 1 {
		return errors.New("malformed encrypted value header field p: must be >= 1")
	}
	if p.Threads > maxKDFThreads {
		return fmt.Errorf("malformed encrypted value header field p: must be <= %d", maxKDFThreads)
	}
	if p.Memory < 8*uint32(p.Threads) {
		return fmt.Errorf("malformed encrypted value header field m: must be >= 8*p (%d KiB)", 8*uint32(p.Threads))
	}
	if p.Memory > maxKDFMemory {
		return fmt.Errorf("malformed encrypted value header field m: must be <= %d KiB", maxKDFMemory)
	}
	if cost := uint64(p.Time) * uint64(p.Memory); cost > maxKDFCost {
		return fmt.Errorf("malformed encrypted value header: t*m must be <= %d (got %d)", maxKDFCost, cost)
	}
	return nil
}

// parseHeader splits an encrypted value into its KDF parameters and base64
// payload.
func parseHeader(v string) (Argon2Params, string, error) {
	rest := strings.TrimPrefix(v, prefixV4)
	parts := strings.SplitN(rest, ":", 5)
	if len(parts) != 5 {
		return Argon2Params{}, "", errors.New("malformed encrypted value header: want argon2id:<t>:<m>:<p>:<payload>")
	}
	if parts[0] != "argon2id" {
		return Argon2Params{}, "", fmt.Errorf("unsupported KDF %q", boundEcho(parts[0]))
	}
	t, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return Argon2Params{}, "", fmt.Errorf("malformed encrypted value header field t: invalid number")
	}
	m, err := strconv.ParseUint(parts[2], 10, 32)
	if err != nil {
		return Argon2Params{}, "", fmt.Errorf("malformed encrypted value header field m: invalid number")
	}
	pCount, err := strconv.ParseUint(parts[3], 10, 8)
	if err != nil {
		return Argon2Params{}, "", fmt.Errorf("malformed encrypted value header field p: invalid number")
	}
	p := Argon2Params{Time: uint32(t), Memory: uint32(m), Threads: uint8(pCount)}
	if err := checkParams(p); err != nil {
		return Argon2Params{}, "", err
	}
	return p, parts[4], nil
}

// DecryptError is a value the key in play does not open: a wrong key, or
// ciphertext written under another key name. The CLI gives it its own exit
// status. A value in a format this build cannot read is never a DecryptError:
// no key would open it.
type DecryptError struct {
	err error
}

func (e *DecryptError) Error() string {
	return fmt.Sprintf("decryption failed: wrong key, or the value was encrypted for a different key name (%v)", e.err)
}

func (e *DecryptError) Unwrap() error { return e.err }

// WrongKeyHint is the next step for every refusal that comes from a key that
// does not open values written earlier, whether they were to be read or
// written again. It names the key they were written for first: replacing the
// key leaves them closed for good, which it says.
const WrongKeyHint = "pass the key that encrypted it with --key, or set it in ENVER_KEY; a new key (enver keygen --force) will not open it"

// ExitCode names the class of this refusal: a key problem.
func (e *DecryptError) ExitCode() int { return int(apperr.Key) }

// DecryptValue reverses EncryptValue for the value of key name. Returns an
// error if v is not an encrypted value or the key, name, or payload do not
// match.
func DecryptValue(v, name string, key []byte) (string, error) {
	if !IsEncrypted(v) {
		return "", errors.New("value is not encrypted")
	}
	_, payload, err := parseHeader(v)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("invalid ciphertext: %w", err)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < saltSize+ns+gcm.Overhead() {
		return "", errors.New("ciphertext too short")
	}
	nonce, sealed := raw[saltSize:saltSize+ns], raw[saltSize+ns:]
	plain, err := gcm.Open(nil, nonce, sealed, aad(name))
	if err != nil {
		return "", &DecryptError{err: err}
	}
	return string(plain), nil
}

// DeriveKey derives a 32-byte AES key from a passphrase and salt with the
// given argon2id parameters.
func DeriveKey(passphrase string, salt []byte, p Argon2Params) ([]byte, error) {
	if len(salt) == 0 {
		return nil, errors.New("salt required")
	}
	return argon2.IDKey([]byte(passphrase), salt, p.Time, p.Memory, p.Threads, keySize), nil
}

// SaltFromValue extracts the salt and KDF parameters from an encrypted value.
// Errors for other values.
func SaltFromValue(v string) ([]byte, Argon2Params, error) {
	return parseValueSalt(v, saltSize)
}

// HasCiphertextFrame checks the v4 header and space for the salt, standard
// GCM nonce and tag, without authenticating the payload.
func HasCiphertextFrame(v string) bool {
	const nonceSize, tagSize = 12, 16
	_, _, err := parseValueSalt(v, saltSize+nonceSize+tagSize)
	return err == nil
}

func parseValueSalt(v string, minSize int) ([]byte, Argon2Params, error) {
	if !IsEncrypted(v) {
		return nil, Argon2Params{}, errors.New("value is not encrypted")
	}
	p, payload, err := parseHeader(v)
	if err != nil {
		return nil, Argon2Params{}, err
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, Argon2Params{}, fmt.Errorf("invalid ciphertext: %w", err)
	}
	if len(raw) < minSize {
		return nil, Argon2Params{}, errors.New("ciphertext too short")
	}
	return raw[:saltSize], p, nil
}

// CheckReadable reports whether v is a value this build can read: not a
// foreign enc: value, and a well-formed value when encrypted. Config
// walkers call it file-wide so unreadable values fail loudly even in profiles
// a filtered run would not touch.
func CheckReadable(v string) error {
	if p := ForeignEncPrefix(v); p != "" {
		return ForeignEncError(p)
	}
	if !IsEncrypted(v) {
		return nil
	}
	_, _, err := SaltFromValue(v)
	return err
}

// Sample is one encrypted value and the key name it sits under: what a
// derived key is checked against before it is trusted.
type Sample struct {
	Name  string
	Value string
}

// Opens reports whether key decrypts the sample.
func (s Sample) Opens(key []byte) bool {
	_, err := DecryptValue(s.Value, s.Name, key)
	return err == nil
}

// SaltScan accumulates the salt, KDF parameters, and a sample value across
// encrypted values for passphrase recovery. One passphrase-derived key serves
// the whole config, so a value whose salt or parameters disagree with the
// first one recorded is a conflict, not a tie to break by map order. Foreign
// enc: values and malformed encrypted values are errors: recovery must not
// silently skip what it cannot read. The zero value accepts its first Add.
type SaltScan struct {
	salt   []byte
	params Argon2Params
	sample Sample
}

// Add records v, the value of key name, when it is encrypted. Plaintext
// values are ignored.
func (s *SaltScan) Add(name, v string) error {
	if err := CheckReadable(v); err != nil {
		return err
	}
	if !IsEncrypted(v) {
		return nil
	}
	salt, params, err := SaltFromValue(v)
	if err != nil {
		return err
	}
	if s.salt == nil {
		s.salt, s.params, s.sample = salt, params, Sample{Name: name, Value: v}
		return nil
	}
	if !bytes.Equal(s.salt, salt) || s.params != params {
		return errors.New("encrypted values disagree on salt or KDF parameters; decrypt and re-encrypt with one key")
	}
	return nil
}

// Found reports whether any encrypted value was recorded.
func (s *SaltScan) Found() bool {
	return s.salt != nil
}

// Result returns the recorded salt, KDF parameters, and the sample they came
// from; zero values when nothing was recorded.
func (s *SaltScan) Result() (salt []byte, p Argon2Params, sample Sample) {
	return s.salt, s.params, s.sample
}

// KeyCache is the on-disk passphrase key cache. KDF parameters live in the
// encrypted values, not here; the cache stores the already-derived key.
type KeyCache struct {
	Version int    `json:"v"`
	Salt    []byte `json:"salt"`
	Key     []byte `json:"key"`
}

// NewKeyCache builds a cache entry; KDF parameters live in the values, not
// here — the cache stores the already-derived key.
func NewKeyCache(salt, key []byte) KeyCache {
	return KeyCache{Version: 1, Salt: salt, Key: key}
}

// Marshal renders c as the JSON a key file holds.
func (c KeyCache) Marshal() ([]byte, error) {
	return json.Marshal(c)
}

// NewRandomKeyCache returns a cache holding a fresh random key and salt, for a
// key that no passphrase derives.
func NewRandomKeyCache() (KeyCache, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return KeyCache{}, err
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return KeyCache{}, err
	}
	return NewKeyCache(salt, key), nil
}

// ParseKeyCache decodes the bytes of a key file and checks their shape.
func ParseKeyCache(data []byte) (KeyCache, error) {
	var c KeyCache
	if err := json.Unmarshal(data, &c); err != nil {
		return KeyCache{}, fmt.Errorf("invalid key cache: %w", err)
	}
	if c.Version != 1 {
		return KeyCache{}, fmt.Errorf("invalid key cache: unsupported version %d", c.Version)
	}
	if len(c.Key) != keySize {
		return KeyCache{}, fmt.Errorf("invalid key cache: key length %d, want %d", len(c.Key), keySize)
	}
	if len(c.Salt) != saltSize {
		return KeyCache{}, fmt.Errorf("invalid key cache: salt length %d, want %d", len(c.Salt), saltSize)
	}
	return c, nil
}

// ForeignEncPrefix returns the enc-family prefix of a value this build cannot
// handle (for example "enc:v2:" or "enc:v3:"), or "" when v is a value this
// build reads or not enc-family. enver owns the "enc:" namespace in configs.
func ForeignEncPrefix(v string) string {
	if !strings.HasPrefix(v, "enc:") || IsEncrypted(v) {
		return ""
	}
	if i := strings.IndexByte(v[4:], ':'); i >= 0 {
		return v[:4+i+1]
	}
	// No second colon: bound the echo so a long value (possibly a plaintext
	// secret) never lands whole in an error message.
	return boundEcho(v)
}

// ForeignEncError describes an enc-family value this build cannot read. A
// release that reads the value cannot write enc:v4, so "a compatible version"
// would send the reader in a circle. Whatever the format, the refusal states
// the fact alone and carries the two steps that work as its next step, a
// sentence since they are two and one of them is another release. The retired
// enc:v3 format says so in its step: that value was readable until recently,
// so the reader may not know it no longer is.
// It is a problem in the user's files — no key would open the value — so it
// leaves as a configuration error.
func ForeignEncError(prefix string) error {
	fact := fmt.Sprintf("unsupported encrypted value %q", prefix)
	if prefix == retiredPrefixV3 {
		return apperr.New(apperr.Config, fact).WithHint(apperr.Hint{Text: "this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one"})
	}
	return apperr.New(apperr.Config, fact).WithHint(apperr.Hint{Text: "run enver decrypt with a release that reads that format, then enver encrypt with this build"})
}

// boundEcho truncates a string to 16 bytes plus "..." to avoid leaking
// attacker-controlled values in error messages.
func boundEcho(s string) string {
	const maxLen = 16
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
