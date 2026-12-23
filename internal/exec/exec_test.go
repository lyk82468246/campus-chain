package exec

import (
	"math/rand"
	"testing"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

// TestParallelEnginesEquivalenceFuzz generates 50 randomized blocks with varying contention
// (including chains of RAW dependencies, self-transfers, and hot accounts) and asserts
// bit-for-bit identical StateRoot across Sequential, Static DAG, and Dynamic Block-STM
// with 2, 4, and 8 workers.
func TestParallelEnginesEquivalenceFuzz(t *testing.T) {
	rng := rand.New(rand.NewSource(2026))
	const numAccounts = 20
	keys := make([]*crypto.KeyPair, numAccounts)
	for i := range keys {
		kp, err := crypto.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = kp
	}

	for round := 0; round < 50; round++ {
		base := state.NewSMT()
		simBal := make([]uint64, numAccounts)
		simNonce := make([]uint64, numAccounts)
		for i := 0; i < numAccounts; i++ {
			bal := uint64(10_000 + rng.Intn(50_000))
			base.Set(keys[i].Address(), state.AccountState{Balance: bal, Nonce: 0})
			simBal[i] = bal
		}

		activePool := numAccounts
		if round%3 == 0 {
			activePool = 4
		}

		txCount := 30 + rng.Intn(50)
		transfers := make([]core.Transaction, 0, txCount)
		var totalFees uint64
		for i := 0; i < txCount; i++ {
			from := rng.Intn(activePool)
			to := rng.Intn(activePool)
			fee := uint64(1 + rng.Intn(20))
			val := uint64(1 + rng.Intn(500))
			if simBal[from] < val+fee {
				continue
			}
			tx, err := core.NewTransfer(keys[from], keys[to].Address(), val, fee, simNonce[from], 1735000010)
			if err != nil {
				t.Fatal(err)
			}
			transfers = append(transfers, tx)
			if from == to {
				simBal[from] -= fee
			} else {
				simBal[from] -= val + fee
				simBal[to] += val
			}
			simNonce[from]++
			totalFees += fee
		}

		cb := core.NewCoinbase(keys[0].Address(), 1, core.BlockReward+totalFees, 1735000010)
		blk := core.Block{
			Header:       core.BlockHeader{Height: 1, Timestamp: 1735000010},
			Transactions: append([]core.Transaction{cb}, transfers...),
		}

		seqState, seqMetrics, err := ExecuteBlockWithOptions(base, blk, ModeSequential, 1, false)
		if err != nil {
			t.Fatalf("round %d sequential failed: %v", round, err)
		}

		for _, mode := range []ExecMode{ModeStaticDAG, ModeBlockSTM} {
			for _, w := range []int{2, 4, 8} {
				parState, parMetrics, err := ExecuteBlockWithOptions(base, blk, mode, w, true)
				if err != nil {
					t.Fatalf("round %d mode=%s workers=%d failed: %v", round, mode, w, err)
				}
				if parMetrics.StateRoot != seqMetrics.StateRoot {
					t.Fatalf("round %d mode=%s workers=%d state root mismatch: %s != %s",
						round, mode, w, parMetrics.StateRoot, seqMetrics.StateRoot)
				}
				for _, kp := range keys {
					if parState.Get(kp.Address()) != seqState.Get(kp.Address()) {
						t.Fatalf("round %d mode=%s workers=%d account mismatch", round, mode, w)
					}
				}
			}
		}
	}
}

// TestOutOfOrderEnginesRejectAllDoubleSpends proves that neither Static DAG scheduling
// nor Dynamic Block-STM speculative execution can admit double-spends or violate
// in-block causal ordering (precise-exception semantics).
func TestOutOfOrderEnginesRejectAllDoubleSpends(t *testing.T) {
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	carol, _ := crypto.GenerateKeyPair()

	base := state.NewSMT()
	base.Set(alice.Address(), state.AccountState{Balance: 1000, Nonce: 0})
	base.Set(bob.Address(), state.AccountState{Balance: 5000, Nonce: 0})

	// Attack 1: Same-nonce double-spend in the same block (Tx0 & Tx1 both use Alice nonce=0).
	txA1, _ := core.NewTransfer(alice, bob.Address(), 400, 10, 0, 1735000010)
	txA2, _ := core.NewTransfer(alice, carol.Address(), 400, 10, 0, 1735000010)
	blkSameNonce := core.Block{
		Header:       core.BlockHeader{Height: 1, Timestamp: 1735000010},
		Transactions: []core.Transaction{core.NewCoinbase(alice.Address(), 1, core.BlockReward+20, 1735000010), txA1, txA2},
	}

	// Attack 2: Sequential-nonce overdraft double-spend (Tx0 drains Alice to 200; Tx1 tries to spend 500).
	txB1, _ := core.NewTransfer(alice, bob.Address(), 790, 10, 0, 1735000010)
	txB2, _ := core.NewTransfer(alice, carol.Address(), 500, 10, 1, 1735000010)
	blkOverdraft := core.Block{
		Header:       core.BlockHeader{Height: 1, Timestamp: 1735000010},
		Transactions: []core.Transaction{core.NewCoinbase(alice.Address(), 1, core.BlockReward+20, 1735000010), txB1, txB2},
	}

	// Attack 3: Causal inversion (Tx0 tries to spend 2000 from Alice BEFORE Tx1 funds Alice with 3000).
	txC1, _ := core.NewTransfer(alice, carol.Address(), 2000, 10, 0, 1735000010)
	txC2, _ := core.NewTransfer(bob, alice.Address(), 3000, 10, 0, 1735000010)
	blkCausal := core.Block{
		Header:       core.BlockHeader{Height: 1, Timestamp: 1735000010},
		Transactions: []core.Transaction{core.NewCoinbase(alice.Address(), 1, core.BlockReward+20, 1735000010), txC1, txC2},
	}

	cases := []struct {
		name string
		blk  core.Block
	}{
		{"same-nonce-double-spend", blkSameNonce},
		{"overdraft-double-spend", blkOverdraft},
		{"causal-order-inversion", blkCausal},
	}

	for _, tc := range cases {
		for _, mode := range []ExecMode{ModeSequential, ModeStaticDAG, ModeBlockSTM} {
			for _, w := range []int{1, 4, 8} {
				if mode == ModeSequential && w > 1 {
					continue
				}
				if _, _, err := ExecuteBlockWithOptions(base, tc.blk, mode, w, true); err == nil {
					t.Fatalf("%s erroneously accepted by mode=%s workers=%d", tc.name, mode, w)
				}
			}
		}
	}
}
