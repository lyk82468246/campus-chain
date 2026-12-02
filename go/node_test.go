package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncStorageFailureIs503(t *testing.T) {
	remote, _, _ := testChain(t)
	peer := httptest.NewServer(&Node{chain: remote, peers: []string{}})
	defer peer.Close()
	local, _ := newChain("")
	parent := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(parent, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	local.path = filepath.Join(parent, "chain.json")
	node := &Node{chain: local, peers: []string{peer.URL}}
	response := httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/sync", strings.NewReader(`{}`)))
	if response.Code != 503 {
		t.Fatalf("got %d: %s", response.Code, response.Body.String())
	}
	if len(local.snapshot()) != 1 {
		t.Fatal("failed sync changed chain")
	}
	local.path = ""
	response = httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/sync", strings.NewReader(`{}`)))
	if response.Code != 200 || len(local.snapshot()) != 2 {
		t.Fatal("sync did not recover")
	}
}
