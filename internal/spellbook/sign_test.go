package spellbook_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/spellbook"
	"spell/spellbookdata"
)

// newSignKey generates an ephemeral Ed25519 key pair for one test.
func newSignKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Ed25519 key: %v", err)
	}
	return pub, priv
}

// resetEmbeddedPackKey clears the embedded verification key for the duration
// of the test and restores it afterwards.
func resetEmbeddedPackKey(t *testing.T) {
	t.Helper()
	prev := spellbookdata.PackPublicKey
	spellbookdata.PackPublicKey = ""
	t.Cleanup(func() { spellbookdata.PackPublicKey = prev })
}

// writeSignedPackSource writes a pack source with packs.json and signs the raw
// manifest bytes with priv, writing packs.json.sig.
func writeSignedPackSource(t *testing.T, priv ed25519.PrivateKey, tools ...string) string {
	t.Helper()
	dir := writePackSource(t, tools...)
	raw, err := os.ReadFile(filepath.Join(dir, "packs.json"))
	if err != nil {
		t.Fatalf("read packs.json: %v", err)
	}
	sig := spellbook.SignManifest(priv, raw)
	if sig == "" {
		t.Fatal("SignManifest returned an empty signature")
	}
	if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte(sig+"\n"), 0o644); err != nil {
		t.Fatalf("write packs.json.sig: %v", err)
	}
	return dir
}

// servePackSource serves the files in dir over HTTP. Missing files return 404.
func servePackSource(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSignManifestRoundTrip(t *testing.T) {
	pub, priv := newSignKey(t)
	manifest := []byte("{\"schema_version\":1,\"packs\":[]}\n")
	sig := spellbook.SignManifest(priv, manifest)
	if sig == "" {
		t.Fatal("SignManifest returned empty string")
	}
	decoded, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatalf("signature is not standard base64: %v", err)
	}
	if len(decoded) != ed25519.SignatureSize {
		t.Fatalf("signature is %d bytes, want %d", len(decoded), ed25519.SignatureSize)
	}
	if err := spellbook.VerifyManifestSig(pub, manifest, sig); err != nil {
		t.Fatalf("VerifyManifestSig: %v", err)
	}
	// Surrounding whitespace and unpadded base64 are accepted.
	unpadded := base64.RawStdEncoding.EncodeToString(decoded)
	if err := spellbook.VerifyManifestSig(pub, manifest, "\n  "+unpadded+"  \n"); err != nil {
		t.Fatalf("VerifyManifestSig with whitespace and unpadded base64: %v", err)
	}
	if got := spellbook.SignManifest(nil, manifest); got != "" {
		t.Fatalf("SignManifest with a nil key returned %q", got)
	}
	if got := spellbook.SignManifest(ed25519.PrivateKey("short"), manifest); got != "" {
		t.Fatalf("SignManifest with a short key returned %q", got)
	}
}

