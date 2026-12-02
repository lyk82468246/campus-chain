package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func signedAt(t *testing.T, wallet Wallet, to string, value, nonce, timestamp int64) Transaction {
	t.Helper()
	tx := transfer(t, wallet, to, value, nonce)
	tx.Timestamp = timestamp
	key, err := privateKey(wallet.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(encode(tx.payload()))
	signature, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	tx.Signature = hex.EncodeToString(signature)
	tx.Hash = tx.CalculateHash()
	return tx
}

func TestFutureTimestampBoundary(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, example := range []struct {
		stamp int64
		valid bool
	}{{0, true}, {now.Unix(), true}, {now.Unix() + 120, true}, {now.Unix() + 121, false}, {-1, false}, {math.MaxInt64, false}} {
		if got := checkFutureTimestamp(example.stamp, now) == nil; got != example.valid {
			t.Fatal(example, got)
		}
	}
	if err := checkFutureTimestamp(now.Unix()+121, now.Add(time.Second)); err != nil {
		t.Fatal("not accepted after clock catches up")
	}
}
func TestFutureTransfersCannotPoisonMining(t *testing.T) {
	chain, a, b := setupChain(t)
	future := signedAt(t, a, b.Address, 12, 0, time.Now().Unix()+3600)
	if err := future.validateTransfer(); err != nil {
		t.Fatal("future transaction must have valid signature", err)
	}
	if err := chain.Submit(future); err == nil {
		t.Fatal("future transaction admitted")
	}
	if err := chain.MergePool([]Transaction{future}); err != nil {
		t.Fatal(err)
	}
	if len(chain.Pending()) != 0 {
		t.Fatal("future transaction entered remote pool")
	}
	good := transfer(t, a, b.Address, 12, 0)
	if err := chain.Submit(good); err != nil {
		t.Fatal(err)
	}
	block, err := chain.Mine(a.Address)
	if err != nil {
		t.Fatal(err)
	}
	if block.Header.Timestamp > time.Now().Unix()+120 || balance(t, chain, b.Address) != 12 {
		t.Fatal("mining clock poisoned")
	}
}
func TestFutureBlocksRejectedWithoutChangingState(t *testing.T) {
	chain, a, _ := setupChain(t)
	before := hashValue(chain.Blocks())
	block := NewBlock(chain.Latest(), a.Address, nil, time.Now().Unix()+3600)
	if err := mineBlock(&block); err != nil {
		t.Fatal(err)
	}
	candidate := append(chain.Blocks(), block)
	if _, err := validateChain(candidate); err != nil {
		t.Fatal("structural replay unexpectedly uses wall clock", err)
	}
	if _, err := chain.Adopt(candidate); err == nil {
		t.Fatal("future block admitted")
	}
	if hashValue(chain.Blocks()) != before {
		t.Fatal("rejected future block changed history")
	}
	path := filepath.Join(t.TempDir(), "future.json")
	if err := saveState(path, candidate, []Transaction{}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBlockchain(path); err == nil {
		t.Fatal("future persisted chain accepted")
	}
}
