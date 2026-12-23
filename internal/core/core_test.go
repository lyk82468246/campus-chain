package core

import (
	"testing"

	"campus-chain/internal/crypto"
)

func TestHeaderExact116BytesAndMidstate(t *testing.T) {
	h := BlockHeader{
		Version:    ProtocolVersion,
		Network:    NetworkMagic,
		Height:     42,
		PrevHash:   crypto.SHA256([]byte("prev")),
		MerkleRoot: crypto.SHA256([]byte("merkle")),
		StateRoot:  crypto.SHA256([]byte("state")),
		Timestamp:  1735000100,
		Bits:       0x1f0fffff,
		Nonce:      99999,
	}
	raw := h.EncodeBytes()
	if len(raw) != 116 {
		t.Fatalf("expected 116-byte header, got %d", len(raw))
	}
	decoded, err := DecodeHeader(raw[:])
	if err != nil || decoded != h {
		t.Fatalf("header decode mismatch: %v", err)
	}
	c0, tail := h.SplitChunks()
	mh := crypto.NewMidstateHasher(crypto.NewMidstate(c0))
	if mh.DoubleHashTail(tail[:]) != h.Hash() {
		t.Fatal("midstate header hash mismatch")
	}
}

func TestMerkleProofAllSizesAndAntiMalleability(t *testing.T) {
	for n := 1; n <= 19; n++ {
		hashes := make([]crypto.Hash, n)
		for i := 0; i < n; i++ {
			hashes[i] = crypto.SHA256([]byte{byte(i), byte(n)})
		}
		root := ComputeMerkleRoot(hashes)
		for i := 0; i < n; i++ {
			proof, err := BuildMerkleProof(hashes, i)
			if err != nil {
				t.Fatalf("n=%d i=%d: %v", n, i, err)
			}
			encoded := proof.MarshalBinary()
			decoded, err := UnmarshalMerkleProof(encoded)
			if err != nil {
				t.Fatalf("proof decode: %v", err)
			}
			if !VerifyMerkleProof(hashes[i], decoded, root) {
				t.Fatalf("n=%d i=%d: valid proof failed", n, i)
			}
			fake := hashes[i]
			fake[0] ^= 1
			if VerifyMerkleProof(fake, decoded, root) {
				t.Fatalf("n=%d i=%d: tampered tx passed proof", n, i)
			}
		}
	}
	// Anti-CVE-2012-2459: [A, B, C] must NOT have the same root as [A, B, C, C].
	a := crypto.SHA256([]byte("A"))
	b := crypto.SHA256([]byte("B"))
	c := crypto.SHA256([]byte("C"))
	if ComputeMerkleRoot([]crypto.Hash{a, b, c}) == ComputeMerkleRoot([]crypto.Hash{a, b, c, c}) {
		t.Fatal("merkle tree vulnerable to tail-duplication malleability")
	}
}

func TestTransactionAndBlockBinaryCodec(t *testing.T) {
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	tx, err := NewTransfer(alice, bob.Address(), 1200, 15, 0, 1735000010)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.ValidateStateless(); err != nil {
		t.Fatalf("valid transfer rejected: %v", err)
	}
	cb := NewCoinbase(alice.Address(), 1, BlockReward+15, 1735000010)
	blk := Block{
		Header: BlockHeader{
			Version:    ProtocolVersion,
			Network:    NetworkMagic,
			Height:     1,
			PrevHash:   crypto.SHA256([]byte("gen")),
			MerkleRoot: ComputeMerkleRoot([]crypto.Hash{cb.Hash(), tx.Hash()}),
			StateRoot:  crypto.SHA256([]byte("state")),
			Timestamp:  1735000010,
			Bits:       0x1f0fffff,
			Nonce:      7,
		},
		Transactions: []Transaction{cb, tx},
	}
	raw := blk.MarshalBinary()
	parsed, err := UnmarshalBlock(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Hash() != blk.Hash() || len(parsed.Transactions) != 2 {
		t.Fatal("block binary round-trip mismatch")
	}
}
