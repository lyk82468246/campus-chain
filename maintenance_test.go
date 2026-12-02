package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func persistentChain(t *testing.T) (*Blockchain, Wallet, Wallet) {
	t.Helper()
	c, err := NewBlockchain(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newWallet()
	b, _ := newWallet()
	if _, err = c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	return c, a, b
}
func TestManualCompactionPreservesPoolHistoryAndContinuesJournal(t *testing.T) {
	c, a, b := persistentChain(t)
	if err := c.SetCompaction(0, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := c.Mine(a.Address); err != nil {
			t.Fatal(err)
		}
	}
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	tip := c.Latest().Header.Hash
	result, err := c.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if result.RecordsRemoved != 5 || result.AfterBytes >= result.BeforeBytes || c.journal.records != 0 {
		t.Fatal(result)
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot diskState
	if err = decode(raw, &snapshot); err != nil {
		t.Fatal("not a standalone snapshot", err)
	}
	restored, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	assertCache(t, restored)
	known, err := restored.Transaction(tx.Hash)
	if err != nil || known.Status != "pending" || restored.Latest().Header.Hash != tip {
		t.Fatal(known, err)
	}
	if _, err = restored.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	again, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if balance(t, again, b.Address) != 12 {
		t.Fatal("journal did not continue from compacted base")
	}
}
func TestAutomaticCompactionThresholds(t *testing.T) {
	for _, mode := range []string{"records", "bytes"} {
		t.Run(mode, func(t *testing.T) {
			c, a, b := persistentChain(t)
			if mode == "records" {
				_ = c.SetCompaction(2, 0)
			} else {
				_ = c.SetCompaction(0, 1)
			}
			tx := transfer(t, a, b.Address, 12, 0)
			if err := c.Submit(tx); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Mine(a.Address); err != nil {
				t.Fatal(err)
			}
			if c.journal.records != 1 {
				t.Fatal("automatic compaction did not reset event count", c.journal.records)
			}
			file, err := os.Open(c.path)
			if err != nil {
				t.Fatal(err)
			}
			var base diskState
			err = json.NewDecoder(file).Decode(&base)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			if len(base.Blocks) != 2 || len(base.Pending) != 1 {
				t.Fatal("compaction missed committed pool", len(base.Blocks), len(base.Pending))
			}
			restored, err := NewBlockchain(c.path)
			if err != nil {
				t.Fatal(err)
			}
			assertCache(t, restored)
			if balance(t, restored, b.Address) != 12 {
				t.Fatal("compacted append lost transfer")
			}
		})
	}
}
func TestCompactionInterruptedBeforeAndAfterReplacement(t *testing.T) {
	c, a, b := persistentChain(t)
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(c.path)
	temporary := filepath.Join(filepath.Dir(c.path), ".course-state-interrupted.tmp")
	if err := os.WriteFile(temporary, []byte(`{"version":`), 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(c.path)
	if !bytes.Equal(before, after) || len(restored.Pending()) != 1 {
		t.Fatal("unfinished temporary snapshot affected journal")
	}
	// A crash after atomic replacement but before in-memory rebase is recovered by reopening.
	if err = saveState(c.path, c.Blocks(), c.Pending()); err != nil {
		t.Fatal(err)
	}
	restored, err = NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restored.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	if balance(t, restored, b.Address) != 12 {
		t.Fatal("post-replacement restart lost transfer")
	}
}
func TestFailedCompactionKeepsOriginalJournalUsable(t *testing.T) {
	c, a, _ := persistentChain(t)
	original, _ := os.ReadFile(c.path)
	head := c.journal.head
	backup := c.path + ".backup"
	if err := os.Rename(c.path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Compact(); err == nil {
		t.Fatal("replacement of directory succeeded")
	}
	if c.journal.head != head {
		t.Fatal("failed compaction rebased journal")
	}
	saved, _ := os.ReadFile(backup)
	if !bytes.Equal(saved, original) {
		t.Fatal("old journal changed")
	}
	if err := os.Remove(c.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, c.path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Mine(a.Address); err != nil {
		t.Fatal(err)
	}
	restored, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	assertCache(t, restored)
}
func TestPeersPersistRemovedSeedsAndHealth(t *testing.T) {
	c, _, _ := persistentChain(t)
	self := "http://127.0.0.1:9001"
	removed := "http://127.0.0.1:9002"
	active := "http://127.0.0.1:9003"
	node, err := NewNode(c, self, []string{removed, active})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	if err = node.RemovePeer(removed); err != nil {
		t.Fatal(err)
	}
	node.peerResult(active, errors.New("test offline"))
	restoredChain, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := NewNode(restoredChain, self, []string{removed})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if len(restored.Peers()) != 1 || restored.Peers()[0] != active || restored.addPeer(removed) == nil {
		t.Fatal("removed seed returned after restart")
	}
	health := restored.PeerHealth()
	if len(health) != 1 || health[0].Failures != 1 || health[0].LastError != "test offline" || health[0].Status != "unknown" {
		t.Fatal(health)
	}
	if err = restored.registerPeer(removed, true); err != nil {
		t.Fatal(err)
	}
	third, err := NewNode(restoredChain, self, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	if len(third.Peers()) != 2 {
		t.Fatal("explicit readd not persisted")
	}
}
func TestPeerConfigFailureDoesNotApplyMutation(t *testing.T) {
	c, _, _ := persistentChain(t)
	peer := "http://127.0.0.1:9002"
	node, err := NewNode(c, "http://127.0.0.1:9001", []string{peer})
	if err != nil {
		t.Fatal(err)
	}
	defer node.mining.Close()
	original, _ := os.ReadFile(node.peerPath)
	backup := node.peerPath + ".backup"
	if err = os.Rename(node.peerPath, backup); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(node.peerPath, 0700); err != nil {
		t.Fatal(err)
	}
	if node.RemovePeer(peer) == nil || len(node.Peers()) != 1 {
		t.Fatal("failed remove changed active configuration")
	}
	if node.addPeer("http://127.0.0.1:9003") == nil || len(node.Peers()) != 1 {
		t.Fatal("failed add changed configuration")
	}
	saved, _ := os.ReadFile(backup)
	if !bytes.Equal(saved, original) {
		t.Fatal("failed write changed persisted configuration")
	}
	if err = os.Remove(node.peerPath); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(backup, node.peerPath); err != nil {
		t.Fatal(err)
	}
	if err = node.Close(); err != nil {
		t.Fatal(err)
	}
}
func TestPeerHealthFlushOnClose(t *testing.T) {
	c, _, _ := persistentChain(t)
	peer := "http://127.0.0.1:9002"
	node, err := NewNode(c, "", []string{peer})
	if err != nil {
		t.Fatal(err)
	}
	node.peerResult(peer, nil)
	node.peerResult(peer, nil)
	expected := node.PeerHealth()[0].LastSuccess
	if err = node.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := NewNode(c, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got := restored.PeerHealth()[0]
	if got.LastSuccess == nil || !got.LastSuccess.Equal(*expected) || got.Status != "unknown" {
		t.Fatal(got)
	}
}

func TestCorruptPeerConfigurationIsNotSilentlyReset(t *testing.T) {
	c, _, _ := persistentChain(t)
	path := c.path + ".peers.json"
	broken := []byte(`{"version":1,"network":"wrong","peers":[],"removed":[],"health":[]}`)
	if err := os.WriteFile(path, broken, 0600); err != nil {
		t.Fatal(err)
	}
	if node, err := NewNode(c, "", nil); err == nil {
		node.Close()
		t.Fatal("foreign configuration accepted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, broken) {
		t.Fatal("bad configuration was overwritten")
	}
}

type observedContext struct {
	context.Context
	calls atomic.Int32
	ready chan struct{}
}

func (c *observedContext) Err() error {
	if c.calls.Add(1) == 100 {
		close(c.ready)
	}
	return c.Context.Err()
}
func TestMiningCancellationDuringProofAndBeforeCommit(t *testing.T) {
	c, a, b := setupChain(t)
	tx := transfer(t, a, b.Address, 12, 0)
	if err := c.Submit(tx); err != nil {
		t.Fatal(err)
	}
	before := hashValue(c.Blocks())
	root, cancel := context.WithCancel(context.Background())
	ctx := &observedContext{Context: root, ready: make(chan struct{})}
	block := NewBlock(c.Latest(), a.Address, nil, time.Now().Unix())
	done := make(chan error, 1)
	go func() { done <- searchProof(ctx, &block, 64) }()
	select {
	case <-ctx.ready:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("proof search did not run")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || block.Header.Nonce < 99 {
			t.Fatal(err, block.Header.Nonce)
		}
	case <-time.After(time.Second):
		t.Fatal("proof ignored cancellation")
	}
	if _, err := c.MineContext(root, a.Address); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	valid := NewBlock(c.Latest(), a.Address, nil, time.Now().Unix())
	remine(t, &valid)
	if _, err := c.appendContext(root, valid); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if hashValue(c.Blocks()) != before || len(c.Pending()) != 1 {
		t.Fatal("cancellation changed ledger or pool")
	}
}
func TestMiningJobsCancelThroughHTTPAndCLI(t *testing.T) {
	c, a, _ := setupChain(t)
	node, server := testNode(t, c)
	node.mining.Close()
	node.mining = newMiningManager(func(ctx context.Context, _ string) (Block, error) { <-ctx.Done(); return Block{}, ctx.Err() })
	var job MiningJob
	if err := requestPeer(server.URL+"/mining", map[string]string{"miner": a.Address}, &job); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"mine-status", "--node", server.URL, "--job", job.ID}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"mine-cancel", "--node", server.URL, "--job", job.ID}); err != nil {
		t.Fatal(err)
	}
	if err := await("cancelled job", func() bool { known, e := node.mining.Get(job.ID); return e == nil && known.Status == "cancelled" }); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("GET", "/mining/unknown", nil))
	if response.Code != 404 {
		t.Fatal(response.Code)
	}
	if err := run([]string{"mine-start", "--node", server.URL, "--address", a.Address}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"mining-jobs", "--node", server.URL}); err != nil {
		t.Fatal(err)
	}
	node.mining.Close()
	if len(c.Blocks()) != 2 {
		t.Fatal("cancelled jobs mined a block")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	response = httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("POST", "/mine", strings.NewReader(string(encode(map[string]string{"miner": a.Address})))).WithContext(cancelled))
	if response.Code != 408 {
		t.Fatal(response.Code)
	}
}
func TestMiningCancellationAfterCommitDoesNotUndoBlock(t *testing.T) {
	c, a, _ := setupChain(t)
	committed := make(chan struct{})
	manager := newMiningManager(func(ctx context.Context, miner string) (Block, error) {
		block, err := c.MineContext(ctx, miner)
		close(committed)
		if err != nil {
			return Block{}, err
		}
		<-ctx.Done()
		return block, nil
	})
	defer manager.Close()
	job, err := manager.Start(a.Address)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-committed:
	case <-time.After(time.Second):
		t.Fatal("block did not commit")
	}
	if _, err = manager.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	if err = await("completed committed job", func() bool {
		known, e := manager.Get(job.ID)
		return e == nil && known.Status == "completed" && known.Block != nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(c.Blocks()) != 3 {
		t.Fatal("cancel undid a committed block")
	}
	if manager.List()[0].Block != nil {
		t.Fatal("job list should contain summaries, not full blocks")
	}
}
func TestMiningShutdownCancelsBoundedJobs(t *testing.T) {
	a, _ := newWallet()
	manager := newMiningManager(func(ctx context.Context, _ string) (Block, error) { <-ctx.Done(); return Block{}, ctx.Err() })
	defer manager.Close()
	for i := 0; i < 4; i++ {
		if _, err := manager.Start(a.Address); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := manager.Start(a.Address); err == nil {
		t.Fatal("unbounded active jobs")
	}
	manager.Close()
	for _, job := range manager.List() {
		if job.Status != "cancelled" {
			t.Fatal(job)
		}
	}
	if _, err := manager.Start(a.Address); err == nil {
		t.Fatal("shutdown allowed new task")
	}
}

func TestCompactCLI(t *testing.T) {
	c, _, _ := persistentChain(t)
	_, server := testNode(t, c)
	if err := run([]string{"compact", "--node", server.URL}); err != nil {
		t.Fatal(err)
	}
	if c.journal.records != 0 {
		t.Fatal("CLI did not compact")
	}
}

func TestCompactionWithConcurrentWriter(t *testing.T) {
	c, a, _ := persistentChain(t)
	_ = c.SetCompaction(2, 0)
	var group sync.WaitGroup
	failures := make(chan error, 2)
	group.Add(2)
	go func() {
		defer group.Done()
		for i := 0; i < 10; i++ {
			if _, err := c.Mine(a.Address); err != nil {
				failures <- err
				return
			}
		}
	}()
	go func() {
		defer group.Done()
		for i := 0; i < 10; i++ {
			if _, err := c.Compact(); err != nil {
				failures <- err
				return
			}
		}
	}()
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	restored, err := NewBlockchain(c.path)
	if err != nil {
		t.Fatal(err)
	}
	assertCache(t, restored)
	if restored.Latest().Header.Hash != c.Latest().Header.Hash {
		t.Fatal("concurrent compaction lost blocks")
	}
}
