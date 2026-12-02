package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func assertCache(t *testing.T, c *Blockchain) {
	t.Helper()
	c.mu.RLock()
	defer c.mu.RUnlock()
	state, err := validateChain(c.blocks)
	if err != nil {
		t.Fatal(err)
	}
	if hashValue(state) != hashValue(c.confirmed) {
		t.Fatal("confirmed cache differs from replay")
	}
	for _, tx := range c.pending {
		if err = state.apply(tx); err != nil {
			t.Fatal(err)
		}
	}
	if hashValue(state) != hashValue(c.projected) {
		t.Fatal("pending cache differs from replay")
	}
}
func TestTransactionQueriesSurviveConfirmationAndReorganization(t *testing.T) {
	c, a, b := setupChain(t)
	rival, _ := NewBlockchain("")
	if _, err := rival.Adopt(c.Blocks()); err != nil {
		t.Fatal(err)
	}
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	result, err := c.Transaction(tx.Hash)
	if err != nil || result.Status != "pending" || result.Confirmations != 0 {
		t.Fatal(result, err)
	}
	if _, err = c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	result, err = c.Transaction(tx.Hash)
	if err != nil || result.Status != "confirmed" || result.Confirmations != 1 {
		t.Fatal(result, err)
	}
	if _, err = c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	result, _ = c.Transaction(tx.Hash)
	if result.Confirmations != 2 {
		t.Fatal(result)
	}
	for i := 0; i < 3; i++ {
		if _, err = rival.Mine(b.Address); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.Adopt(rival.Blocks()); err != nil {
		t.Fatal(err)
	}
	result, err = c.Transaction(tx.Hash)
	if err != nil || result.Status != "pending" {
		t.Fatal("orphan status", result, err)
	}
	assertCache(t, c)
	history, err := c.History(a.Address, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Transactions) != 2 || history.Transactions[0].Status != "pending" {
		t.Fatal(history)
	}
	if _, err = c.Transaction(strings.Repeat("f", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
func TestQueryEndpointsAndPagination(t *testing.T) {
	chain, a, b := setupChain(t)
	node, server := testNode(t, chain)
	tx := transfer(t, a, b.Address, 12, 0)
	if err := chain.Submit(tx); err != nil {
		t.Fatal(err)
	}
	var result TransactionResult
	if err := requestPeer(server.URL+"/transactions/"+tx.Hash, nil, &result); err != nil || result.Status != "pending" {
		t.Fatal(result, err)
	}
	var history HistoryPage
	if err := requestPeer(server.URL+"/history/"+a.Address+"?offset=0&limit=1", nil, &history); err != nil || history.Total != 2 || len(history.Transactions) != 1 {
		t.Fatal(history, err)
	}
	for _, example := range []struct {
		path string
		code int
	}{{"/transactions/unknown", 404}, {"/history/" + a.Address + "?offset=-1", 400}, {"/history/" + a.Address + "?limit=101", 400}} {
		response := httptest.NewRecorder()
		node.ServeHTTP(response, httptest.NewRequest("GET", example.path, nil))
		if response.Code != example.code {
			t.Fatal(example, response.Code)
		}
	}
	if err := run([]string{"tx", "--node", server.URL, "--hash", tx.Hash}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"history", "--node", server.URL, "--address", a.Address, "--limit", "1"}); err != nil {
		t.Fatal(err)
	}
}
func TestJournalAppendsAndRecoversIncompleteTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	c, err := NewBlockchain(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newWallet()
	b, _ := newWallet()
	for i := 0; i < 5; i++ {
		if _, err = c.Mine(a.Address); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tx := transfer(t, a, b.Address, 12, 0)
	if err = c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(after, before) || len(after)-len(before) > 2500 {
		t.Fatal("normal transaction rewrote chain instead of appending")
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.WriteString(`{"kind":"block"`)
	file.Close()
	restored, err := NewBlockchain(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Pending()) != 1 || restored.Pending()[0].Hash != tx.Hash || restored.Latest().Header.Hash != c.Latest().Header.Hash {
		t.Fatal("journal recovery lost valid state")
	}
	if _, err = restored.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	again, err := NewBlockchain(path)
	if err != nil {
		t.Fatal(err)
	}
	assertCache(t, again)
	if balance(t, again, b.Address) != 12 {
		t.Fatal("recovered journal cannot continue")
	}
}
func TestJournalRejectsCorruptionWithoutTruncatingValidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	c, err := NewBlockchain(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newWallet()
	if _, err = c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	index := bytes.LastIndex(data, []byte(`"checksum":"`))
	if index < 0 {
		t.Fatal("no checksum")
	}
	index += len(`"checksum":"`)
	if data[index] == '0' {
		data[index] = '1'
	} else {
		data[index] = '0'
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = NewBlockchain(path); err == nil {
		t.Fatal("corrupt journal accepted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, data) {
		t.Fatal("corruption was silently discarded")
	}
}
func TestJournalReorgCheckpointRestoresIndexes(t *testing.T) {
	c, a, b := setupChain(t)
	path := filepath.Join(t.TempDir(), "state.json")
	c.path = path
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	rival, _ := NewBlockchain("")
	base := c.Blocks()[:2]
	if _, err := rival.Adopt(base); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := rival.Mine(b.Address); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Adopt(rival.Blocks()); err != nil {
		t.Fatal(err)
	}
	restored, err := NewBlockchain(path)
	if err != nil {
		t.Fatal(err)
	}
	assertCache(t, restored)
	result, err := restored.Transaction(tx.Hash)
	if err != nil || result.Status != "pending" {
		t.Fatal(result, err)
	}
}
func TestPeerBackoffRemovalAndExplicitReadd(t *testing.T) {
	chain, _ := NewBlockchain("")
	remote, _ := NewNode(chain, "", nil)
	var failing atomic.Bool
	failing.Store(true)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if failing.Load() {
			respond(w, 503, map[string]string{"error": "offline"})
			return
		}
		remote.ServeHTTP(w, r)
	}))
	defer server.Close()
	remote.self = server.URL
	local, _ := NewBlockchain("")
	node, _ := NewNode(local, "", []string{server.URL})
	_, _ = node.synchronize(false)
	first := calls.Load()
	health := node.PeerHealth()
	if first != 1 || len(health) != 1 || health[0].Failures != 1 || health[0].NextRetry == nil {
		t.Fatal(first, health)
	}
	_, _ = node.synchronize(false)
	if calls.Load() != first {
		t.Fatal("automatic retry ignored backoff")
	}
	_, _ = node.Synchronize()
	if calls.Load() != first+1 {
		t.Fatal("manual sync did not bypass backoff")
	}
	failing.Store(false)
	if _, err := node.Synchronize(); err != nil {
		t.Fatal(err)
	}
	health = node.PeerHealth()
	if health[0].Status != "online" || health[0].Failures != 0 {
		t.Fatal(health)
	}
	if err := node.RemovePeer(server.URL); err != nil {
		t.Fatal(err)
	}
	if node.addPeer(server.URL) == nil || len(node.Peers()) != 0 {
		t.Fatal("removed peer rediscovered")
	}
	response := httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("POST", "/peers", bytes.NewReader(encode(map[string]string{"address": server.URL + "/"}))))
	if response.Code != 200 || len(node.Peers()) != 1 {
		t.Fatal("explicit readd failed", response.Code, response.Body.String())
	}
	if retryDelay(100) != time.Minute {
		t.Fatal("backoff not capped")
	}
}
func TestCachedStateConcurrentReadersAndWriters(t *testing.T) {
	c, a, _ := setupChain(t)
	var group sync.WaitGroup
	done := make(chan struct{})
	errors := make(chan error, 4)
	for i := 0; i < 4; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := c.Account(a.Address); err != nil {
					errors <- err
					return
				}
				_, _ = c.History(a.Address, 0, 10)
				_ = c.Latest()
			}
		}()
	}
	for i := 0; i < 20; i++ {
		if _, err := c.Mine(a.Address); err != nil {
			close(done)
			group.Wait()
			t.Fatal(err)
		}
	}
	close(done)
	group.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	assertCache(t, c)
}

