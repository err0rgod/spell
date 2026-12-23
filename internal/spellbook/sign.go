package spellbook

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"spell/spellbookdata"
)

// PackPublicKeyEnv overrides the embedded manifest verification key. The value
// is a base64 (raw 32 bytes), hex, or PEM encoded Ed25519 public key.
const PackPublicKeyEnv = "SPELL_PACK_PUBLIC_KEY"

// PackSigningKeyEnv is the environment variable that tools/signpacks reads for
// the Ed25519 private key when no key file is given.
const PackSigningKeyEnv = "SPELL_PACK_SIGNING_KEY"

// maxSignatureBytes caps the size of a detached packs.json.sig file. A base64
// encoded Ed25519 signature is 88 characters, so this leaves room for
// whitespace and line wrapping without allowing unbounded reads.
const maxSignatureBytes = 4096

// SignManifest returns the standard base64 encoding of the Ed25519 signature
// over the raw manifest bytes. It returns an empty string when priv is not a
// valid Ed25519 private key, so callers never panic on untrusted input.
func SignManifest(priv ed25519.PrivateKey, manifest []byte) string {
	if len(priv) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest))
}

// VerifyManifestSig verifies a base64-encoded detached Ed25519 signature over
// the raw manifest bytes. Whitespace around the signature is ignored and
// unpadded standard base64 is accepted. It returns a descriptive error when
// the key, encoding, length, or signature is invalid.
func VerifyManifestSig(pub ed25519.PublicKey, manifest []byte, sigB64 string) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid Ed25519 public key length %d (expected %d)", len(pub), ed25519.PublicKeySize)
	}
	sig, err := decodeSignature(sigB64)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, manifest, sig) {
		return errors.New("manifest signature does not match the manifest or public key")
	}
	return nil
}

// decodeSignature decodes a base64 detached signature and checks its length.
func decodeSignature(sigB64 string) ([]byte, error) {
	trimmed := strings.TrimSpace(sigB64)
	if trimmed == "" {
		return nil, errors.New("manifest signature is empty")
	}
	sig, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		sig, err = base64.RawStdEncoding.DecodeString(trimmed)
	}
	if err != nil {
		return nil, fmt.Errorf("manifest signature is not valid base64: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("manifest signature is %d bytes (expected %d)", len(sig), ed25519.SignatureSize)
	}
	return sig, nil
}

