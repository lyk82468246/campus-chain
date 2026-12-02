package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testNode(t *testing.T, chain *Blockchain) (*Node, *httptest.Server) {
	t.Helper()
	node, err := NewNode(chain, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(node)
	node.self = server.URL
	t.Cleanup(server.Close)
	t.Cleanup(func() { _ = node.Close() })
	return node, server
}
func TestHandshakeAndLateJoinPoolSync(t *testing.T) {
	remote, a, b := setupChain(t)
	tx := transfer(t, a, b.Address, 12, 0)
	if err := remote.Submit(tx); err != nil {
		t.Fatal(err)
	}
	seed, server := testNode(t, remote)
	local, err := NewBlockchain("")
	if err != nil {
		t.Fatal(err)
	}
	joiner, _ := testNode(t, local)
	if err = joiner.addPeer(server.URL); err != nil {
		t.Fatal(err)
	}
	result, err := joiner.Synchronize()
	if err != nil || !result.Adopted || result.PeersReached != 1 {
		t.Fatal(result, err)
	}
	if len(local.Pending()) != 1 || local.Pending()[0].Hash != tx.Hash {
		t.Fatal("late join lost transaction")
	}
	if len(seed.Peers()) != 1 {
		t.Fatal("handshake did not exchange node address")
	}
	if _, err = joiner.Synchronize(); err != nil || len(local.Pending()) != 1 {
		t.Fatal("pool sync duplicates", err)
	}
}
func TestPagedCatchupAndNewBlock(t *testing.T) {
	remote, a, _ := setupChain(t)
	for i := 0; i < pageSize+2; i++ {
		if _, err := remote.Mine(a.Address); err != nil {
			t.Fatal(err)
		}
	}
	_, server := testNode(t, remote)
	local, _ := NewBlockchain("")
	joiner, _ := testNode(t, local)
	if err := joiner.addPeer(server.URL); err != nil {
		t.Fatal(err)
	}
	if result, err := joiner.Synchronize(); err != nil || !result.Adopted {
		t.Fatal(result, err)
	}
	if local.Latest().Header.Hash != remote.Latest().Header.Hash {
		t.Fatal("paged chain differs")
	}
	next, err := remote.Mine(a.Address)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	joiner.ServeHTTP(response, httptest.NewRequest("POST", "/receive-block", bytes.NewReader(encode(next))))
	if response.Code != 201 && response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if local.Latest().Header.Hash != next.Header.Hash {
		t.Fatal("single block not adopted")
	}
}
func TestSyncStorageErrorAndRecovery(t *testing.T) {
	remote, _, _ := setupChain(t)
	_, server := testNode(t, remote)
	local, _ := NewBlockchain("")
	parent := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(parent, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	node, err := NewNode(local, "", []string{server.URL})
	if err != nil {
		t.Fatal(err)
	}
	local.path = filepath.Join(parent, "state.json")
	response := httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("POST", "/sync", strings.NewReader(`{}`)))
	if response.Code != 503 || len(local.Blocks()) != 1 {
		t.Fatal(response.Code, response.Body.String())
	}
	local.path = ""
	response = httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("POST", "/sync", strings.NewReader(`{}`)))
	if response.Code != 200 || len(local.Blocks()) != 2 {
		t.Fatal("sync did not recover")
	}
}
func TestRejectMalformedAndForeignMessages(t *testing.T) {
	chain, _, _ := setupChain(t)
	node, _ := NewNode(chain, "", nil)
	for _, example := range []struct{ path, body string }{
		{"/transactions", `null`}, {"/transactions", `{}`}, {"/receive-block", `[]`}, {"/mine", `{"miner":null}`},
		{"/handshake", `{"version":1,"network":"old","genesis":"bad","address":"http://127.0.0.1:1","peers":[]}`},
	} {
		response := httptest.NewRecorder()
		node.ServeHTTP(response, httptest.NewRequest("POST", example.path, strings.NewReader(example.body)))
		if response.Code != 400 {
			t.Fatal(example.path, response.Code)
		}
	}
	if len(node.Peers()) != 0 {
		t.Fatal("foreign peer registered")
	}
	for _, path := range []string{"/blocks?from=-1", "/blocks?from=bad", "/blocks?from=100"} {
		response := httptest.NewRecorder()
		node.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		if response.Code != 400 {
			t.Fatal(path, response.Code)
		}
	}
}
func TestMiningRequestDoesNotBlockQueries(t *testing.T) {
	chain, a, _ := setupChain(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	// Keep /mine active in peer broadcasting after its PoW completes.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		respond(w, 200, map[string]bool{"accepted": true})
	}))
	defer peer.Close()
	node, _ := NewNode(chain, "", []string{peer.URL})
	server := httptest.NewServer(node)
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		var block Block
		done <- requestPeer(server.URL+"/mine", map[string]string{"miner": a.Address}, &block)
	}()
	defer close(release)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("mining did not reach broadcast")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/status", nil)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("status blocked by mining", err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	// release is closed by defer; do not wait for the blocked mining request here.
}