func TestExtensionSyncDoesNotDownloadSharedHistory(t *testing.T) {
	remote, a, _ := setupChain(t)
	for i := 0; i < 20; i++ {
		if _, err := remote.Mine(a.Address); err != nil {
			t.Fatal(err)
		}
	}
	local, _ := NewBlockchain("")
	if _, err := local.Adopt(remote.Blocks()[:11]); err != nil {
		t.Fatal(err)
	}
	seed, _ := NewNode(remote, "", nil)
	var minimum atomic.Int64
	minimum.Store(1000000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocks" {
			offset, _ := queryInteger(r, "from", 0)
			for old := minimum.Load(); int64(offset) < old; old = minimum.Load() {
				if minimum.CompareAndSwap(old, int64(offset)) {
					break
				}
			}
		}
		seed.ServeHTTP(w, r)
	}))
	defer server.Close()
	seed.self = server.URL
	node, _ := NewNode(local, "", []string{server.URL})
	if result, err := node.Synchronize(); err != nil || !result.Adopted {
		t.Fatal(result, err)
	}
	if minimum.Load() != 10 {
		t.Fatal("downloaded shared prefix", minimum.Load())
	}
	assertCache(t, local)
}
func TestReadOnlyProbeAndPeerCLI(t *testing.T) {
	chain, _, _ := setupChain(t)
	other, _ := NewBlockchain("")
	if _, err := other.Adopt(chain.Blocks()); err != nil {
		t.Fatal(err)
	}
	node, a := testNode(t, chain)
	_, b := testNode(t, other)
	if err := run([]string{"probe", "--peer", a.URL, "--peer", b.URL, "--timeout", "1s"}); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"add-peer", "peer-health", "remove-peer"} {
		args := []string{command, "--node", a.URL}
		if command != "peer-health" {
			args = append(args, "--peer", b.URL)
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
	}
	if len(node.Peers()) != 0 {
		t.Fatal("CLI did not remove peer")
	}
}

func TestConcurrentMiningMaintainsCachedState(t *testing.T) {
	c, a, b := setupChain(t)
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 5; round++ {
		var group sync.WaitGroup
		var successes atomic.Int32
		for worker := 0; worker < 8; worker++ {
			group.Add(1)
			go func() {
				defer group.Done()
				if _, err := c.Mine(a.Address); err == nil {
					successes.Add(1)
				}
			}()
		}
		group.Wait()
		if successes.Load() == 0 {
			t.Fatal("no competing miner committed")
		}
		assertCache(t, c)
	}
	if balance(t, c, b.Address) != 12 || len(c.Pending()) != 0 {
		t.Fatal("concurrent mining lost or duplicated transfer")
	}
	result, err := c.Transaction(tx.Hash)
	if err != nil || result.Status != "confirmed" {
		t.Fatal(result, err)
	}
}

func BenchmarkAccountQueries(b *testing.B) {
	for _, height := range []int{1, 100, 500} {
		c, _ := NewBlockchain("")
		wallet, _ := newWallet()
		for i := 0; i < height; i++ {
			_, _ = c.Mine(wallet.Address)
		}
		b.Run(fmt.Sprintf("cached/%d", height), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := c.Account(wallet.Address); err != nil {
					b.Fatal(err)
				}
			}
		})
		blocks := c.Blocks()
		b.Run(fmt.Sprintf("replay/%d", height), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := validateChain(blocks); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