func TestVerifyManifestSigRejectsTamperingAndWrongKeys(t *testing.T) {
	pub, priv := newSignKey(t)
	otherPub, otherPriv := newSignKey(t)
	manifest := []byte("{\"schema_version\":1,\"packs\":[]}\n")
	sig := spellbook.SignManifest(priv, manifest)
	sigRaw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("tampered manifest", func(t *testing.T) {
		tampered := append([]byte(nil), manifest...)
		tampered[len(tampered)-2] = ' '
		if err := spellbook.VerifyManifestSig(pub, tampered, sig); err == nil {
			t.Fatal("expected verification failure for tampered manifest")
		}
	})
	t.Run("tampered signature", func(t *testing.T) {
		tampered := append([]byte(nil), sigRaw...)
		tampered[len(tampered)-1] ^= 0x01
		bad := base64.StdEncoding.EncodeToString(tampered)
		if err := spellbook.VerifyManifestSig(pub, manifest, bad); err == nil {
			t.Fatal("expected verification failure for tampered signature")
		}
	})
	t.Run("wrong key", func(t *testing.T) {
		wrongSig := spellbook.SignManifest(otherPriv, manifest)
		if err := spellbook.VerifyManifestSig(pub, manifest, wrongSig); err == nil {
			t.Fatal("expected verification failure for signature from another key")
		}
		if err := spellbook.VerifyManifestSig(otherPub, manifest, sig); err == nil {
			t.Fatal("expected verification failure with another public key")
		}
	})
	t.Run("malformed inputs", func(t *testing.T) {
		cases := []struct {
			name string
			pub  ed25519.PublicKey
			sig  string
		}{
			{"empty signature", pub, ""},
			{"whitespace signature", pub, "  \n"},
			{"non base64 signature", pub, "not base64!!!"},
			{"short signature", pub, base64.StdEncoding.EncodeToString(sigRaw[:16])},
			{"long signature", pub, base64.StdEncoding.EncodeToString(append(append([]byte(nil), sigRaw...), 0))},
			{"short public key", ed25519.PublicKey(pub[:16]), sig},
			{"nil public key", nil, sig},
		}
		for _, tc := range cases {
			if err := spellbook.VerifyManifestSig(tc.pub, manifest, tc.sig); err == nil {
				t.Errorf("%s: expected verification error", tc.name)
			}
		}
	})
}

func TestParsePackPublicKey(t *testing.T) {
	pub, _ := newSignKey(t)
	pkix, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pkixPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkix})
	rawPEM := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PUBLIC KEY", Bytes: pub})
	hexLower := hex.EncodeToString(pub)
	b64 := base64.StdEncoding.EncodeToString(pub)

	valid := []struct {
		name string
		text string
	}{
		{"base64", b64},
		{"base64 unpadded", base64.RawStdEncoding.EncodeToString(pub)},
		{"base64 prefix", "base64:" + b64},
		{"base64 with newlines", b64[:20] + "\n" + b64[20:] + "\n"},
		{"hex lower", hexLower},
		{"hex upper", strings.ToUpper(hexLower)},
		{"hex 0x prefix", "0x" + hexLower},
		{"hex prefix", "hex:" + hexLower},
		{"PKIX PEM", string(pkixPEM)},
		{"raw public key PEM", string(rawPEM)},
		{"surrounding whitespace", "\n  " + b64 + "  \n"},
	}
	for _, tc := range valid {
		got, err := spellbook.ParsePackPublicKey(tc.text)
		if err != nil {
			t.Errorf("%s: parse failed: %v", tc.name, err)
			continue
		}
		if !bytes.Equal(got, pub) {
			t.Errorf("%s: parsed key does not match original", tc.name)
		}
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPKIX, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	invalid := []struct {
		name string
		text string
	}{
		{"empty", "   \n"},
		{"short base64", base64.StdEncoding.EncodeToString(pub[:16])},
		{"wrong hex length", hexLower[:32]},
		{"garbage", "this is definitely not a key"},
		{"prefix only base64", "base64:"},
		{"prefix only hex", "hex:"},
		{"0x only", "0x"},
		{"malformed PEM", "-----BEGIN PUBLIC KEY-----\nnot base64\n-----END PUBLIC KEY-----"},
		{"PEM trailing data", string(pkixPEM) + "trailing\n"},
		{"PEM wrong block type", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pkix}))},
		{"PEM non Ed25519 key", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ecPKIX}))},
		{"raw PEM wrong length", string(pem.EncodeToMemory(&pem.Block{Type: "ED25519 PUBLIC KEY", Bytes: pub[:16]}))},
	}
	for _, tc := range invalid {
		if _, err := spellbook.ParsePackPublicKey(tc.text); err == nil {
			t.Errorf("%s: expected parse error", tc.name)
		}
	}
}

