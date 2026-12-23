package state

import (
	"math/rand"
	"testing"

	"campus-chain/internal/crypto"
)

func TestSMTInclusionNonInclusionAndOrderIndependence(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	addrs := make([]crypto.Address, 60)
	for i := range addrs {
		for j := range addrs[i] {
			addrs[i][j] = byte(rng.Intn(256))
		}
	}

	// Empty tree non-inclusion proof
	empty := NewSMT()
	acc, proof := empty.Prove(addrs[0])
	if !acc.IsEmpty() || !VerifyStateProof(addrs[0], acc, proof, EmptyRoot()) {
		t.Fatal("empty tree non-inclusion failed")
	}

	// Populate first 40 accounts in forward order and reverse order -> must yield identical StateRoot!
	s1 := NewSMT()
	s2 := NewSMT()
	for i := 0; i < 40; i++ {
		s1.Set(addrs[i], AccountState{Balance: uint64(i+1) * 100, Nonce: uint64(i)})
	}
	for i := 39; i >= 0; i-- {
		s2.Set(addrs[i], AccountState{Balance: uint64(i+1) * 100, Nonce: uint64(i)})
	}
	if s1.Root() != s2.Root() {
		t.Fatalf("SMT root depends on insertion order: %s != %s", s1.Root(), s2.Root())
	}

	root := s1.Root()
	// Verify inclusion for all 40 present accounts, and reject forged balances!
	for i := 0; i < 40; i++ {
		got, p := s1.Prove(addrs[i])
		raw := p.MarshalBinary()
		p2, err := UnmarshalStateProof(raw)
		if err != nil {
			t.Fatalf("proof decode failed: %v", err)
		}
		if !VerifyStateProof(addrs[i], got, p2, root) {
			t.Fatalf("inclusion proof failed for account %d", i)
		}
		forged := got
		forged.Balance += 1
		if VerifyStateProof(addrs[i], forged, p2, root) {
			t.Fatalf("forged balance erroneously passed proof for account %d", i)
		}
	}

	// Verify non-inclusion for 20 absent accounts!
	for i := 40; i < 60; i++ {
		got, p := s1.Prove(addrs[i])
		if !got.IsEmpty() {
			t.Fatalf("expected empty account %d", i)
		}
		if !VerifyStateProof(addrs[i], got, p, root) {
			t.Fatalf("non-inclusion proof failed for account %d", i)
		}
		if VerifyStateProof(addrs[i], AccountState{Balance: 1}, p, root) {
			t.Fatalf("forged balance passed non-inclusion proof for account %d", i)
		}
	}

	// Deleting all accounts must restore exact EmptyRoot!
	for i := 0; i < 40; i++ {
		s1.Set(addrs[i], AccountState{})
	}
	if s1.Root() != EmptyRoot() {
		t.Fatalf("after deleting all accounts, root %s != EmptyRoot %s", s1.Root(), EmptyRoot())
	}
}

func TestSMTParallelBatchMatchesSequential(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	seq := NewSMT()
	par := NewSMT()

	// Seed 20 initial accounts, then apply a 300-account mixed insert/update/delete batch.
	initBatch := make(map[crypto.Address]AccountState)
	addrs := make([]crypto.Address, 320)
	for i := range addrs {
		for j := range addrs[i] {
			addrs[i][j] = byte(rng.Intn(256))
		}
		if i < 20 {
			initBatch[addrs[i]] = AccountState{Balance: uint64(i+1) * 50, Nonce: 1}
		}
	}
	seq = seq.ApplyBatch(initBatch)
	par = par.ApplyBatchCoW(initBatch, 4)
	if seq.Root() != par.Root() || seq.AccountCount() != 20 || par.AccountCount() != 20 {
		t.Fatal("initial batch root or count mismatch")
	}

	origRoot := seq.Root()
	batch := make(map[crypto.Address]AccountState)
	for i := 0; i < 320; i++ {
		if i < 10 {
			batch[addrs[i]] = AccountState{} // delete half of initial accounts
		} else {
			batch[addrs[i]] = AccountState{Balance: uint64(i*7 + 1), Nonce: uint64(i % 5)}
		}
	}
	seqNext := seq.ApplyBatch(batch)
	parNext := par.ApplyBatchCoW(batch, 8)
	// Verify parent states were NEVER mutated (true immutable Copy-on-Write)!
	if seq.Root() != origRoot || par.Root() != origRoot {
		t.Fatal("CoW ApplyBatch mutated parent SMT!")
	}
	if seqNext.Root() != parNext.Root() || parNext.AccountCount() != 310 {
		t.Fatalf("parallel SMT root %s != sequential SMT root %s (count=%d)", parNext.Root(), seqNext.Root(), parNext.AccountCount())
	}
	for _, a := range addrs {
		acc, proof := parNext.Prove(a)
		if !VerifyStateProof(a, acc, proof, parNext.Root()) {
			t.Fatal("proof failed on CoW parallel-committed SMT")
		}
	}
}
