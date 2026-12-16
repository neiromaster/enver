package crypto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/neiromaster/enver/internal/apperr"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := make([]byte, keySize)
	for i := range key {
		key[i] = byte(i)
	}
	salt := make([]byte, saltSize)
	cases := []string{
		"sk-ant-secret-1234567890",
		"",
		"short",
		strings.Repeat("x", 1000),
		"unicode: ключ-пароль-密码 🔐",
	}
	for _, plain := range cases {
		enc, err := EncryptValue(plain, "K", key, salt, CurrentParams)
		if err != nil {
			t.Fatalf("encrypt %q: %v", plain, err)
		}
		if !IsEncrypted(enc) {
			t.Fatalf("encrypted value missing prefix: %q", enc)
		}
		got, err := DecryptValue(enc, "K", key)
		if err != nil {
			t.Fatalf("decrypt %q: %v", plain, err)
		}
		if got != plain {
			t.Fatalf("round-trip mismatch: got %q want %q", got, plain)
		}
	}
}

func TestEncryptUsesRandomNonce(t *testing.T) {
	key := make([]byte, keySize)
	salt := make([]byte, saltSize)
	plain := "sk-same-input"
	a, _ := EncryptValue(plain, "K", key, salt, CurrentParams)
	b, _ := EncryptValue(plain, "K", key, salt, CurrentParams)
	if a == b {
		t.Fatal("two encryptions of the same value produced identical ciphertext (nonce not random)")
	}
}

func TestDecryptWrongKeyFails(t *testing.T) {
	keyA := make([]byte, keySize)
	keyB := make([]byte, keySize)
	keyB[0] = 1
	enc, _ := EncryptValue("secret", "K", keyA, make([]byte, saltSize), CurrentParams)
	if _, err := DecryptValue(enc, "K", keyB); err == nil {
		t.Fatal("decrypt with wrong key should fail (GCM auth)")
	}
}

func TestDecryptNonEncryptedFails(t *testing.T) {
	key := make([]byte, keySize)
	if _, err := DecryptValue("sk-plain", "K", key); err == nil {
		t.Fatal("decrypting a non-encrypted value should error")
	}
}

