package storage

import (
	"os"
	"path/filepath"
	"testing"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
)

func TestStoreBlockLogCrashTailRecoveryAndMempool(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	tx, _ := core.NewTransfer(alice, bob.Address(), 100, 5, 0, 1735000010)
	cb := core.NewCoinbase(alice.Address(), 1, core.BlockReward+5, 1735000010)
	blk := core.Block{
		Header: core.BlockHeader{
			Version:    core.ProtocolVersion,
			Network:    core.NetworkMagic,
			Height:     1,
			MerkleRoot: core.ComputeMerkleRoot([]crypto.Hash{cb.Hash(), tx.Hash()}),
			Timestamp:  1735000010,
			Bits:       0x1f0fffff,
		},
		Transactions: []core.Transaction{cb, tx},
	}

	if err := st.AppendBlock(blk); err != nil {
		t.Fatal(err)
	}
	// Simulate an interrupted trailing write (partial garbage bytes at EOF).
	f, err := os.OpenFile(filepath.Join(dir, "blocks.bin"), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte{0x33, 0x4B, 0x4C, 0x42, 0x99, 0x00})
	_ = f.Close()

	blocks, err := st.LoadBlocks()
	if err != nil {
		t.Fatalf("LoadBlocks failed after truncated tail: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Hash() != blk.Hash() {
		t.Fatalf("expected 1 recovered block, got %d", len(blocks))
	}

	// Mempool atomic round-trip
	if err := st.SaveMempool([]core.Transaction{tx}); err != nil {
		t.Fatal(err)
	}
	loadedTxs, err := st.LoadMempool()
	if err != nil || len(loadedTxs) != 1 || loadedTxs[0].Hash() != tx.Hash() {
		t.Fatalf("mempool recovery failed: %v", err)
	}
}