func TestParsePackPrivateKey(t *testing.T) {
	pub, priv := newSignKey(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	seedPEM := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: priv.Seed()})
	fullPEM := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: priv})
	seedHex := hex.EncodeToString(priv.Seed())
	fullHex := hex.EncodeToString(priv)
	seedB64 := base64.StdEncoding.EncodeToString(priv.Seed())

	valid := []struct {
		name string
		text string
	}{
		{"seed base64", seedB64},
		{"seed base64 unpadded", base64.RawStdEncoding.EncodeToString(priv.Seed())},
		{"full key base64", base64.StdEncoding.EncodeToString(priv)},
		{"seed base64 prefix", "base64:" + seedB64},
		{"seed hex", seedHex},
		{"full key hex", fullHex},
		{"seed hex 0x", "0x" + seedHex},
		{"seed hex prefix", "hex:" + seedHex},
		{"PKCS8 PEM", string(pkcs8PEM)},
		{"raw seed PEM", string(seedPEM)},
		{"raw full key PEM", string(fullPEM)},
		{"surrounding whitespace", "\n " + seedHex + " \n"},
	}
	for _, tc := range valid {
		got, err := spellbook.ParsePackPrivateKey(tc.text)
		if err != nil {
			t.Errorf("%s: parse failed: %v", tc.name, err)
			continue
		}
		if !bytes.Equal(got, priv) {
			t.Errorf("%s: parsed key does not match original", tc.name)
		}
		if !bytes.Equal(got.Public().(ed25519.PublicKey), pub) {
			t.Errorf("%s: derived public key does not match original", tc.name)
		}
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	corruptFull := append(ed25519.PrivateKey(nil), priv...)
	corruptFull[len(corruptFull)-1] ^= 0x01
	invalid := []struct {
		name string
		text string
	}{
		{"empty", " \n"},
		{"seed too short", base64.StdEncoding.EncodeToString(priv.Seed()[:16])},
		{"seed too long", base64.StdEncoding.EncodeToString(append(append([]byte(nil), priv.Seed()...), 1))},
		{"garbage", "this is definitely not a key"},
		{"inconsistent full key", base64.StdEncoding.EncodeToString(corruptFull)},
		{"malformed PEM", "-----BEGIN " + "PRIVATE KEY-----\nnot base64\n-----END " + "PRIVATE KEY-----"},
		{"PEM trailing data", string(pkcs8PEM) + "trailing\n"},
		{"PEM wrong block type", string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: pkcs8}))},
		{"PEM non Ed25519 key", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecPKCS8}))},
		{"raw PEM wrong length", string(pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: priv.Seed()[:16]}))},
	}
	for _, tc := range invalid {
		_, err := spellbook.ParsePackPrivateKey(tc.text)
		if err == nil {
			t.Errorf("%s: expected parse error", tc.name)
			continue
		}
		if strings.Contains(err.Error(), tc.text) {
			t.Errorf("%s: error message leaked key material", tc.name)
		}
	}
}

