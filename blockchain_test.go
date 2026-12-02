package main

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupChain(t *testing.T) (*Blockchain, Wallet, Wallet) {
	t.Helper()
	a, err := newWallet()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newWallet()
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewBlockchain("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	return c, a, b
}
func transfer(t *testing.T, wallet Wallet, to string, value, nonce int64) Transaction {
	t.Helper()
	tx, err := newTransfer(wallet, to, value, nonce)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}
func balance(t *testing.T, c *Blockchain, address string) int64 {
	t.Helper()
	account, err := c.Account(address)
	if err != nil {
		t.Fatal(err)
	}
	return account.Balance
}
func remine(t *testing.T, b *Block) {
	t.Helper()
	b.Header.MerkleRoot = CalculateMerkleRoot(b.Transactions)
	if err := mineBlock(b); err != nil {
		t.Fatal(err)
	}
}

func TestMerkleVectors(t *testing.T) {
	if CalculateMerkleRoot(nil) != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal("empty root")
	}
	txs := []Transaction{{Value: 1}, {Value: 2}, {Value: 3}}
	if CalculateMerkleRoot(txs[:1]) != txs[0].CalculateHash() {
		t.Fatal("single root")
	}
	parent := func(a, b string) string {
		left, _ := hex.DecodeString(a)
		right, _ := hex.DecodeString(b)
		sum := sha256.Sum256(append(left, right...))
		return hex.EncodeToString(sum[:])
	}
	want := parent(parent(txs[0].CalculateHash(), txs[1].CalculateHash()), parent(txs[2].CalculateHash(), txs[2].CalculateHash()))
	if CalculateMerkleRoot(txs) != want {
		t.Fatal("odd leaf tree")
	}
	txs[0], txs[1] = txs[1], txs[0]
	if CalculateMerkleRoot(txs) == want {
		t.Fatal("order not committed")
	}
}
func TestCoinbaseAndMerkleValidation(t *testing.T) {
	c, a, _ := setupChain(t)
	first := c.Latest()
	if len(first.Transactions) != 1 || first.Transactions[0].Type != "coinbase" || balance(t, c, a.Address) != 50 {
		t.Fatal("coinbase missing")
	}
	for _, name := range []string{"excess", "duplicate", "missing", "bad_height", "bad_root", "bad_hash", "bad_pow", "wrong_version"} {
		t.Run(name, func(t *testing.T) {
			block := NewBlock(c.Latest(), a.Address, nil, time.Now().Unix())
			if err := mineBlock(&block); err != nil {
				t.Fatal(err)
			}
			switch name {
			case "excess":
				block.Transactions[0].Value++
				block.Transactions[0].Hash = block.Transactions[0].CalculateHash()
				remine(t, &block)
			case "duplicate":
				block.Transactions = append(block.Transactions, block.Transactions[0])
				remine(t, &block)
			case "missing":
				block.Transactions = []Transaction{}
				remine(t, &block)
			case "bad_height":
				block.Transactions[0].Height++
				block.Transactions[0].Hash = block.Transactions[0].CalculateHash()
				remine(t, &block)
			case "bad_root":
				block.Header.MerkleRoot = strings.Repeat("0", 64)
				_ = mineBlock(&block)
			case "bad_hash":
				block.Transactions[0].Hash = strings.Repeat("0", 64)
			case "bad_pow":
				block.Header.Hash = strings.Repeat("f", 64)
			case "wrong_version":
				block.Header.Version++
				remine(t, &block)
			}
			if _, err := c.Append(block); err == nil {
				t.Fatal("invalid block accepted")
			}
			if len(c.Blocks()) != 2 {
				t.Fatal("invalid block changed chain")
			}
		})
	}
	if err := c.Submit(first.Transactions[0]); err == nil {
		t.Fatal("coinbase entered pool")
	}
}
func TestSignedTransfersAndReplay(t *testing.T) {
	c, a, b := setupChain(t)
	tx := transfer(t, a, b.Address, 12, 0)
	forged := tx
	forged.Value++
	forged.Hash = forged.CalculateHash()
	if c.Submit(forged) == nil {
		t.Fatal("forged signature accepted")
	}
	if c.Submit(transfer(t, a, b.Address, 51, 0)) == nil {
		t.Fatal("overspending")
	}
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	if c.Submit(tx) == nil {
		t.Fatal("replay")
	}
	if c.Submit(transfer(t, a, b.Address, 40, 1)) == nil {
		t.Fatal("pending overspending")
	}
	block, err := c.Mine(strings.ToUpper(a.Address))
	if err != nil {
		t.Fatal(err)
	}
	if len(block.Transactions) != 2 || len(c.Pending()) != 0 || balance(t, c, a.Address) != 88 || balance(t, c, b.Address) != 12 {
		t.Fatal("incorrect transfer state")
	}
	if c.Submit(tx) == nil {
		t.Fatal("confirmed replay")
	}
	tx = transfer(t, a, b.Address, 1, 1)
	tx.Network = "foreign"
	tx.Hash = tx.CalculateHash()
	if c.Submit(tx) == nil {
		t.Fatal("foreign transaction")
	}
}
func TestPersistenceIncludesPoolAndRejectsLegacy(t *testing.T) {
	c, a, b := setupChain(t)
	c.path = filepath.Join(t.TempDir(), "node.json")
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	restored, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Pending()) != 1 || restored.Pending()[0].Hash != tx.Hash || balance(t, restored, a.Address) != 50 {
		t.Fatal("restart lost state")
	}
	if _, err = restored.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	again, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if balance(t, again, b.Address) != 12 || len(again.Pending()) != 0 {
		t.Fatal("confirmed restart state")
	}
	legacy := filepath.Join(t.TempDir(), "old.json")
	if err = os.WriteFile(legacy, []byte(`[]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = NewBlockchain(legacy); err == nil {
		t.Fatal("legacy file accepted")
	}
}
func TestFailedSaveLeavesStateUnchanged(t *testing.T) {
	c, a, b := setupChain(t)
	parent := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(parent, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	c.path = filepath.Join(parent, "state.json")
	before := hashValue(c.Blocks())
	if c.Submit(transfer(t, a, b.Address, 1, 0)) == nil {
		t.Fatal("failed submit accepted")
	}
	if len(c.Pending()) != 0 {
		t.Fatal("failed submit changed pool")
	}
	if _, err := c.Mine(a.Address); err == nil {
		t.Fatal("failed mining accepted")
	}
	if hashValue(c.Blocks()) != before {
		t.Fatal("failed save changed chain")
	}
}
func TestForkRestoresTransactionsAndDependencies(t *testing.T) {
	c, a, b := setupChain(t)
	rival, _ := NewBlockchain("")
	if _, err := rival.Adopt(c.Blocks()); err != nil {
		t.Fatal(err)
	}
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := rival.Mine(b.Address); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := c.Adopt(rival.Blocks()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if len(c.Pending()) != 1 || c.Pending()[0].Hash != tx.Hash {
		t.Fatal("orphan not restored")
	}
	// Reversed cross-account dependencies are retried instead of discarded.
	fresh, a, b := setupChain(t)
	outgoing := transfer(t, b, a.Address, 5, 0)
	incoming := transfer(t, a, b.Address, 12, 0)
	if err := fresh.MergePool([]Transaction{outgoing, incoming, incoming}); err != nil {
		t.Fatal(err)
	}
	if len(fresh.Pending()) != 2 {
		t.Fatal("pool did not resolve dependencies or deduplicate")
	}
}
func TestConcurrentReplayAndIntegerBounds(t *testing.T) {
	c, a, b := setupChain(t)
	tx := transfer(t, a, b.Address, 1, 0)
	var group sync.WaitGroup
	accepted := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		group.Add(1)
		go func() { defer group.Done(); accepted <- c.Submit(tx) == nil }()
	}
	group.Wait()
	close(accepted)
	count := 0
	for ok := range accepted {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatal("duplicate accepted", count)
	}
	s := emptyState()
	s.Balances[a.Address] = 50
	s.Balances[b.Address] = math.MaxInt64
	if s.apply(tx) == nil || s.Balances[a.Address] != 50 {
		t.Fatal("overflow changed state")
	}
	var h BlockHeader
	if decode([]byte(`{"version":2,"network":"x","height":0,"previous_hash":"","merkle_root":"","timestamp":9223372036854775808,"difficulty":3,"nonce":0,"hash":""}`), &h) == nil {
		t.Fatal("overflow timestamp")
	}
	for _, data := range []string{`{}`, `null`, `{"value":true}`, `[]`} {
		var tx Transaction
		if decode([]byte(data), &tx) == nil {
			t.Fatal("malformed transaction", data)
		}
	}
}
