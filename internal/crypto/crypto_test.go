package crypto

import (
	"path/filepath"
	"testing"
)

func TestBase58CheckAndKeys(t *testing.T) {
	kp, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	addr := kp.Address()
	parsed, err := ParseAddress(addr.String())
	if err != nil {
		t.Fatalf("ParseAddress failed: %v", err)
	}
	if parsed != addr {
		t.Fatalf("address mismatch: %x != %x", parsed, addr)
	}
	// Corrupt last character to verify checksum rejection.
	bad := addr.String()
	last := byte('1')
	if bad[len(bad)-1] == '1' {
		last = '2'
	}
	bad = bad[:len(bad)-1] + string(last)
	if _, err := ParseAddress(bad); err == nil {
		t.Fatal("expected checksum error on mutated address")
	}

	digest := SHA256([]byte("test-payload"))
	sig, err := kp.Sign(digest)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifySignature(kp.CompressedPubKey(), digest, sig) {
		t.Fatal("valid low-S signature failed verification")
	}
	// BIP-62 / EIP-2 malleability protection: flipping s -> N-s MUST be rejected.
	malleable := FlipSignatureMalleable(sig)
	if VerifySignature(kp.CompressedPubKey(), digest, malleable) {
		t.Fatal("high-S malleable signature was erroneously accepted")
	}
	digest[0] ^= 0xff
	if VerifySignature(kp.CompressedPubKey(), digest, sig) {
		t.Fatal("tampered digest should fail verification")
	}
}

func TestWalletEncryptedRoundTrip(t *testing.T) {
	kp, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alice.wallet.json")
	if err := SaveWallet(path, kp, "secret-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWallet(path, "wrong-pass"); err == nil {
		t.Fatal("expected decryption failure with wrong passphrase")
	}
	loaded, err := LoadWallet(path, "secret-pass")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Address() != kp.Address() {
		t.Fatal("loaded key mismatch")
	}
}

func TestMidstateExactEquivalence(t *testing.T) {
	var msg [116]byte
	for i := range msg {
		msg[i] = byte(i * 37)
	}
	var c0 [64]byte
	copy(c0[:], msg[:64])
	ms := NewMidstate(c0)
	mh := NewMidstateHasher(ms)

	for nonce := 0; nonce < 64; nonce++ {
		msg[112] = byte(nonce)
		want := DoubleSHA256(msg[:])
		got := mh.DoubleHashTail(msg[64:])
		if got != want {
			t.Fatalf("nonce %d: midstate %s != full %s", nonce, got, want)
		}
	}
}
