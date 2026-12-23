package spellbook_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"spell/internal/spellbook"
)

// TestParsePackKeysAcceptBase64StartingWith0x guards against a base64 encoded
// key whose random encoding happens to start with "0x" being forced into hex
// decoding. That made key generation flaky on about one key in 4096.
func TestParsePackKeysAcceptBase64StartingWith0x(t *testing.T) {
	// Base64 "0x" decodes to first byte 0xd3 and second byte 0x10..0x13.
	// Build keys with that prefix.
	pub := make([]byte, ed25519.PublicKeySize)
	pub[0] = 0xd3
	pub[1] = 0x10
	b64 := base64.StdEncoding.EncodeToString(pub)
	if b64[:2] != "0x" {
		t.Fatalf("test setup: expected base64 prefix 0x, got %q", b64[:4])
	}
	got, err := spellbook.ParsePackPublicKey(b64)
	if err != nil {
		t.Fatalf("ParsePackPublicKey(%q): %v", b64, err)
	}
	if string(got) != string(pub) {
		t.Fatal("parsed public key does not match input")
	}

	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 0xd3
	seed[1] = 0x10
	seedB64 := base64.StdEncoding.EncodeToString(seed)
	if seedB64[:2] != "0x" {
		t.Fatalf("test setup: expected seed base64 prefix 0x, got %q", seedB64[:4])
	}
	priv, err := spellbook.ParsePackPrivateKey(seedB64)
	if err != nil {
		t.Fatalf("ParsePackPrivateKey(%q): %v", seedB64, err)
	}
	if len(priv) != ed25519.PrivateKeySize {
		t.Fatalf("private key length %d, want %d", len(priv), ed25519.PrivateKeySize)
	}
	if string(priv.Seed()) != string(seed) {
		t.Fatal("parsed private key seed does not match input")
	}

	// Explicit prefixes must keep working.
	hexPub, err := spellbook.ParsePackPublicKey("hex:" + hexString(pub))
	if err != nil {
		t.Fatalf("hex: prefix: %v", err)
	}
	if string(hexPub) != string(pub) {
		t.Fatal("hex: public key mismatch")
	}
	zeroXPub, err := spellbook.ParsePackPublicKey("0x" + hexString(pub))
	if err != nil {
		t.Fatalf("0x prefix: %v", err)
	}
	if string(zeroXPub) != string(pub) {
		t.Fatal("0x public key mismatch")
	}
	// A base64: prefixed value starting with 0x must still be base64.
	explicitB64, err := spellbook.ParsePackPublicKey("base64:" + b64)
	if err != nil {
		t.Fatalf("base64: prefix: %v", err)
	}
	if string(explicitB64) != string(pub) {
		t.Fatal("base64: public key mismatch")
	}
}

// TestGeneratedKeyRoundTripRandomized generates many keys and verifies the
// base64 seed and public key always parse back, regardless of random prefix.
func TestGeneratedKeyRoundTripRandomized(t *testing.T) {
	for i := 0; i < 64; i++ {
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			t.Fatal(err)
		}
		priv := ed25519.NewKeyFromSeed(seed)
		pub := priv.Public().(ed25519.PublicKey)
		seedText := base64.StdEncoding.EncodeToString(seed)
		pubText := base64.StdEncoding.EncodeToString(pub)
		got, err := spellbook.ParsePackPrivateKey(seedText)
		if err != nil {
			t.Fatalf("iteration %d seed %q: %v", i, seedText[:6], err)
		}
		if string(got.Seed()) != string(seed) {
			t.Fatalf("iteration %d seed round trip mismatch", i)
		}
		gotPub, err := spellbook.ParsePackPublicKey(pubText)
		if err != nil {
			t.Fatalf("iteration %d pub %q: %v", i, pubText[:6], err)
		}
		if string(gotPub) != string(pub) {
			t.Fatalf("iteration %d pub round trip mismatch", i)
		}
	}
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, v := range b {
		out = append(out, digits[v>>4], digits[v&0x0f])
	}
	return string(out)
}
