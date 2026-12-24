package chain

import (
	"context"
	"errors"
	"testing"

	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

func TestMempoolRBFAndFeePriorityAndPersistence(t *testing.T) {
	dir := t.TempDir()
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, err := New(Config{DataDir: dir, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	carol, _ := crypto.GenerateKeyPair()

	// Mine block 1 to fund Alice (50_000).
	if _, _, _, err := bc.MineBlock(context.Background(), alice.Address(), 2); err != nil {
		t.Fatal(err)
	}

	// Submit low-fee tx, then replace it via RBF with higher fee!
	txLow, _ := core.NewTransfer(alice, bob.Address(), 1000, 10, 0, 1735000010)
	if _, err := bc.SubmitTx(txLow); err != nil {
		t.Fatal(err)
	}
	txSameFee, _ := core.NewTransfer(alice, carol.Address(), 1000, 10, 0, 1735000011)
	if _, err := bc.SubmitTx(txSameFee); err == nil {
		t.Fatal("RBF with equal fee must be rejected")
	}
	txHigh, _ := core.NewTransfer(alice, carol.Address(), 1500, 50, 0, 1735000012)
	replaced, err := bc.SubmitTx(txHigh)
	if err != nil || !replaced {
		t.Fatalf("expected RBF replacement, replaced=%v err=%v", replaced, err)
	}

	// Restart blockchain from disk -> pending tx must survive!
	bc2, err := New(Config{DataDir: dir, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if len(bc2.Pending()) != 1 || bc2.Pending()[0].Hash() != txHigh.Hash() {
		t.Fatalf("pending tx did not survive restart")
	}

	// Mine block 2 -> Carol gets 1500, Alice gets 50000 - 1550 + (50000 + 50) = 98500.
	blk2, _, _, err := bc2.MineBlock(context.Background(), alice.Address(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if bc2.Account(carol.Address()).Balance != 1500 {
		t.Fatalf("unexpected Carol balance: %d", bc2.Account(carol.Address()).Balance)
	}
	if bc2.Account(bob.Address()).Balance != 0 {
		t.Fatalf("replaced Bob tx should not have executed")
	}

	// Verify MerkleProof and StateProof against block 2 header!
	hdr, txOut, mProof, err := bc2.ProveTx(txHigh.Hash())
	if err != nil || hdr.Hash() != blk2.Hash() || !core.VerifyMerkleProof(txOut.Hash(), mProof, hdr.MerkleRoot) {
		t.Fatal("Merkle proof verification failed")
	}
	sHdr, carolAcc, sProof := bc2.ProveAccount(carol.Address())
	if !state.VerifyStateProof(carol.Address(), carolAcc, sProof, sHdr.StateRoot) {
		t.Fatal("State proof verification failed")
	}
	// Non-inclusion proof for Bob (0 balance, 0 nonce)
	_, bobAcc, bobProof := bc2.ProveAccount(bob.Address())
	if !bobAcc.IsEmpty() || !state.VerifyStateProof(bob.Address(), bobAcc, bobProof, sHdr.StateRoot) {
		t.Fatal("Non-inclusion state proof failed for Bob")
	}
}

// TestHeaviestChainReorgBeatsShorterOrLighterFork proves fork choice uses Cumulative Chainwork
// and restores orphaned transfers back to the mempool upon reorg.
func TestHeaviestChainReorgAndOrphanRecovery(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bcA, _ := New(Config{Params: params})
	bcB, _ := New(Config{Params: params})

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()

	// Shared block 1 so Alice has balance on both forks.
	b1, _, _, err := bcA.MineBlock(context.Background(), alice.Address(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := bcB.AddBlock(b1); err != nil {
		t.Fatal(err)
	}

	// Fork A: Alice pays Bob 500 in block 2A.
	txAB, _ := core.NewTransfer(alice, bob.Address(), 500, 10, 0, 1735000020)
	if _, err := bcA.SubmitTx(txAB); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := bcA.MineBlock(context.Background(), alice.Address(), 2); err != nil {
		t.Fatal(err)
	}

	// Fork B: mines 2 heavier blocks (2B, 3B) without txAB.
	b2B, _, _, _ := bcB.MineBlock(context.Background(), bob.Address(), 2)
	b3B, _, _, _ := bcB.MineBlock(context.Background(), bob.Address(), 2)

	// Feed Fork B into Node A -> triggers reorg to height 3, AND txAB must return to Node A's mempool!
	if _, _, err := bcA.AddBlock(b2B); err != nil {
		t.Fatal(err)
	}
	adopted, _, err := bcA.AddBlock(b3B)
	if err != nil || !adopted {
		t.Fatalf("expected reorg adoption, adopted=%v err=%v", adopted, err)
	}
	if bcA.TipHeader().Hash() != b3B.Hash() {
		t.Fatal("Node A did not switch to heavier branch")
	}
	if _, ok := bcA.PendingByHash(txAB.Hash()); !ok {
		t.Fatal("orphaned transfer txAB was not returned to mempool after reorg")
	}
}

// TestHeavierChainBeatsLighterForkWithLWMA proves fork choice strictly compares
// cumulative Chainwork (2^256 / (target+1)) rather than mere block height.
func TestHeavierChainBeatsLighterForkWithLWMA(t *testing.T) {
	params := consensus.Params{
		GenesisBits:     0x1f0fffff,
		TargetBlockTime: 10,
		LWMAWindow:      4,
		FixedDifficulty: false,
	}
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()

	mineAt := func(bc *Blockchain, miner crypto.Address, ts uint32) core.Block {
		blk, _, err := bc.BuildCandidateBlock(miner, ts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := consensus.MineMidstateSPMD(context.Background(), &blk.Header, 4); err != nil {
			t.Fatal(err)
		}
		if _, _, err := bc.AddBlock(blk); err != nil {
			t.Fatal(err)
		}
		return blk
	}

	// Slow branch: 4 blocks spaced 50s apart -> LWMA relaxes difficulty (lower work/block).
	bcSlow, _ := New(Config{Params: params})
	var slowBlocks []core.Block
	ts := core.GenesisTimestamp
	for i := 0; i < 4; i++ {
		ts += 50
		slowBlocks = append(slowBlocks, mineAt(bcSlow, alice.Address(), ts))
	}

	// Fast branch: 3 blocks spaced 1s apart -> LWMA tightens difficulty (higher work/block).
	bcFast, _ := New(Config{Params: params})
	var fastBlocks []core.Block
	ts = core.GenesisTimestamp
	for i := 0; i < 3; i++ {
		ts += 1
		fastBlocks = append(fastBlocks, mineAt(bcFast, bob.Address(), ts))
	}

	if bcFast.TipWork().Cmp(bcSlow.TipWork()) <= 0 {
		t.Fatalf("expected 3-block hard chain (%s) > 4-block easy chain (%s)", bcFast.TipWork(), bcSlow.TipWork())
	}

	// Feed the 4-block slow chain first, then the 3-block heavier chain -> node MUST reorg to height 3!
	bcNode, _ := New(Config{Params: params})
	for _, b := range slowBlocks {
		if _, _, err := bcNode.AddBlock(b); err != nil {
			t.Fatal(err)
		}
	}
	if bcNode.Height() != 4 {
		t.Fatalf("expected height 4 on slow branch, got %d", bcNode.Height())
	}
	var adopted bool
	for _, b := range fastBlocks {
		var err error
		adopted, _, err = bcNode.AddBlock(b)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !adopted || bcNode.Height() != 3 || bcNode.TipHeader().Hash() != fastBlocks[2].Hash() {
		t.Fatalf("expected reorg from height 4 (easy) to height 3 (heavier): height=%d adopted=%v", bcNode.Height(), adopted)
	}
}

func TestRejectFutureTimestampBlock(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, _ := New(Config{Params: params})
	alice, _ := crypto.GenerateKeyPair()

	// Fabricate a block 10 minutes into the future -> must be rejected to protect LWMA.
	futureTS := uint32(1999999999)
	blk, _, err := bc.BuildCandidateBlock(alice.Address(), futureTS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := consensus.MineMidstateSPMD(context.Background(), &blk.Header, 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bc.AddBlock(blk); !errors.Is(err, ErrFutureTimestamp) {
		t.Fatalf("expected ErrFutureTimestamp, got %v", err)
	}
}

func TestFutureTxTimestampCannotPoisonMinerBlock(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, _ := New(Config{Params: params})
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()

	// Fund Alice in Block 1.
	if _, _, _, err := bc.MineBlock(context.Background(), alice.Address(), 2); err != nil {
		t.Fatal(err)
	}
	// Attacker submits a valid signed tx with a far-future timestamp (year 2106).
	poisonTx, err := core.NewTransfer(alice, bob.Address(), 1000, 10, 0, 0xFFFFFFFF)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bc.SubmitTx(poisonTx); err != nil {
		t.Fatal(err)
	}
	// Honest miner must still mine and commit Block 2 cleanly without inheriting 0xFFFFFFFF.
	blk, _, _, err := bc.MineBlock(context.Background(), alice.Address(), 2)
	if err != nil {
		t.Fatalf("miner block poisoned by future tx timestamp: %v", err)
	}
	if len(blk.Transactions) != 2 || bc.Height() != 2 || bc.Account(bob.Address()).Balance != 1000 {
		t.Fatalf("unexpected post-mine state: height=%d txs=%d bob=%d",
			bc.Height(), len(blk.Transactions), bc.Account(bob.Address()).Balance)
	}
}