func TestEncryptValueV4Format(t *testing.T) {
	key := make([]byte, 32)
	salt := make([]byte, SaltSize)
	enc, err := EncryptValue("secret", "K", key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	// New values are written in the name-bound format, and new keys derive
	// with 256 MiB of memory.
	want := "enc:v4:argon2id:3:262144:4:"
	if !strings.HasPrefix(enc, want) {
		t.Fatalf("encrypted value = %q, want prefix %q", enc, want)
	}
}

func TestDecryptUsesEmbeddedParams(t *testing.T) {
	key := make([]byte, 32)
	salt := make([]byte, SaltSize)
	custom := Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	enc, err := EncryptValue("secret", "K", key, salt, custom)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptValue(enc, "K", key)
	if err != nil {
		t.Fatalf("value with non-current params must decrypt: %v", err)
	}
	if plain != "secret" {
		t.Fatalf("plain = %q", plain)
	}
}

func TestSaltFromValueReturnsParams(t *testing.T) {
	key := make([]byte, 32)
	salt := make([]byte, SaltSize)
	custom := Argon2Params{Time: 1, Memory: 8 * 1024, Threads: 1}
	enc, _ := EncryptValue("s", "K", key, salt, custom)
	gotSalt, p, err := SaltFromValue(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotSalt, salt) {
		t.Fatal("salt mismatch")
	}
	if p != custom {
		t.Fatalf("params = %+v, want %+v", p, custom)
	}
}

func TestParseHeaderErrors(t *testing.T) {
	cases := []string{
		"enc:v4:scrypt:3:65536:4:AAAA",     // unknown KDF
		"enc:v4:argon2id:x:65536:4:AAAA",   // non-numeric t
		"enc:v4:argon2id:0:65536:4:AAAA",   // t = 0
		"enc:v4:argon2id:3:8:4:AAAA",       // m < 8*p
		"enc:v4:argon2id:3:65536:0:AAAA",   // p = 0
		"enc:v4:argon2id:3:65536:4",        // no payload segment
		"enc:v4:argon2id:33:65536:4:AAAA",  // t too big (t > 32)
		"enc:v4:argon2id:3:65536:33:AAAA",  // p too big (p > 32)
		"enc:v4:argon2id:3:1048577:4:AAAA", // m too big (m > 1 GiB)
		// t and m each within their caps but t*m above the cost bound.
		"enc:v4:argon2id:32:1048576:4:AAAA",
		"enc:v4:argon2id:99:65536:4:AAAA",
	}
	for _, v := range cases {
		if _, _, err := SaltFromValue(v); err == nil {
			t.Errorf("SaltFromValue(%q) = nil error, want parse error", v)
		}
	}
}

func TestParseHeaderAcceptsBoundedCost(t *testing.T) {
	// t*m exactly at the bound parses: the caps bound what a committed config
	// can make recovery pay per attempt, not what a legitimate params upgrade
	// may carry.
	p, _, err := parseHeader("enc:v4:argon2id:16:196608:4:AAAA")
	if err != nil {
		t.Fatalf("parseHeader: %v", err)
	}
	if p.Time != 16 || p.Memory != 196608 {
		t.Fatalf("params = %+v", p)
	}
}

func TestCurrentParamsWithinCaps(t *testing.T) {
	// What enver writes it must read: CurrentParams has to satisfy the same
	// bounds parseHeader enforces, or every new value is unreadable by
	// construction.
	if err := checkParams(CurrentParams); err != nil {
		t.Fatalf("CurrentParams rejected by the header bounds: %v", err)
	}
}

func TestEncryptValueWithParamsRejectsOutOfCaps(t *testing.T) {
	key := make([]byte, 32)
	salt := make([]byte, SaltSize)
	bad := Argon2Params{Time: maxKDFTime + 1, Memory: 64 * 1024, Threads: 4}
	if _, err := EncryptValue("s", "K", key, salt, bad); err == nil {
		t.Fatal("params beyond the parse caps must not be writable")
	}
}

func TestSaltScan(t *testing.T) {
	key := make([]byte, 32)
	saltA := bytes.Repeat([]byte{1}, SaltSize)
	saltB := bytes.Repeat([]byte{2}, SaltSize)
	paramsA := Argon2Params{Time: 2, Memory: 16 * 1024, Threads: 1}
	paramsB := Argon2Params{Time: 4, Memory: 32 * 1024, Threads: 2}

	encA, err := EncryptValue("a", "K", key, saltA, paramsA)
	if err != nil {
		t.Fatal(err)
	}
	encA2, err := EncryptValue("b", "K", key, saltA, paramsA)
	if err != nil {
		t.Fatal(err)
	}
	encSaltB, err := EncryptValue("c", "K", key, saltB, paramsA)
	if err != nil {
		t.Fatal(err)
	}
	encParamsB, err := EncryptValue("d", "K", key, saltA, paramsB)
	if err != nil {
		t.Fatal(err)
	}

	var empty SaltScan
	if empty.Found() {
		t.Fatal("zero scan must not be Found")
	}
	if salt, p, sample := empty.Result(); salt != nil || p != (Argon2Params{}) || sample != (Sample{}) {
		t.Fatalf("zero scan Result = %v/%+v/%q, want zero values", salt, p, sample)
	}
	if err := empty.Add("K", "plaintext"); err != nil || empty.Found() {
		t.Fatalf("plaintext must be ignored, got err=%v found=%v", err, empty.Found())
	}

	var scan SaltScan
	for _, v := range []string{"plaintext", encA, encA2} {
		if err := scan.Add("K", v); err != nil {
			t.Fatalf("Add(%q): %v", v, err)
		}
	}
	salt, p, sample := scan.Result()
	if !bytes.Equal(salt, saltA) || p != paramsA || sample != (Sample{Name: "K", Value: encA}) {
		t.Fatalf("Result = %x/%+v/%q, want the first value %x/%+v", salt, p, sample, saltA, paramsA)
	}

	for name, pair := range map[string][2]string{
		"salt disagreement":   {encA, encSaltB},
		"params disagreement": {encA, encParamsB},
	} {
		var s SaltScan
		if err := s.Add("K", pair[0]); err != nil {
			t.Fatalf("%s: first Add: %v", name, err)
		}
		if err := s.Add("K", pair[1]); err == nil {
			t.Fatalf("%s: disagreement must be an error", name)
		}
	}

	for _, v := range []string{"enc:v2:YWJj", "enc:v3:", sealV3(t, "s", make([]byte, keySize), make([]byte, saltSize), Argon2Params{3, 65536, 4})} {
		var s SaltScan
		if err := s.Add("K", v); err == nil {
			t.Fatalf("Add(%.24s) must be an error: a value this build cannot read", v)
		}
	}
}

func TestCheckReadable(t *testing.T) {
	key := make([]byte, 32)
	salt := make([]byte, SaltSize)
	enc, err := EncryptValue("secret", "K", key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"plain", "", enc} {
		if err := CheckReadable(v); err != nil {
			t.Errorf("CheckReadable(%q) = %v, want nil", v, err)
		}
	}
	// Truncating a valid value leaves too little payload to hold a salt.
	truncated := enc[:30]
	if err := CheckReadable(truncated); err == nil {
		t.Errorf("CheckReadable(truncated) = nil, want a parse error")
	}
	// A corrupted base64 tail fails decode.
	corrupted := enc[:len(enc)-1] + "!"
	if err := CheckReadable(corrupted); err == nil {
		t.Errorf("CheckReadable(corrupted) = nil, want a decode error")
	}
	if err := CheckReadable("enc:v2:YWJj"); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Errorf("CheckReadable(enc:v2) = %v, want unsupported encrypted value", err)
	}
	if err := CheckReadable(sealV3(t, "s", key, salt, Argon2Params{3, 65536, 4})); err == nil || !strings.Contains(err.Error(), "unsupported encrypted value") {
		t.Errorf("CheckReadable(enc:v3) = %v, want unsupported encrypted value", err)
	}
}