// ParsePackPublicKey parses an Ed25519 public key from base64 (raw 32 bytes,
// padded or unpadded), hex (64 characters, optional 0x prefix), base64: or hex:
// prefixes, a PEM "PUBLIC KEY" block (PKIX SubjectPublicKeyInfo), or a PEM
// "ED25519 PUBLIC KEY" block containing the raw 32 bytes.
func ParsePackPublicKey(text string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return nil, errors.New("pack public key is empty")
	}
	if strings.HasPrefix(s, "-----BEGIN") {
		block, rest := pem.Decode([]byte(s))
		if block == nil {
			return nil, errors.New("pack public key is not a valid PEM block")
		}
		if strings.TrimSpace(string(rest)) != "" {
			return nil, errors.New("unexpected data after PEM public key block")
		}
		switch block.Type {
		case "PUBLIC KEY":
			key, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse PKIX public key: %w", err)
			}
			pub, ok := key.(ed25519.PublicKey)
			if !ok {
				return nil, fmt.Errorf("public key has type %T, expected Ed25519", key)
			}
			if len(pub) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("Ed25519 public key is %d bytes (expected %d)", len(pub), ed25519.PublicKeySize)
			}
			out := make(ed25519.PublicKey, ed25519.PublicKeySize)
			copy(out, pub)
			return out, nil
		case "ED25519 PUBLIC KEY":
			if len(block.Bytes) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("Ed25519 public key is %d bytes (expected %d)", len(block.Bytes), ed25519.PublicKeySize)
			}
			out := make(ed25519.PublicKey, ed25519.PublicKeySize)
			copy(out, block.Bytes)
			return out, nil
		default:
			return nil, fmt.Errorf("unsupported PEM public key block type %q", block.Type)
		}
	}
	raw, err := decodeEncodedKey(s, "public key", ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePackPrivateKey parses an Ed25519 private key from base64 or hex (a
// 32-byte seed or a 64-byte full key), a PEM "PRIVATE KEY" block (PKCS8), or
// a PEM "ED25519 PRIVATE KEY" block containing raw seed or key bytes. Error
// messages never include the key material.
func ParsePackPrivateKey(text string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return nil, errors.New("pack signing key is empty")
	}
	if strings.HasPrefix(s, "-----BEGIN") {
		block, rest := pem.Decode([]byte(s))
		if block == nil {
			return nil, errors.New("pack signing key is not a valid PEM block")
		}
		if strings.TrimSpace(string(rest)) != "" {
			return nil, errors.New("unexpected data after PEM signing key block")
		}
		switch block.Type {
		case "PRIVATE KEY":
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse PKCS8 private key: %w", err)
			}
			priv, ok := key.(ed25519.PrivateKey)
			if !ok {
				return nil, fmt.Errorf("private key has type %T, expected Ed25519", key)
			}
			return normalizePrivateKey(priv)
		case "ED25519 PRIVATE KEY":
			switch len(block.Bytes) {
			case ed25519.SeedSize:
				return ed25519.NewKeyFromSeed(block.Bytes), nil
			case ed25519.PrivateKeySize:
				return normalizePrivateKey(ed25519.PrivateKey(block.Bytes))
			default:
				return nil, fmt.Errorf("Ed25519 private key is %d bytes (expected %d or %d)", len(block.Bytes), ed25519.SeedSize, ed25519.PrivateKeySize)
			}
		default:
			return nil, fmt.Errorf("unsupported PEM signing key block type %q", block.Type)
		}
	}
	raw, err := decodeEncodedKey(s, "private key", ed25519.SeedSize, ed25519.PrivateKeySize)
	if err != nil {
		return nil, err
	}
	if len(raw) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(raw), nil
	}
	return normalizePrivateKey(ed25519.PrivateKey(raw))
}

// normalizePrivateKey validates that the public half of a full Ed25519
// private key matches its seed and returns a copy of the key.
func normalizePrivateKey(priv ed25519.PrivateKey) (ed25519.PrivateKey, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("Ed25519 private key is %d bytes (expected %d or %d)", len(priv), ed25519.SeedSize, ed25519.PrivateKeySize)
	}
	derived := ed25519.NewKeyFromSeed(priv[:ed25519.SeedSize])
	if !bytes.Equal(derived[ed25519.SeedSize:], priv[ed25519.SeedSize:]) {
		return nil, errors.New("Ed25519 private key public half does not match its seed")
	}
	return derived, nil
}

// decodeEncodedKey decodes a base64 or hex key string and requires the result
// to match one of the allowed raw byte sizes. Input may carry an explicit
// "base64:" or "hex:" prefix. A bare "0x" prefix is only treated as hex when
// the remainder is a valid hex key of the expected length, because an
// unmarked base64 encoded key can legitimately start with the characters "0x".
func decodeEncodedKey(text, kind string, sizes ...int) ([]byte, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return nil, fmt.Errorf("pack %s is empty", kind)
	}
	format := ""
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "base64:"):
		format = "base64"
		s = strings.TrimSpace(s[len("base64:"):])
	case strings.HasPrefix(lower, "hex:"):
		format = "hex"
		s = strings.TrimSpace(s[len("hex:"):])
	}
	if s == "" {
		return nil, fmt.Errorf("pack %s is empty", kind)
	}
	if format == "hex" {
		raw, err := hex.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("pack %s is not valid hex: %w", kind, err)
		}
		if err := checkKeySize(raw, kind, sizes); err != nil {
			return nil, err
		}
		return raw, nil
	}
	if format == "" {
		if raw, ok := tryDecodeHexKey(s, kind, sizes); ok {
			return raw, nil
		}
	}
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	var raw []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		raw, err = enc.DecodeString(compact)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("pack %s is not valid hex or base64: %w", kind, err)
	}
	if err := checkKeySize(raw, kind, sizes); err != nil {
		return nil, err
	}
	return raw, nil
}

