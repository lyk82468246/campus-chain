package p2p

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"net"
	"sync"
	"testing"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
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

// TestCompactBlockMempoolHitAndPartialGapRecovery verifies BIP-152 Compact Blocks:
//   - Case 1: Peer has all txs in Mempool -> 0 gap requests, instant reconstruction
//   - Case 2: Peer is missing a tx -> requests ONLY missing index via MsgGetBlockTxn
func TestCompactBlockMempoolHitAndPartialGapRecovery(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc1, _ := chain.New(chain.Config{Params: params})
	bc2, _ := chain.New(chain.Config{Params: params})

	n1, _ := NewNode(bc1, NodeConfig{P2PAddr: "127.0.0.1:0"})
	defer n1.Close()
	n2, _ := NewNode(bc2, NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	defer n2.Close()

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()

	// Block 1 funds Alice.
	if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return bc2.Height() == 1 }, "sync block 1")

	// Case 1: Broadcast tx1 so N2 has it in Mempool -> Compact Block reconstructs with 0 gap requests!
	tx1, _ := core.NewTransfer(alice, bob.Address(), 1000, 10, 0, uint32(time.Now().Unix()))
	if _, err := n1.SubmitAndBroadcast(tx1); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return len(bc2.Pending()) == 1 }, "n2 mempool tx1")
	if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return bc2.Height() == 2 && n2.CompactReconstructed.Load() >= 2
	}, "n2 compact block 2")
	if n2.CompactGapRequests.Load() != 0 {
		t.Fatalf("expected zero-gap compact reconstruction, got reconstructed=%d gaps=%d",
			n2.CompactReconstructed.Load(), n2.CompactGapRequests.Load())
	}

	// Case 2: Submit tx2 ONLY to N1's local chain (bypassing gossip) so N2 misses tx2 -> triggers MsgGetBlockTxn!
	tx2, _ := core.NewTransfer(alice, bob.Address(), 2000, 20, 1, uint32(time.Now().Unix())+1)
	if _, err := bc1.SubmitTx(tx2); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return bc2.Height() == 3 && bc2.Account(bob.Address()).Balance == 3000 }, "n2 compact block 3 gap recovery")
	if n2.CompactGapRequests.Load() != 1 {
		t.Fatalf("expected exactly 1 compact gap request, got %d", n2.CompactGapRequests.Load())
	}
}

