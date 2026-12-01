package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testChain(t *testing.T) (*Chain, Wallet, Wallet) {
	t.Helper()
	a, err := newWallet()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newWallet()
	if err != nil {
		t.Fatal(err)
	}
	c, err := newChain("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.mine(a.Address); err != nil {
		t.Fatal(err)
	}
	return c, a, b
}
func TestTransferReplayAndForgery(t *testing.T) {
	c, a, b := testChain(t)
	tx, _ := sign(a.PrivateKey, b.Address, 12, 0)
	bad := tx
	bad.Amount = 13
	if _, err := c.submit(bad); err == nil {
		t.Fatal("forged signature accepted")
	}
	over, _ := sign(a.PrivateKey, b.Address, 51, 0)
	if _, err := c.submit(over); err == nil {
		t.Fatal("overspending accepted")
	}
	if _, err := c.submit(tx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.submit(tx); err == nil {
		t.Fatal("replay accepted")
	}
	if _, err := c.mine(a.Address); err != nil {
		t.Fatal(err)
	}
	if c.account(a.Address).Balance != 88 || c.account(b.Address).Balance != 12 {
		t.Fatal("incorrect balances")
	}
	if _, err := c.submit(tx); err == nil {
		t.Fatal("confirmed replay accepted")
	}
	blocks := c.snapshot()
	blocks[2].Transactions[0].Amount = 49
	if _, err := validate(blocks); err == nil {
		t.Fatal("tampering accepted")
	}
}
func TestPendingOverspending(t *testing.T) {
	c, a, b := testChain(t)
	tx, _ := sign(a.PrivateKey, b.Address, 40, 0)
	_, _ = c.submit(tx)
	tx, _ = sign(a.PrivateKey, b.Address, 20, 1)
	if _, err := c.submit(tx); err == nil {
		t.Fatal("pending overspending accepted")
	}
}
func TestForkRestoresPending(t *testing.T) {
	c, a, b := testChain(t)
	rival, _ := newChain("")
	_, _ = rival.adopt(c.snapshot())
	tx, _ := sign(a.PrivateKey, b.Address, 12, 0)
	_, _ = c.submit(tx)
	_, _ = c.mine(a.Address)
	_, _ = rival.mine(b.Address)
	_, _ = rival.mine(b.Address)
	if ok, err := c.adopt(rival.snapshot()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(c.Pending) != 1 || c.account(a.Address).Balance != 50 {
		t.Fatal("orphan transaction not restored")
	}
}
func TestPersistenceAndFailedWrite(t *testing.T) {
	c, a, _ := testChain(t)
	c.path = filepath.Join(t.TempDir(), "chain.json")
	if _, err := c.mine(a.Address); err != nil {
		t.Fatal(err)
	}
	restored, err := newChain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if hash(restored.snapshot()) != hash(c.snapshot()) {
		t.Fatal("restart changed chain")
	}
	// A parent that is a regular file makes persistence fail deterministically.
	bad := filepath.Join(t.TempDir(), "file")
	if err = os.WriteFile(bad, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	c.path = filepath.Join(bad, "chain.json")
	before := hash(c.snapshot())
	if _, err = c.mine(a.Address); err == nil {
		t.Fatal("failed write accepted")
	}
	if hash(c.snapshot()) != before {
		t.Fatal("failed write changed memory")
	}
}
func TestStrictProtocolFields(t *testing.T) {
	for _, data := range []string{`null`, `{}`, `{"amount":true}`, `[]`} {
		var tx Transaction
		if strictJSON([]byte(data), &tx) == nil {
			t.Fatal("accepted", data)
		}
	}
	var b Block
	if strictJSON([]byte(`{"height":0,"miner":"","nonce":null,"previous_hash":"","timestamp":0,"transactions":[]}`), &b) == nil {
		t.Fatal("null nonce accepted")
	}
}
func TestConcurrentReplay(t *testing.T) {
	c, a, b := testChain(t)
	tx, _ := sign(a.PrivateKey, b.Address, 1, 0)
	var group sync.WaitGroup
	successes := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		group.Add(1)
		go func() { defer group.Done(); _, err := c.submit(tx); successes <- err == nil }()
	}
	group.Wait()
	close(successes)
	count := 0
	for ok := range successes {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("accepted %d duplicate transactions", count)
	}
}
func TestPythonProtocolVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/python.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		Seed            string      `json:"seed"`
		Transaction     Transaction `json:"transaction"`
		Blocks          []Block     `json:"blocks"`
		TransactionHash string      `json:"transaction_hash"`
		Tip             string      `json:"tip"`
	}
	if err = json.Unmarshal(data, &vector); err != nil {
		t.Fatal(err)
	}
	if hash(vector.Transaction) != vector.TransactionHash || hash(vector.Blocks[len(vector.Blocks)-1]) != vector.Tip {
		t.Fatal("Python/Go hash mismatch")
	}
	tx, err := sign(vector.Seed, vector.Transaction.Recipient, vector.Transaction.Amount, vector.Transaction.Nonce)
	if err != nil || tx != vector.Transaction {
		t.Fatal("Python/Go signature mismatch", err)
	}
	if _, err = validate(vector.Blocks); err != nil {
		t.Fatal("Python chain rejected", err)
	}
}