func TestConfiguredPackPublicKeyResolution(t *testing.T) {
	envPub, _ := newSignKey(t)
	embeddedPub, _ := newSignKey(t)
	envText := base64.StdEncoding.EncodeToString(envPub)
	embeddedText := base64.StdEncoding.EncodeToString(embeddedPub)

	setEmbedded := func(t *testing.T, value string) {
		t.Helper()
		prev := spellbookdata.PackPublicKey
		spellbookdata.PackPublicKey = value
		t.Cleanup(func() { spellbookdata.PackPublicKey = prev })
	}

	t.Run("no key configured", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		got, err := spellbook.ConfiguredPackPublicKey()
		if err != nil || got != nil {
			t.Fatalf("ConfiguredPackPublicKey() = %v, %v; want nil, nil", got, err)
		}
	})
	t.Run("env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, envText)
		got, err := spellbook.ConfiguredPackPublicKey()
		if err != nil || !bytes.Equal(got, envPub) {
			t.Fatalf("ConfiguredPackPublicKey() = %v, %v; want env key", got, err)
		}
	})
	t.Run("env overrides embedded", func(t *testing.T) {
		setEmbedded(t, embeddedText)
		t.Setenv(spellbook.PackPublicKeyEnv, envText)
		got, err := spellbook.ConfiguredPackPublicKey()
		if err != nil || !bytes.Equal(got, envPub) {
			t.Fatalf("ConfiguredPackPublicKey() = %v, %v; want env key", got, err)
		}
	})
	t.Run("embedded key", func(t *testing.T) {
		setEmbedded(t, embeddedText)
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		got, err := spellbook.ConfiguredPackPublicKey()
		if err != nil || !bytes.Equal(got, embeddedPub) {
			t.Fatalf("ConfiguredPackPublicKey() = %v, %v; want embedded key", got, err)
		}
	})
	t.Run("malformed env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, "not a key")
		_, err := spellbook.ConfiguredPackPublicKey()
		if err == nil || !strings.Contains(err.Error(), spellbook.PackPublicKeyEnv) {
			t.Fatalf("expected malformed env key error mentioning %s, got %v", spellbook.PackPublicKeyEnv, err)
		}
	})
	t.Run("malformed embedded key", func(t *testing.T) {
		setEmbedded(t, "not a key")
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		if _, err := spellbook.ConfiguredPackPublicKey(); err == nil {
			t.Fatal("expected malformed embedded key error")
		}
	})
}

func TestOpenSourceLocalSignatureVerification(t *testing.T) {
	ctx := context.Background()
	pub, priv := newSignKey(t)
	_, wrongPriv := newSignKey(t)
	pubText := base64.StdEncoding.EncodeToString(pub)

	t.Run("valid signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		m, _, err := spellbook.OpenSource(ctx, dir, nil)
		if err != nil {
			t.Fatalf("OpenSource with valid signature: %v", err)
		}
		if _, ok := m.FindPack("git"); !ok {
			t.Fatal("git pack missing from verified manifest")
		}
	})
	t.Run("valid signature with hex env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, hex.EncodeToString(pub))
		dir := writeSignedPackSource(t, priv, "git")
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err != nil {
			t.Fatalf("OpenSource with hex env key: %v", err)
		}
	})
	t.Run("valid signature with embedded key", func(t *testing.T) {
		prev := spellbookdata.PackPublicKey
		spellbookdata.PackPublicKey = pubText
		t.Cleanup(func() { spellbookdata.PackPublicKey = prev })
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		dir := writeSignedPackSource(t, priv, "git")
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err != nil {
			t.Fatalf("OpenSource with embedded key: %v", err)
		}
	})
	t.Run("missing signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writePackSource(t, "git")
		_, _, err := spellbook.OpenSource(ctx, dir, nil)
		if err == nil || !strings.Contains(err.Error(), "packs.json.sig") {
			t.Fatalf("expected missing signature error, got %v", err)
		}
	})
	t.Run("bad signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, wrongPriv, "git")
		_, _, err := spellbook.OpenSource(ctx, dir, nil)
		if err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature verification error, got %v", err)
		}
	})
	t.Run("malformed signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte("not base64"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := spellbook.OpenSource(ctx, dir, nil)
		if err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature verification error, got %v", err)
		}
	})
	t.Run("tampered manifest with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		manifestPath := filepath.Join(dir, "packs.json")
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		// A trailing newline changes raw bytes without changing JSON meaning.
		if err := os.WriteFile(manifestPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err = spellbook.OpenSource(ctx, dir, nil)
		if err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature verification error for tampered manifest, got %v", err)
		}
	})
	t.Run("malformed env key fails closed", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, "not a key")
		dir := writeSignedPackSource(t, priv, "git")
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err == nil {
			t.Fatal("expected malformed public key error")
		}
	})
	t.Run("no key configured ignores signatures", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		// No signature file at all.
		dir := writePackSource(t, "git")
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err != nil {
			t.Fatalf("OpenSource without key and without signature: %v", err)
		}
		// A valid signature file is ignored.
		if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte(spellbook.SignManifest(priv, mustRead(t, filepath.Join(dir, "packs.json")))+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err != nil {
			t.Fatalf("OpenSource without key with valid signature: %v", err)
		}
		// A garbage signature file is ignored too.
		if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err != nil {
			t.Fatalf("OpenSource without key with garbage signature: %v", err)
		}
	})
	t.Run("signature verified before manifest parse", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "packs.json"), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err == nil || !strings.Contains(err.Error(), "packs.json.sig") {
			t.Fatalf("expected missing signature error before parse, got %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte("bad"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature error before parse, got %v", err)
		}
	})
}