func TestLightClientRejectsFutureTimestampHeader(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, _ := chain.New(chain.Config{Params: params})
	alice, _ := crypto.GenerateKeyPair()

	futureTS := uint32(1999999999)
	blk, _, err := bc.BuildCandidateBlock(alice.Address(), futureTS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := consensus.MineMidstateSPMD(context.Background(), &blk.Header, 2); err != nil {
		t.Fatal(err)
	}

	lc := NewLightClient(params)
	if err := lc.addHeader(blk.Header); !errors.Is(err, chain.ErrFutureTimestamp) {
		t.Fatalf("expected light client to reject future-timestamp header with ErrFutureTimestamp, got %v", err)
	}
}

func TestIdleLightClientDoesNotDeadlockNodeClose(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, _ := chain.New(chain.Config{Params: params})
	n, err := NewNode(bc, NodeConfig{P2PAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}

	// Open an ephemeral SPV light-client TCP connection and leave it completely idle.
	lc := NewLightClient(params)
	conn, err := lc.dialPeer(n.P2PAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Closing the full node must NOT deadlock on the idle ephemeral light-client goroutine.
	done := make(chan error, 1)
	go func() { done <- n.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Node.Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Node.Close deadlocked while an ephemeral SPV light client connection was idle")
	}
}

func TestCompactBlockFallbackToFullBlockOnCorruption(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc1, _ := chain.New(chain.Config{Params: params})
	bc2, _ := chain.New(chain.Config{Params: params})

	n1, _ := NewNode(bc1, NodeConfig{P2PAddr: "127.0.0.1:0"})
	defer n1.Close()
	n2, _ := NewNode(bc2, NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	defer n2.Close()

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()

	// Mine Block 1 on N1 and sync to N2.
	if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool { return bc2.Height() == 1 }, "sync block 1")

	// Mine Block 2 locally on N1 (with 1 transfer) WITHOUT broadcasting yet.
	tx1, _ := core.NewTransfer(alice, bob.Address(), 1500, 10, 0, uint32(time.Now().Unix()))
	if _, err := bc1.SubmitTx(tx1); err != nil {
		t.Fatal(err)
	}
	blk2, _, _, err := bc1.MineBlock(context.Background(), alice.Address(), 2)
	if err != nil {
		t.Fatal(err)
	}

	// Send a corrupted CompactBlock (coinbase value tampered) from N1 to N2 while N2 has tx1 in mempool.
	// Compact reconstruction will fail Merkle/coinbase validation -> BIP-152 fallback MUST fetch full Block 2!
	if _, err := bc2.SubmitTx(tx1); err != nil {
		t.Fatal(err)
	}
	cb := BuildCompactBlock(blk2)
	cb.Coinbase.Value += 1 // corrupt compact block payload so reconstruction fails
	n1.peerMu.RLock()
	var peer *peerConn
	for _, p := range n1.peers {
		peer = p
	}
	n1.peerMu.RUnlock()
	if peer == nil {
		t.Fatal("expected connected peer on n1")
	}
	if err := peer.send(MsgCompactBlock, cb.MarshalBinary()); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, 3*time.Second, func() bool {
		return bc2.Height() == 2 && bc2.Account(bob.Address()).Balance == 1500
	}, "BIP-152 fallback to full block")
}

func TestSimultaneousBidirectionalConnectSurvives(t *testing.T) {
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	alice, _ := crypto.GenerateKeyPair()

	for round := 0; round < 5; round++ {
		bc1, _ := chain.New(chain.Config{Params: params})
		bc2, _ := chain.New(chain.Config{Params: params})
		n1, err := NewNode(bc1, NodeConfig{P2PAddr: "127.0.0.1:0"})
		if err != nil {
			t.Fatal(err)
		}
		n2, err := NewNode(bc2, NodeConfig{P2PAddr: "127.0.0.1:0"})
		if err != nil {
			n1.Close()
			t.Fatal(err)
		}

		// Launch simultaneous mutual Connect() at the exact same instant.
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_ = n1.Connect(n2.P2PAddr())
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = n2.Connect(n1.P2PAddr())
		}()
		close(start)
		wg.Wait()

		// Deterministic tie-breaker must leave exactly 1 surviving connection between n1 and n2.
		waitUntil(t, 2*time.Second, func() bool {
			return len(n1.Peers()) == 1 && len(n2.Peers()) == 1
		}, "simultaneous connect must converge to 1 surviving peer each")

		if _, _, _, err := n1.MineAndBroadcast(context.Background(), alice.Address()); err != nil {
			n1.Close()
			n2.Close()
			t.Fatalf("round %d mine failed: %v", round, err)
		}
		waitUntil(t, 3*time.Second, func() bool {
			return bc2.Height() == 1 && bc2.TipHeader().Hash() == bc1.TipHeader().Hash()
		}, "block sync over surviving simultaneous-connect link")

		n1.Close()
		n2.Close()
	}
}

func TestAllBinaryDecodersNeverPanicOnCorruptInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(20261225))
	interestingLens := []int{0, 1, 2, 4, 5, 11, 12, 32, 34, 36, 45, 46, 115, 116, 119, 120, 167, 168, 287, 288, 300, 1024}

	feedAll := func(buf []byte) {
		_, _ = core.DecodeHeader(buf)
		_, _, _ = core.UnmarshalTransaction(buf)
		_, _ = core.UnmarshalBlock(buf)
		_, _ = core.UnmarshalMerkleProof(buf)
		_, _ = state.UnmarshalStateProof(buf)
		_, _ = UnmarshalVersion(buf)
		_, _ = DecodeInv(buf)
		_, _ = DecodeHashes(buf)
		_, _ = DecodeHeaders(buf)
		_, _ = UnmarshalTxProofResp(buf)
		_, _ = UnmarshalStateProofResp(buf)
		_, _ = UnmarshalCompactBlock(buf)
		_, _ = UnmarshalGetBlockTxn(buf)
		_, _ = UnmarshalBlockTxn(buf)
		_, _, _ = ReadFrame(bytes.NewReader(buf))
	}

	// 1. All-0xFF (huge uint32/uint16 length fields) and all-0x00 at boundary lengths.
	for _, n := range interestingLens {
		zeros := make([]byte, n)
		ones := bytes.Repeat([]byte{0xFF}, n)
		feedAll(zeros)
		feedAll(ones)
	}

	// 2. 1,500 random corrupt/truncated buffers across all binary decoders.
	for i := 0; i < 1500; i++ {
		sz := rng.Intn(600)
		buf := make([]byte, sz)
		for j := range buf {
			buf[j] = byte(rng.Intn(256))
		}
		feedAll(buf)
	}

	// 3. Send malformed oversized/garbage frames over raw TCP to a live Node and verify it stays healthy.
	params := consensus.DefaultParams()
	params.FixedDifficulty = true
	bc, _ := chain.New(chain.Config{Params: params})
	node, err := NewNode(bc, NodeConfig{P2PAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()

	for _, junk := range [][]byte{
		{0xFF, 0xFF, 0xFF, 0xFF, MsgVersion, 0x01, 0x02}, // claims 4 GiB frame (> MaxFrameBytes)
		{0x05, 0x00, 0x00, 0x00, MsgVersion, 0xde, 0xad}, // truncated Version
		{0x00, 0x00, 0x00, 0x00, 0xFE},                   // unknown message type
	} {
		c, err := net.DialTimeout("tcp", node.P2PAddr(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write(junk)
		_ = c.Close()
	}

	// Honest SPV light client must still connect & sync cleanly after garbage-frame attacks.
	lc := NewLightClient(params)
	if _, err := lc.SyncHeaders(node.P2PAddr()); err != nil {
		t.Fatalf("node unhealthy after malformed TCP inputs: %v", err)
	}
}

func TestLongChainOver256BlocksSyncsInMultipleBatches(t *testing.T) {
	params := consensus.DefaultParams()
	params.GenesisBits = consensus.MaxTargetBits // easy deterministic target for fast 270-block mining
	params.FixedDifficulty = true

	bc1, _ := chain.New(chain.Config{Params: params})
	alice, _ := crypto.GenerateKeyPair()

	const targetHeight = 270
	for h := 0; h < targetHeight; h++ {
		if _, _, _, err := bc1.MineBlock(context.Background(), alice.Address(), 4); err != nil {
			t.Fatalf("mine block %d failed: %v", h+1, err)
		}
	}
	if bc1.Height() != targetHeight {
		t.Fatalf("expected bc1 height %d, got %d", targetHeight, bc1.Height())
	}

	n1, err := NewNode(bc1, NodeConfig{P2PAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer n1.Close()

	// Fresh full node must catch up across the 256-header batch boundary automatically.
	bc2, _ := chain.New(chain.Config{Params: params})
	n2, err := NewNode(bc2, NodeConfig{P2PAddr: "127.0.0.1:0", SeedPeers: []string{n1.P2PAddr()}})
	if err != nil {
		t.Fatal(err)
	}
	defer n2.Close()

	waitUntil(t, 15*time.Second, func() bool {
		return bc2.Height() == targetHeight && bc2.TipHeader().Hash() == bc1.TipHeader().Hash()
	}, "full node >256-block multi-batch catch-up")

	// Fresh SPV light client must also sync all 270 headers across 2 batches.
	lc := NewLightClient(params)
	added, err := lc.SyncHeaders(n1.P2PAddr())
	if err != nil || added != targetHeight || lc.Height() != targetHeight || lc.TipHeader().Hash() != bc1.TipHeader().Hash() {
		t.Fatalf("light client >256-header sync failed: added=%d height=%d err=%v", added, lc.Height(), err)
	}
}
