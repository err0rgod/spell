// Command signpacks signs a pack manifest (packs.json) with an Ed25519
// private key and writes the detached base64 signature.
//
// Usage:
//
//	go run ./tools/signpacks spellbookdata/packs.json
//	go run ./tools/signpacks -key-file signing.key -stdout spellbookdata/packs.json
//	go run ./tools/signpacks -generate -key-file signing.key
//
// The private key is read from the SPELL_PACK_SIGNING_KEY environment variable
// (base64 or hex encoded 32-byte seed or 64-byte key, or PEM) unless
// -key-file points at a file containing the key in the same formats. The
// signing commands never print the key. By default the signature is written
// to <manifest>.sig; with -stdout it is written to standard output instead.
// The -generate flag creates a fresh key pair for operators setting up a
// release signing secret: with -key-file it writes the private seed to that
// file and prints only the public key formats; without -key-file it prints
// both as JSON for the operator to copy.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"spell/internal/spellbook"
)

// maxManifestBytes caps the manifest size accepted by signpacks, matching the
// install-time manifest limit.
const maxManifestBytes = 4 << 20

// loadSigningKey resolves the signing key text from keyFile when given, or
// from SPELL_PACK_SIGNING_KEY otherwise.
func loadSigningKey(keyFile string, getenv func(string) string) (string, error) {
	if strings.TrimSpace(keyFile) != "" {
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			return "", fmt.Errorf("read signing key file %s: %w", keyFile, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			return "", fmt.Errorf("signing key file %s is empty", keyFile)
		}
		return string(raw), nil
	}
	fromEnv := strings.TrimSpace(getenv(spellbook.PackSigningKeyEnv))
	if fromEnv == "" {
		return "", fmt.Errorf("no signing key configured: set %s or pass -key-file", spellbook.PackSigningKeyEnv)
	}
	return fromEnv, nil
}

// writeSignatureFile writes the signature atomically to path with owner-only
// permissions so partial output is never observed.
func writeSignatureFile(path, sig string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".sig-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrPermission) {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(sig + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(path)
		if renameErr := os.Rename(tmpPath, path); renameErr != nil {
			return err
		}
	}
	cleanup = false
	return nil
}

// generatedKey is the JSON output of -generate when no key file is given.
type generatedKey struct {
	PrivateKeySeedBase64 string `json:"private_key_seed_base64"`
	PublicKeyBase64      string `json:"public_key_base64"`
	PublicKeyHex         string `json:"public_key_hex"`
	PublicKeyPEM         string `json:"public_key_pem"`
}

// generateAndPrintKey creates an ephemeral Ed25519 key pair. When keyFile is
// set only the 32-byte private key seed is written there with owner-only
// permissions and the shareable public key formats go to stdout. Otherwise
// the private seed and public formats are printed together as JSON so the
// operator can copy the seed into the signing secret. Use -generate only on a
// trusted machine; never commit the private key.
func generateAndPrintKey(keyFile string, stdout, stderr io.Writer) error {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return fmt.Errorf("generate signing key: %w", err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	pemBlock, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return fmt.Errorf("encode public key: %w", err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pemBlock}))
	out := generatedKey{
		PrivateKeySeedBase64: base64.StdEncoding.EncodeToString(seed),
		PublicKeyBase64:      base64.StdEncoding.EncodeToString(pub),
		PublicKeyHex:         hex.EncodeToString(pub),
		PublicKeyPEM:         pemText,
	}
	if strings.TrimSpace(keyFile) != "" {
		if err := os.WriteFile(keyFile, []byte(out.PrivateKeySeedBase64+"\n"), 0o600); err != nil {
			return fmt.Errorf("write signing key file %s: %w", keyFile, err)
		}
		out.PrivateKeySeedBase64 = ""
		fmt.Fprintf(stderr, "wrote private key seed to %s (keep it secret, never commit it)\n", keyFile)
	} else {
		fmt.Fprintln(stderr, "generated signing key: keep private_key_seed_base64 secret and never commit it")
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// run executes the command with the given arguments and output streams.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("signpacks", flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFile := fs.String("key-file", "", "path to an Ed25519 private key file (overrides SPELL_PACK_SIGNING_KEY)")
	toStdout := fs.Bool("stdout", false, "write the signature to stdout instead of <manifest>.sig")
	generateKey := fs.Bool("generate", false, "generate a new Ed25519 signing key and print the public key formats")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: signpacks [-key-file path] [-stdout] <packs.json>\n")
		fmt.Fprintf(stderr, "       signpacks -generate [-key-file path]\n\n")
		fmt.Fprintf(stderr, "Signs the raw manifest bytes with an Ed25519 key and writes a base64 signature.\n")
		fmt.Fprintf(stderr, "The key comes from -key-file or %s and is never printed while signing.\n\nFlags:\n", spellbook.PackSigningKeyEnv)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *generateKey {
		if fs.NArg() != 0 {
			fs.Usage()
			return errors.New("-generate does not take a manifest path")
		}
		return generateAndPrintKey(*keyFile, stdout, stderr)
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("expected exactly one manifest path")
	}
	manifestPath := fs.Arg(0)
	info, err := os.Stat(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest %s: %w", manifestPath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("manifest %s is not a regular file", manifestPath)
	}
	if info.Size() > maxManifestBytes {
		return fmt.Errorf("manifest %s exceeds the %d byte limit", manifestPath, maxManifestBytes)
	}
	keyText, err := loadSigningKey(*keyFile, getenv)
	if err != nil {
		return err
	}
	priv, err := spellbook.ParsePackPrivateKey(keyText)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest %s: %w", manifestPath, err)
	}
	sig := spellbook.SignManifest(priv, raw)
	if sig == "" {
		return errors.New("sign manifest: invalid Ed25519 private key")
	}
	if *toStdout {
		_, err := fmt.Fprintln(stdout, sig)
		return err
	}
	outPath := manifestPath + ".sig"
	if err := writeSignatureFile(outPath, sig); err != nil {
		return fmt.Errorf("write signature %s: %w", outPath, err)
	}
	fmt.Fprintf(stderr, "wrote signature %s\n", outPath)
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "signpacks:", err)
		os.Exit(1)
	}
}