// tryDecodeHexKey attempts to decode s as a hex encoded key, with or without
// a leading "0x" marker. It reports false unless the result decodes cleanly
// and matches one of the allowed raw byte sizes, so callers can fall back to
// base64 decoding when the string merely happens to start with "0x".
func tryDecodeHexKey(s, kind string, sizes []int) ([]byte, bool) {
	candidate := s
	if strings.HasPrefix(candidate, "0x") || strings.HasPrefix(candidate, "0X") {
		candidate = candidate[2:]
	}
	if candidate == "" || !matchesHexLength(candidate, sizes) {
		return nil, false
	}
	raw, err := hex.DecodeString(candidate)
	if err != nil {
		return nil, false
	}
	if checkKeySize(raw, kind, sizes) != nil {
		return nil, false
	}
	return raw, true
}

// matchesHexLength reports whether s has exactly twice the length of one of
// the allowed raw key sizes, so it can be treated as a hex encoded key.
func matchesHexLength(s string, sizes []int) bool {
	for _, size := range sizes {
		if len(s) == size*2 {
			return true
		}
	}
	return false
}

// checkKeySize verifies that raw matches one of the allowed key sizes.
func checkKeySize(raw []byte, kind string, sizes []int) error {
	for _, size := range sizes {
		if len(raw) == size {
			return nil
		}
	}
	if len(sizes) == 1 {
		return fmt.Errorf("Ed25519 %s is %d bytes (expected %d)", kind, len(raw), sizes[0])
	}
	return fmt.Errorf("Ed25519 %s is %d bytes (expected %d or %d)", kind, len(raw), sizes[0], sizes[1])
}

// ConfiguredPackPublicKey returns the Ed25519 public key used to verify the
// pack manifest signature, or nil when signature verification is disabled.
// SPELL_PACK_PUBLIC_KEY overrides the embedded spellbookdata.PackPublicKey
// value. A malformed configured key is an error so verification fails closed.
func ConfiguredPackPublicKey() (ed25519.PublicKey, error) {
	if raw := strings.TrimSpace(os.Getenv(PackPublicKeyEnv)); raw != "" {
		pub, err := ParsePackPublicKey(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", PackPublicKeyEnv, err)
		}
		return pub, nil
	}
	if raw := strings.TrimSpace(spellbookdata.PackPublicKey); raw != "" {
		pub, err := ParsePackPublicKey(raw)
		if err != nil {
			return nil, fmt.Errorf("embedded pack public key: %w", err)
		}
		return pub, nil
	}
	return nil, nil
}

// verifyManifestSignature applies the configured verification policy to one
// manifest. When pub is nil verification is disabled and the signature is
// ignored. When pub is set the signature must be present and valid.
func verifyManifestSignature(pub ed25519.PublicKey, manifest []byte, sigB64 string, present bool, source string) error {
	if pub == nil {
		return nil
	}
	if !present {
		return fmt.Errorf("pack manifest signature is required because a public key is configured, but %s does not provide packs.json.sig", source)
	}
	if err := VerifyManifestSig(pub, manifest, sigB64); err != nil {
		return fmt.Errorf("pack manifest signature verification failed for %s: %w", source, err)
	}
	return nil
}

// fetchPackSignatureHTTP downloads packs.json.sig from a source base URL. A 404
// response reports the signature as absent rather than an error.
func fetchPackSignatureHTTP(ctx context.Context, hc *http.Client, baseURL string) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/packs.json.sig", nil)
	if err != nil {
		return "", false, fmt.Errorf("build manifest signature request: %w", err)
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("User-Agent", "spell-packs/1")
	resp, err := hc.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("HTTP %d from %s/packs.json.sig", resp.StatusCode, baseURL)
	}
	raw, err := readLimited(resp.Body, maxSignatureBytes)
	if err != nil {
		return "", false, fmt.Errorf("read manifest signature: %w", err)
	}
	return string(raw), true, nil
}

// readLocalPackSignature reads packs.json.sig from a local source directory. A
// missing file reports the signature as absent rather than an error.
func readLocalPackSignature(dir string) (string, bool, error) {
	f, err := os.Open(filepath.Join(dir, "packs.json.sig"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read packs source signature: %w", err)
	}
	defer f.Close()
	raw, err := readLimited(f, maxSignatureBytes)
	if err != nil {
		return "", false, fmt.Errorf("read packs source signature: %w", err)
	}
	return string(raw), true, nil
}