func TestIsEncrypted(t *testing.T) {
	if IsEncrypted("sk-ant-xxx") {
		t.Fatal("plain value reported as encrypted")
	}
	if IsEncrypted("enc:v1:YWJjZA==") {
		t.Fatal("enc:v1: is a dropped format and must not be reported as encrypted")
	}
	if IsEncrypted("enc:v2:YWJj") {
		t.Fatal("enc:v2: is a dropped format and must not be reported as encrypted")
	}
	if IsEncrypted("enc:v3:argon2id:3:65536:4:" + base64.StdEncoding.EncodeToString(make([]byte, 44))) {
		t.Fatal("enc:v3: is a dropped format and must not be reported as encrypted")
	}
	if v := "enc:v4:argon2id:3:262144:4:" + base64.StdEncoding.EncodeToString(make([]byte, 16+12+16)); !IsEncrypted(v) {
		t.Fatal("enc:v4: value must be recognized as encrypted")
	}
}

func TestDecodeKeyInvalid(t *testing.T) {
	if _, err := DecodeKey("!!!not-base64!!!"); err == nil {
		t.Fatal("invalid base64 should error")
	}
	if _, err := DecodeKey("dG9v"); err == nil { // too short
		t.Fatal("wrong-length key should error")
	}
}

func TestDeriveKeyDeterministic(t *testing.T) {
	salt := make([]byte, 16)
	key1, err := DeriveKey("hunter2", salt, CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	key2, err := DeriveKey("hunter2", salt, CurrentParams)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if !bytes.Equal(key1, key2) {
		t.Fatal("same passphrase+salt must derive the same key")
	}
	otherSalt := make([]byte, 16)
	otherSalt[0] = 1
	key3, _ := DeriveKey("hunter2", otherSalt, CurrentParams)
	if bytes.Equal(key1, key3) {
		t.Fatal("different salt must derive a different key")
	}
	key4, _ := DeriveKey("hunter3", salt, CurrentParams)
	if bytes.Equal(key1, key4) {
		t.Fatal("different passphrase must derive a different key")
	}
	if len(key1) != keySize {
		t.Fatalf("key length = %d, want %d", len(key1), keySize)
	}
}

// TestRetiredV3IsNotRead: enc:v3 values bound no key name, and no release
// reads them any more. Under the key that sealed them they are still refused,
// and the refusal is not a key problem, so it never asks for another key.
func TestRetiredV3IsNotRead(t *testing.T) {
	salt := make([]byte, 16)
	key := make([]byte, keySize)
	enc := sealV3(t, "secret", key, salt, Argon2Params{3, 65536, 4})
	if IsEncrypted(enc) {
		t.Fatal("an enc:v3 value must not read as encrypted")
	}
	if p := ForeignEncPrefix(enc); p != "enc:v3:" {
		t.Fatalf("ForeignEncPrefix = %q, want %q", p, "enc:v3:")
	}
	for _, name := range []string{"K", "ANY_NAME"} {
		plain, err := DecryptValue(enc, name, key)
		if err == nil {
			t.Fatalf("an enc:v3 value decrypted under %s to %q", name, plain)
		}
		var de *DecryptError
		if errors.As(err, &de) {
			t.Fatalf("a retired value is unreadable for every key, not a wrong-key failure: %v", err)
		}
	}
	if _, _, err := SaltFromValue(enc); err == nil {
		t.Fatal("SaltFromValue on a v3 value must error")
	}
}

func TestSaltFromValue(t *testing.T) {
	salt := []byte("0123456789abcdef")
	key := make([]byte, keySize)
	enc, err := EncryptValue("secret", "K", key, salt, CurrentParams)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	got, _, err := SaltFromValue(enc)
	if err != nil {
		t.Fatalf("salt from value: %v", err)
	}
	if !bytes.Equal(got, salt) {
		t.Fatalf("salt = %x, want %x", got, salt)
	}
	if _, _, err := SaltFromValue("enc:v1:AAAA"); err == nil {
		t.Fatal("SaltFromValue on a v1 value must error")
	}
	if _, _, err := SaltFromValue("plain"); err == nil {
		t.Fatal("SaltFromValue on plaintext must error")
	}
	if _, _, err := SaltFromValue("enc:v2:AAAA"); err == nil {
		t.Fatal("SaltFromValue on a v2 value must error")
	}
}

func TestEncryptValueWithParamsRejectsBadSaltLength(t *testing.T) {
	key := make([]byte, keySize)
	badSalts := [][]byte{
		make([]byte, 20), // too long
		{},               // non-nil but empty
		nil,
	}
	for _, salt := range badSalts {
		if _, err := EncryptValue("secret", "K", key, salt, CurrentParams); err == nil {
			t.Fatalf("EncryptValueWithParams with %d-byte salt must error", len(salt))
		}
	}
}

func TestKeyCacheRejectsInvalid(t *testing.T) {
	valid := NewKeyCache([]byte("0123456789abcdef"), make([]byte, keySize))
	wrongKey := valid
	wrongKey.Key = make([]byte, 16)
	wrongSalt := valid
	wrongSalt.Salt = make([]byte, 8)
	unknownVersion := valid
	unknownVersion.Version = 2

	cases := []struct {
		name string
		data []byte
	}{
		{"empty JSON object", []byte("{}")},
		{"truncated JSON", []byte(`{"v":1`)},
		{"wrong-length key", mustMarshalJSON(t, wrongKey)},
		{"wrong-length salt", mustMarshalJSON(t, wrongSalt)},
		{"unknown version", mustMarshalJSON(t, unknownVersion)},
	}
	for _, tc := range cases {
		t.Run("parse "+tc.name, func(t *testing.T) {
			if _, err := ParseKeyCache(tc.data); err == nil {
				t.Fatal("ParseKeyCache accepted invalid cache data")
			}
		})
	}

	// A well-formed cache must still parse.
	got, err := ParseKeyCache(mustMarshalJSON(t, valid))
	if err != nil {
		t.Fatalf("valid cache: %v", err)
	}
	if !bytes.Equal(got.Key, valid.Key) || !bytes.Equal(got.Salt, valid.Salt) {
		t.Fatal("valid cache round-trip mismatch")
	}
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestForeignEncPrefix(t *testing.T) {
	cases := map[string]string{
		"enc:v2:AAAA":                    "enc:v2:",
		"enc:v1:AAAA":                    "enc:v1:",
		"enc:v3:argon2id:3:65536:4:AAAA": "enc:v3:",
		"enc:v4:argon2id:3:65536:4:AAAA": "",
		"enc:v5:AAAA":                    "enc:v5:",
		"plaintext":                      "",
		"encrypt":                        "",
		"":                               "",
		"enc:":                           "enc:",
	}
	for v, want := range cases {
		if got := ForeignEncPrefix(v); got != want {
			t.Errorf("ForeignEncPrefix(%q) = %q, want %q", v, got, want)
		}
	}
	// No second colon: the echo is bounded so a long value never lands whole
	// in an error message.
	if got := ForeignEncPrefix("enc:short"); got != "enc:short" {
		t.Errorf("ForeignEncPrefix(short no-colon) = %q, want %q", got, "enc:short")
	}
	longVal := "enc:this-is-a-very-long-plaintext-secret"
	wantTruncated := "enc:this-is-a-ve..." // 16 bytes + "..."
	if got := ForeignEncPrefix(longVal); got != wantTruncated {
		t.Errorf("ForeignEncPrefix(long no-colon) = %q, want %q", got, wantTruncated)
	}
}

// TestForeignEncErrorNamesTheStepOfAnyOtherFormat: a release that reads an
// older format cannot write the current one, so whatever format the value is
// in, the two steps that work are the same — decrypt with a release that
// reads it, encrypt with this one — and they are a sentence, not a command.
func TestForeignEncErrorNamesTheStepOfAnyOtherFormat(t *testing.T) {
	err := ForeignEncError("enc:v2:")
	if err == nil {
		t.Fatal("ForeignEncError(enc:v2:) = nil")
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok || typed.Code != apperr.Config {
		t.Fatalf("err = %v (%T), want a refusal of the configuration class", err, err)
	}
	if got, want := typed.Msg, `unsupported encrypted value "enc:v2:"`; got != want {
		t.Errorf("fact = %q, want %q", got, want)
	}
	if typed.Hint.Run != nil {
		t.Errorf("the step must be a sentence, got a command: %v", typed.Hint.Run)
	}
	if got, want := typed.Hint.Text, "run enver decrypt with a release that reads that format, then enver encrypt with this build"; got != want {
		t.Errorf("step = %q, want %q", got, want)
	}
	if strings.Contains(err.Error()+" "+typed.Hint.Text, "compatible version") {
		t.Errorf("the refusal must not point at a version that cannot write the current format: %v, %s", err, typed.Hint.Text)
	}
}

// TestForeignEncErrorNamesTheRetiredFormatStep: a release that reads enc:v3
// cannot write enc:v4, so "re-encrypt with a compatible version" would send
// the reader in a circle. The enc:v3 refusal states the fact alone — the
// value it cannot read — and carries the two steps that work as its next
// step, a sentence since they are two and one of them is another release.
func TestForeignEncErrorNamesTheRetiredFormatStep(t *testing.T) {
	err := ForeignEncError("enc:v3:")
	if err == nil {
		t.Fatal("ForeignEncError(enc:v3:) = nil")
	}
	typed, ok := errors.AsType[*apperr.Error](err)
	if !ok || typed.Code != apperr.Config {
		t.Fatalf("err = %v (%T), want a refusal of the configuration class", err, err)
	}
	if got, want := typed.Msg, `unsupported encrypted value "enc:v3:"`; got != want {
		t.Errorf("fact = %q, want %q", got, want)
	}
	if typed.Hint.Run != nil {
		t.Errorf("the step must be a sentence, got a command: %v", typed.Hint.Run)
	}
	if got, want := typed.Hint.Text, "this enver version no longer reads enc:v3; run enver decrypt with an earlier release, then enver encrypt with this one"; got != want {
		t.Errorf("step = %q, want %q", got, want)
	}
	if strings.Contains(err.Error()+" "+typed.Hint.Text, "compatible version") {
		t.Errorf("the refusal must not point at a version that cannot write the current format: %v, %s", err, typed.Hint.Text)
	}
}

func TestParseHeaderErrorEchoBounded(t *testing.T) {
	// Test that attacker-controlled segments in malformed values don't leak
	// unbounded into error messages.
	longJunk := strings.Repeat("X", 40) // 40 chars, longer than the 16-byte bound
	malformed := fmt.Sprintf("enc:v4:argon2id:%s:65536:4:AAAA", longJunk)
	_, _, err := parseHeader(malformed)
	if err == nil {
		t.Fatal("malformed value with long t field should error")
	}
	errMsg := err.Error()
	// The error must not contain the full longJunk string.
	if strings.Contains(errMsg, longJunk) {
		t.Fatalf("error message contains unbounded attacker input: %q", errMsg)
	}
	// The error names the field and rejects the value without echoing it.
	if !strings.Contains(errMsg, "field t: invalid number") {
		t.Fatalf("error should name the field and its fault: %q", errMsg)
	}
	// Total error length should be bounded (significantly shorter than the input).
	if len(errMsg) > len(malformed) {
		t.Fatalf("error message (%d chars) longer than input (%d chars): %q", len(errMsg), len(malformed), errMsg)
	}
}

func TestEncodeKeyRoundTrip(t *testing.T) {
	key := make([]byte, keySize)
	for i := range key {
		key[i] = byte(i)
	}
	decoded, err := DecodeKey(EncodeKey(key))
	if err != nil {
		t.Fatalf("DecodeKey(EncodeKey(key)) failed: %v", err)
	}
	if !bytes.Equal(decoded, key) {
		t.Fatalf("round trip mismatch: got %v, want %v", decoded, key)
	}
}

// sealV3 writes a value in the retired format: the header this build writes,
// under the prefix enc:v3:, with no key name bound. Only tests use it, to
// check that such a value is refused.
func sealV3(t *testing.T, plain string, key, salt []byte, p Argon2Params) string {
	t.Helper()
	gcm, err := newGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	sealed := gcm.Seal(nil, nonce, []byte(plain), nil)
	payload := append(append(append([]byte{}, salt...), nonce...), sealed...)
	return fmt.Sprintf("enc:v3:argon2id:%d:%d:%d:%s", p.Time, p.Memory, p.Threads, base64.StdEncoding.EncodeToString(payload))
}

func TestValueIsBoundToItsKeyName(t *testing.T) {
	key := make([]byte, keySize)
	salt := make([]byte, saltSize)
	enc, err := EncryptValue("secret", "A", key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecryptValue(enc, "A", key); err != nil || got != "secret" {
		t.Fatalf("decrypt as A = %q, %v", got, err)
	}
	_, err = DecryptValue(enc, "B", key)
	var de *DecryptError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), "encrypted for a different key name") {
		t.Fatalf("decrypt as B = %v, want a DecryptError naming a different key name", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("the error leaks the value: %v", err)
	}
	// The secret mark is not part of the name.
	marked, err := EncryptValue("secret", "~A", key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A", "~A"} {
		if got, err := DecryptValue(marked, name, key); err != nil || got != "secret" {
			t.Fatalf("value written under ~A, decrypt as %s = %q, %v", name, got, err)
		}
	}
	// Case is part of the name on every OS: Api_Key reads as Api_Key only.
	mixed, err := EncryptValue("secret", "Api_Key", key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptValue(mixed, "Api_Key", key); err != nil {
		t.Fatalf("decrypt as Api_Key: %v", err)
	}
	if _, err := DecryptValue(mixed, "API_KEY", key); err == nil {
		t.Fatal("a value written for Api_Key must not read as API_KEY")
	}
}

func TestWrongKeyIsADecryptError(t *testing.T) {
	key, other := make([]byte, keySize), make([]byte, keySize)
	other[0] = 1
	salt := make([]byte, saltSize)
	// A value of the retired format is refused under its own key as well: the
	// failure is the format, not the key, so it must not pose as one.
	enc := mustEncrypt(t, "s", "K", key, salt)
	_, err := DecryptValue(enc, "K", other)
	var de *DecryptError
	if !errors.As(err, &de) {
		t.Fatalf("wrong key: %v, want a DecryptError", err)
	}
	if plain, err := DecryptValue(sealV3(t, "s", key, salt, Argon2Params{3, 65536, 4}), "K", key); err == nil {
		t.Fatalf("a retired value decrypted to %q", plain)
	}
}

func TestSampleOpens(t *testing.T) {
	key := make([]byte, keySize)
	enc := mustEncrypt(t, "s", "K", key, make([]byte, saltSize))
	if !(Sample{Name: "K", Value: enc}).Opens(key) {
		t.Fatal("the sample must open under its own name")
	}
	if (Sample{Name: "J", Value: enc}).Opens(key) {
		t.Fatal("the sample must not open under another name")
	}
}

func mustEncrypt(t *testing.T, plain, name string, key, salt []byte) string {
	t.Helper()
	enc, err := EncryptValue(plain, name, key, salt, CurrentParams)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}
