package p2p

import (
	"context"
	"errors"
	"testing"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func TestThreeNodeTCPSyncAndLightClientCatchesMaliciousNode(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true

	bc1, _ := chain.New(chain.Config{DataDir: t.TempDir(), Params: params})
	bc2, _ := chain.New(chain.Config{DataDir: t.TempDir(), Params: params})
	bc3, _ := chain.New(chain.Config{DataDir: t.TempDir(), Params: params})

	n1, err := NewNode(bc1, NodeConfig{P2PAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer n1.Close()

	n2, err := NewNode(bc2, NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	if err != nil {
		t.Fatal(err)
	}
	defer n2.Close()

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	dave, _ := crypto.GenerateKeyPair()

	// Node 1 mines block 1 (Alice gets 50_000).
	if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return bc2.Height() == 1 }, "node2 sync block 1")

	// Alice submits transfer to Bob (12_000, fee 50) on Node 1 BEFORE Node 3 even joins!
	tx, _ := core.NewTransfer(alice, bob.Address(), 12_000, 50, 0, uint32(time.Now().Unix()))
	if _, err := n1.SubmitAndBroadcast(tx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return len(bc2.Pending()) == 1 }, "node2 receive pending tx")

	// Late-joining Node 3 connects to Node 2 -> must pull block 1 via Headers-First AND pending tx via GetMempool!
	n3, err := NewNode(bc3, NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n2.P2PAddr()}})
	if err != nil {
		t.Fatal(err)
	}
	defer n3.Close()

	waitUntil(t, 3*time.Second, func() bool {
		return bc3.Height() == 1 && len(bc3.Pending()) == 1
	}, "late-joining node3 sync block 1 and pending tx")

	// Node 3 mines block 2 confirming Alice -> Bob!
	if _, _, _, err := n3.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return bc1.Height() == 2 && bc2.Height() == 2 && bc3.Height() == 2 &&
			bc1.TipHeader().Hash() == bc3.TipHeader().Hash()
	}, "all 3 nodes converge on block 2")

	// SPV Light Client syncs ONLY 116-byte headers from Node 1.
	lc := NewLightClient(params)
	added, err := lc.SyncHeaders(n1.P2PAddr())
	if err != nil || added != 2 || lc.Height() != 2 {
		t.Fatalf("light client sync failed: added=%d height=%d err=%v", added, lc.Height(), err)
	}

	// Verify tx inclusion proof via MerkleRoot.
	txRes, err := lc.VerifyTx(n1.P2PAddr(), tx.Hash())
	if err != nil || txRes.BlockHeight != 2 || txRes.Confirmations != 1 {
		t.Fatalf("light client tx verify failed: %+v err=%v", txRes, err)
	}

	// Verify Bob's balance (inclusion) and Dave's zero balance (non-inclusion) via SMT StateRoot.
	bobRes, err := lc.VerifyAccount(n1.P2PAddr(), bob.Address())
	if err != nil || bobRes.Account.Balance != 12_000 {
		t.Fatalf("light client Bob balance verify failed: %+v err=%v", bobRes, err)
	}
	daveRes, err := lc.VerifyAccount(n1.P2PAddr(), dave.Address())
	if err != nil || !daveRes.Account.IsEmpty() {
		t.Fatalf("light client Dave non-inclusion verify failed: %+v err=%v", daveRes, err)
	}

	// Now turn Node 2 into a MALICIOUS full node that inflates Bob's balance by +999_999!
	n2.SetTamperBalanceDelta(999_999)
	if _, err := lc.VerifyAccount(n2.P2PAddr(), bob.Address()); !errors.Is(err, ErrForgedStateProof) {
		t.Fatalf("expected light client to catch malicious node with ErrForgedStateProof, got %v", err)
	}
}