func TestCLIWalletTransferAndQueries(t *testing.T) {
	chain, err := NewBlockchain("")
	if err != nil {
		t.Fatal(err)
	}
	_, server := testNode(t, chain)
	file := filepath.Join(t.TempDir(), "wallet.json")
	if err = run([]string{"wallet", "--file", file}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var alice Wallet
	if err = decode(original, &alice); err != nil {
		t.Fatal(err)
	}
	if run([]string{"wallet", "--file", file}) == nil {
		t.Fatal("wallet overwritten")
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(original, after) {
		t.Fatal("wallet changed")
	}
	bob, err := newWallet()
	if err != nil {
		t.Fatal(err)
	}
	commands := [][]string{
		{"mine", "--address", alice.Address},
		{"send", "--file", file, "--to", bob.Address, "--amount", "12"},
		{"pending"}, {"mine", "--address", alice.Address},
		{"balance", "--address", bob.Address}, {"blocks"}, {"status"}, {"peers"}, {"sync"},
	}
	for _, arguments := range commands {
		if err = run(append(arguments, "--node", server.URL)); err != nil {
			t.Fatal(arguments, err)
		}
	}
	if balance(t, chain, bob.Address) != 12 || balance(t, chain, alice.Address) != 88 {
		t.Fatal("CLI transfer failed")
	}
}

func TestPartitionRecoveryRestoresOrphanTransfer(t *testing.T) {
	first, alice, bob := setupChain(t)
	second, _ := NewBlockchain("")
	isolated, _ := NewBlockchain("")
	if _, err := second.Adopt(first.Blocks()); err != nil {
		t.Fatal(err)
	}
	if _, err := isolated.Adopt(first.Blocks()); err != nil {
		t.Fatal(err)
	}
	a, serverA := testNode(t, first)
	b, serverB := testNode(t, second)
	c, _ := NewNode(isolated, "", []string{serverA.URL})
	var partition atomic.Bool
	partition.Store(true)
	serverC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if partition.Load() {
			respond(w, 503, map[string]string{"error": "partitioned"})
			return
		}
		c.ServeHTTP(w, r)
	}))
	defer serverC.Close()
	c.self = serverC.URL
	for _, pair := range []struct {
		node *Node
		url  string
	}{{a, serverB.URL}, {a, serverC.URL}, {b, serverA.URL}, {b, serverC.URL}} {
		if err := pair.node.addPeer(pair.url); err != nil {
			t.Fatal(err)
		}
	}
	orphan := transfer(t, alice, bob.Address, 12, 0)
	if err := isolated.Submit(orphan); err != nil {
		t.Fatal(err)
	}
	if _, err := isolated.Mine(bob.Address); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := first.Mine(alice.Address); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Synchronize(); err != nil {
		t.Fatal(err)
	}
	if first.Latest().Header.Hash == isolated.Latest().Header.Hash {
		t.Fatal("test did not create divergent branches")
	}
	// The isolated node does not initiate requests while the link is down.
	if first.Latest().Header.Hash != second.Latest().Header.Hash || len(first.Pending()) != 0 {
		t.Fatal("partition leaked branch or transaction")
	}
	partition.Store(false)
	if result, err := c.Synchronize(); err != nil || !result.Adopted {
		t.Fatal(result, err)
	}
	if len(isolated.Pending()) != 1 || isolated.Pending()[0].Hash != orphan.Hash || isolated.Pending()[0].Type != "transfer" {
		t.Fatal("orphan transfer not restored, or coinbase restored")
	}
	if _, err := a.Synchronize(); err != nil {
		t.Fatal(err)
	}
	if len(first.Pending()) != 1 {
		t.Fatal("restored transaction not shared")
	}
	confirmed, err := first.Mine(bob.Address)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []*Node{b, c} {
		if _, err = node.Synchronize(); err != nil {
			t.Fatal(err)
		}
	}
	for _, chain := range []*Blockchain{first, second, isolated} {
		if chain.Latest().Header.Hash != confirmed.Header.Hash || len(chain.Pending()) != 0 || balance(t, chain, alice.Address) != 138 || balance(t, chain, bob.Address) != 62 {
			t.Fatal("partition recovery state differs")
		}
	}
}