func TestOpenSourceHTTPSignatureVerification(t *testing.T) {
	ctx := context.Background()
	pub, priv := newSignKey(t)
	_, wrongPriv := newSignKey(t)
	pubText := base64.StdEncoding.EncodeToString(pub)

	t.Run("valid signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		srv := servePackSource(t, dir)
		m, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client())
		if err != nil {
			t.Fatalf("OpenSource over HTTP with valid signature: %v", err)
		}
		if _, ok := m.FindPack("git"); !ok {
			t.Fatal("git pack missing from verified HTTP manifest")
		}
		if _, err := spellbook.FetchManifest(ctx, srv.URL, srv.Client()); err != nil {
			t.Fatalf("FetchManifest with valid signature: %v", err)
		}
	})
	t.Run("valid signature with embedded key", func(t *testing.T) {
		prev := spellbookdata.PackPublicKey
		spellbookdata.PackPublicKey = pubText
		t.Cleanup(func() { spellbookdata.PackPublicKey = prev })
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		dir := writeSignedPackSource(t, priv, "git")
		srv := servePackSource(t, dir)
		if _, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client()); err != nil {
			t.Fatalf("OpenSource over HTTP with embedded key: %v", err)
		}
	})
	t.Run("missing signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writePackSource(t, "git")
		srv := servePackSource(t, dir)
		_, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client())
		if err == nil || !strings.Contains(err.Error(), "packs.json.sig") {
			t.Fatalf("expected missing signature error, got %v", err)
		}
	})
	t.Run("bad signature with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, wrongPriv, "git")
		srv := servePackSource(t, dir)
		_, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client())
		if err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature verification error, got %v", err)
		}
		if _, err := spellbook.FetchManifest(ctx, srv.URL, srv.Client()); err == nil {
			t.Fatal("FetchManifest must fail for bad signature")
		}
	})
	t.Run("tampered manifest with env key", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		manifestPath := filepath.Join(dir, "packs.json")
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		srv := servePackSource(t, dir)
		_, _, err = spellbook.OpenSource(ctx, srv.URL, srv.Client())
		if err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected signature verification error for tampered manifest, got %v", err)
		}
	})
	t.Run("no key configured ignores signatures", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, "")
		dir := writePackSource(t, "git")
		srv := servePackSource(t, dir)
		if _, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client()); err != nil {
			t.Fatalf("OpenSource over HTTP without key and signature: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "packs.json.sig"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client()); err != nil {
			t.Fatalf("OpenSource over HTTP without key must ignore signature: %v", err)
		}
	})
	t.Run("signature server error fails", func(t *testing.T) {
		resetEmbeddedPackKey(t)
		t.Setenv(spellbook.PackPublicKeyEnv, pubText)
		dir := writeSignedPackSource(t, priv, "git")
		manifestRaw := mustRead(t, filepath.Join(dir, "packs.json"))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/packs.json":
				_, _ = w.Write(manifestRaw)
			case "/packs.json.sig":
				http.Error(w, "boom", http.StatusInternalServerError)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		if _, _, err := spellbook.OpenSource(ctx, srv.URL, srv.Client()); err == nil {
			t.Fatal("expected error when packs.json.sig returns HTTP 500")
		}
	})
}

// mustRead reads a file or fails the test.
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}
