package demo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/p2p"
)

func waitCond(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

// RunShowcase executes an isolated, end-to-end 3-node TCP verification covering:
//   1. 116-byte canonical binary header & Midstate SPMD PoW mining
//   2. Fee-priority Mempool with Replace-By-Fee (RBF) & invalid tx rejection
//   3. Late-joining Node 3 syncing blocks (Headers-First + BlockLocator) & pending mempool
//   4. Isolated node persistence across restart (CRC32 WAL + atomic mempool)
//   5. Offline node catch-up & 3-node state convergence
//   6. Trustless SPV Light Client verifying MerkleProof + SMT inclusion/non-inclusion
//      and mathematically catching a malicious full node tampering with balances
func RunShowcase(outputDir string) error {
	if outputDir == "" {
		dir, err := os.MkdirTemp("", "campus-chain-demo-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		outputDir = dir
	} else {
		if err := os.MkdirAll(outputDir, 0o755); err != nil {
			return err
		}
	}

	params := consensus.DefaultParams()
	params.FixedDifficulty = true // fast deterministic target for interactive showcase

	d1 := filepath.Join(outputDir, "node-1")
	d2 := filepath.Join(outputDir, "node-2")
	d3 := filepath.Join(outputDir, "node-3")

	bc1, err := chain.New(chain.Config{DataDir: d1, Params: params})
	if err != nil {
		return err
	}
	bc2, err := chain.New(chain.Config{DataDir: d2, Params: params})
	if err != nil {
		return err
	}

	n1, err := p2p.NewNode(bc1, p2p.NodeConfig{P2PAddr: "127.0.0.1:0"})
	if err != nil {
		return err
	}
	defer n1.Close()

	n2, err := p2p.NewNode(bc2, p2p.NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	if err != nil {
		return err
	}
	defer n2.Close()

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	dave, _ := crypto.GenerateKeyPair()

	fmt.Println("=== Campus-Chain v3 End-to-End Verification Showcase ===")
	fmt.Printf("Nodes: N1=%s  N2=%s\n", n1.P2PAddr(), n2.P2PAddr())
	fmt.Printf("Alice: %s\nBob:   %s\n", alice.Address(), bob.Address())

	// 1. Mine Block 1 on N1.
	b1, m1, _, err := n1.MineAndBroadcast(context.Background(), alice.Address())
	if err != nil {
		return err
	}
	if !waitCond(3*time.Second, func() bool { return bc2.Height() == 1 }) {
		return errors.New("N2 failed to sync block 1")
	}
	fmt.Printf("[1/6] Mined Block #1 (%s) | Header=116B | Hashes=%d (%d cores, %.2f ms) | StateRoot=%s\n",
		b1.Hash().Short(), m1.Hashes, m1.Workers, float64(m1.Elapsed.Microseconds())/1000.0, b1.Header.StateRoot.Short())

	// 2. Submit low-fee tx, replace via RBF with higher fee, and test invalid signature rejection.
	now := uint32(time.Now().Unix())
	txLow, _ := core.NewTransfer(alice, bob.Address(), 10_000, 10, 0, now)
	if _, err := n1.SubmitAndBroadcast(txLow); err != nil {
		return err
	}
	txRBF, _ := core.NewTransfer(alice, bob.Address(), 12_000, 50, 0, now+1)
	replaced, err := n1.SubmitAndBroadcast(txRBF)
	if err != nil || !replaced {
		return fmt.Errorf("RBF replacement failed: replaced=%v err=%v", replaced, err)
	}
	badTx := txRBF
	badTx.Value = 999_999 // invalidates signature
	if _, err := n1.SubmitAndBroadcast(badTx); err == nil {
		return errors.New("tampered tx was erroneously accepted")
	}
	if !waitCond(3*time.Second, func() bool {
		_, ok := bc2.PendingByHash(txRBF.Hash())
		return ok
	}) {
		return errors.New("N2 did not receive RBF tx")
	}
	fmt.Printf("[2/6] Mempool RBF succeeded (fee 10 -> 50, tx=%s) & tampered signature rejected\n", txRBF.Hash().Short())

	// 3. Late-joining Node 3 syncs Block 1 via Headers-First (BlockLocator) + pending tx via GetMempool.
	bc3, err := chain.New(chain.Config{DataDir: d3, Params: params})
	if err != nil {
		return err
	}
	n3, err := p2p.NewNode(bc3, p2p.NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n2.P2PAddr()}})
	if err != nil {
		return err
	}
	if !waitCond(3*time.Second, func() bool {
		_, ok := bc3.PendingByHash(txRBF.Hash())
		return bc3.Height() == 1 && ok
	}) {
		_ = n3.Close()
		return errors.New("late-joining N3 failed to sync block 1 and pending tx")
	}
	fmt.Printf("[3/6] Late-joining N3=%s synced Block #1 + pending tx via TCP Headers-First & GetMempool\n", n3.P2PAddr())

	// 4. Restart Node 2 from disk -> verify persisted block + mempool -> mine Block 2 on N2!
	_ = n2.Close()
	bc2Reloaded, err := chain.New(chain.Config{DataDir: d2, Params: params})
	if err != nil {
		_ = n3.Close()
		return err
	}
	if bc2Reloaded.Height() != 1 || len(bc2Reloaded.Pending()) != 1 {
		_ = n3.Close()
		return errors.New("N2 restart did not preserve height=1 and pending=1")
	}
	n2, err = p2p.NewNode(bc2Reloaded, p2p.NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr(), n3.P2PAddr()}})
	if err != nil {
		_ = n3.Close()
		return err
	}
	defer n2.Close()

	b2, _, _, err := n2.MineAndBroadcast(context.Background(), alice.Address())
	if err != nil {
		_ = n3.Close()
		return err
	}
	if !waitCond(3*time.Second, func() bool {
		return bc1.Height() == 2 && bc3.Height() == 2 && bc1.TipHeader().Hash() == b2.Hash()
	}) {
		_ = n3.Close()
		return errors.New("all 3 nodes did not converge on block 2")
	}
	fmt.Printf("[4/6] N2 restarted cleanly from WAL & mined Block #2 (%s) confirming Alice->Bob (12,000)\n", b2.Hash().Short())

	// 5. Take N3 offline, mine Block 3 on N1, then bring N3 back to catch up via BlockLocator.
	_ = n3.Close()
	b3, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address())
	if err != nil {
		return err
	}
	bc3Reloaded, err := chain.New(chain.Config{DataDir: d3, Params: params})
	if err != nil {
		return err
	}
	n3, err = p2p.NewNode(bc3Reloaded, p2p.NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	if err != nil {
		return err
	}
	defer n3.Close()
	if !waitCond(3*time.Second, func() bool {
		return bc2Reloaded.Height() == 3 && bc3Reloaded.Height() == 3 &&
			bc1.TipHeader().Hash() == b3.Hash() && bc3Reloaded.TipHeader().Hash() == b3.Hash()
	}) {
		return errors.New("N3 failed offline catch-up to block 3")
	}
	aliceBal := bc3Reloaded.Account(alice.Address()).Balance
	bobBal := bc3Reloaded.Account(bob.Address()).Balance
	if aliceBal != 138_000 || bobBal != 12_000 {
		return fmt.Errorf("unexpected balances: alice=%d bob=%d", aliceBal, bobBal)
	}
	fmt.Printf("[5/6] Offline N3 caught up to Height #3 | All 3 nodes converged (Alice=%d, Bob=%d, StateRoot=%s)\n",
		aliceBal, bobBal, b3.Header.StateRoot.Short())

	// 6. SPV Light Client verifies MerkleProof + SMT Inclusion/Non-Inclusion & catches malicious N2!
	lc := p2p.NewLightClient(params)
	if _, err := lc.SyncHeaders(n1.P2PAddr()); err != nil {
		return err
	}
	txRes, err := lc.VerifyTx(n1.P2PAddr(), txRBF.Hash())
	if err != nil {
		return err
	}
	bobRes, err := lc.VerifyAccount(n1.P2PAddr(), bob.Address())
	if err != nil || bobRes.Account.Balance != 12_000 {
		return fmt.Errorf("light client Bob proof failed: %v", err)
	}
	daveRes, err := lc.VerifyAccount(n1.P2PAddr(), dave.Address())
	if err != nil || !daveRes.Account.IsEmpty() {
		return fmt.Errorf("light client Dave non-inclusion proof failed: %v", err)
	}
	// Turn N2 malicious (+999,999 forged balance) -> Light Client MUST reject!
	n2.SetTamperBalanceDelta(999_999)
	_, tamperErr := lc.VerifyAccount(n2.P2PAddr(), bob.Address())
	if !errors.Is(tamperErr, p2p.ErrForgedStateProof) {
		return fmt.Errorf("light client failed to detect malicious full node: %v", tamperErr)
	}
	fmt.Printf("[6/6] SPV Light Client synced %dB headers | Verified MerkleProof (%dB), SMT Inclusion (%dB), Non-Inclusion (%dB) | Caught malicious N2!\n",
		lc.HeaderBytes, txRes.ProofBytes, bobRes.ProofBytes, daveRes.ProofBytes)

	fmt.Println("[PASS] All 6 verification stages succeeded.")
	return nil
}
