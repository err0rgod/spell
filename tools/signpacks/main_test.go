package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// testKeyPair generates an ephemeral Ed25519 key pair for one test.
func testKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return pub, priv
}

// writeTestManifest writes a minimal manifest file and returns its path.
func writeTestManifest(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "packs.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return path
}

func TestSignAndVerifyWithEnvKey(t *testing.T) {
	pub, priv := testKeyPair(t)
	manifest := writeTestManifest(t, `{"schema_version":1,"packs":[]}`+"\n")
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	var stdout, stderr bytes.Buffer
	env := func(name string) string {
		if name == spellbook.PackSigningKeyEnv {
			return seed
		}
		return ""
	}
	if err := run([]string{manifest}, env, &stdout, &stderr); err != nil {
		t.Fatalf("run: %v", err)
	}
	sigPath := manifest + ".sig"
	raw, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatalf("read signature: %v", err)
	}
	manifestBytes, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := spellbook.VerifyManifestSig(pub, manifestBytes, string(raw)); err != nil {
		t.Fatalf("verify signature: %v", err)
	}
	if strings.Contains(stdout.String()+stderr.String(), seed) {
		t.Fatal("tool output must never contain the signing key")
	}
}

func TestSignStdoutWithKeyFile(t *testing.T) {
	pub, priv := testKeyPair(t)
	manifest := writeTestManifest(t, `{"schema_version":1,"packs":[]}`+"\n")
	keyPath := filepath.Join(t.TempDir(), "signing.key")
	keyHex := hex.EncodeToString(priv.Seed())
	if err := os.WriteFile(keyPath, []byte(keyHex+"\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	var stdout, stderr bytes.Buffer
	env := func(string) string { return "" }
	if err := run([]string{"-key-file", keyPath, "-stdout", manifest}, env, &stdout, &stderr); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(manifest + ".sig"); err == nil {
		t.Fatal("-stdout must not write <manifest>.sig")
	}
	manifestBytes, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := spellbook.VerifyManifestSig(pub, manifestBytes, strings.TrimSpace(stdout.String())); err != nil {
		t.Fatalf("verify signature: %v", err)
	}
	if strings.Contains(stdout.String()+stderr.String(), keyHex) {
		t.Fatal("tool output must never contain the signing key")
	}
}

func TestSignRequiresKey(t *testing.T) {
	manifest := writeTestManifest(t, `{"schema_version":1,"packs":[]}`+"\n")
	var stdout, stderr bytes.Buffer
	err := run([]string{manifest}, func(string) string { return "" }, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), spellbook.PackSigningKeyEnv) {
		t.Fatalf("expected missing key error, got %v", err)
	}
	if _, err := os.Stat(manifest + ".sig"); err == nil {
		t.Fatal("signature file must not be written without a key")
	}
}

func TestSignRejectsBadKeyWithoutLeakingIt(t *testing.T) {
	manifest := writeTestManifest(t, `{"schema_version":1,"packs":[]}`+"\n")
	badKey := base64.StdEncoding.EncodeToString([]byte("too short secret"))
	var stdout, stderr bytes.Buffer
	env := func(string) string { return badKey }
	err := run([]string{manifest}, env, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected error for invalid key")
	}
	if strings.Contains(err.Error(), badKey) || strings.Contains(err.Error(), "too short secret") {
		t.Fatal("error must not contain key material")
	}
}

func TestRunRejectsWrongArguments(t *testing.T) {
	_, priv := testKeyPair(t)
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	env := func(string) string { return seed }
	var stdout, stderr bytes.Buffer
	if err := run(nil, env, &stdout, &stderr); err == nil {
		t.Fatal("expected error without manifest path")
	}
	if err := run([]string{"a.json", "b.json"}, env, &stdout, &stderr); err == nil {
		t.Fatal("expected error with two manifest paths")
	}
	if err := run([]string{"-generate", "a.json"}, env, &stdout, &stderr); err == nil {
		t.Fatal("expected error for -generate with a manifest path")
	}
}

func TestGenerateKeyRoundTrip(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "generated.key")
	var stdout, stderr bytes.Buffer
	env := func(string) string { return "" }
	if err := run([]string{"-generate", "-key-file", keyPath}, env, &stdout, &stderr); err != nil {
		t.Fatalf("generate: %v", err)
	}
	var out generatedKey
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("parse generated output: %v", err)
	}
	if out.PrivateKeySeedBase64 != "" {
		t.Fatal("-generate -key-file must not print the private key")
	}
	// The written key file must sign manifests verifiable by the printed key.
	manifest := writeTestManifest(t, `{"schema_version":1,"packs":[]}`+"\n")
	var signOut, signErr bytes.Buffer
	if err := run([]string{"-key-file", keyPath, "-stdout", manifest}, env, &signOut, &signErr); err != nil {
		t.Fatalf("sign with generated key: %v", err)
	}
	pub, err := spellbook.ParsePackPublicKey(out.PublicKeyBase64)
	if err != nil {
		t.Fatalf("parse generated public key: %v", err)
	}
	manifestBytes, _ := os.ReadFile(manifest)
	if err := spellbook.VerifyManifestSig(pub, manifestBytes, strings.TrimSpace(signOut.String())); err != nil {
		t.Fatalf("verify generated signature: %v", err)
	}
	// Without -key-file the private seed is printed together with the public
	// key for the operator to copy into the signing secret.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"-generate"}, env, &stdout, &stderr); err != nil {
		t.Fatalf("generate to stdout: %v", err)
	}
	var printed generatedKey
	if err := json.Unmarshal(stdout.Bytes(), &printed); err != nil {
		t.Fatalf("parse printed key: %v", err)
	}
	priv, err := spellbook.ParsePackPrivateKey(printed.PrivateKeySeedBase64)
	if err != nil {
		t.Fatalf("parse printed private key: %v", err)
	}
	pub2, err := spellbook.ParsePackPublicKey(printed.PublicKeyBase64)
	if err != nil {
		t.Fatalf("parse printed public key: %v", err)
	}
	if err := spellbook.VerifyManifestSig(pub2, manifestBytes, spellbook.SignManifest(priv, manifestBytes)); err != nil {
		t.Fatalf("verify printed pair: %v", err)
	}
}
