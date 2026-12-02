package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pageSize = 16
const maxPeers = 64

var peerClient = &http.Client{Timeout: 4 * time.Second}

type PeerHTTPError struct {
	Status int
	Body   string
}

func (e PeerHTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body) }

func requestPeer(address string, value any, target any) error {
	method := http.MethodGet
	var body io.Reader
	if value != nil {
		method = http.MethodPost
		body = bytes.NewReader(encode(value))
	}
	req, err := http.NewRequest(method, address, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := peerClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil {
		return err
	}
	if len(data) > 4*1024*1024 {
		return errors.New("peer response too large")
	}
	if response.StatusCode >= 400 {
		return PeerHTTPError{response.StatusCode, string(data)}
	}
	return decode(data, target)
}
func peerAddress(address string) (string, error) {
	u, err := url.Parse(strings.TrimRight(address, "/"))
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("peer must be an http://host:port origin")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("peer requires an explicit port")
	}
	return u.String(), nil
}

type Handshake struct {
	Version int64    `json:"version"`
	Network string   `json:"network"`
	Genesis string   `json:"genesis"`
	Address string   `json:"address"`
	Peers   []string `json:"peers"`
}
type Node struct {
	chain  *Blockchain
	self   string
	peerMu sync.RWMutex
	peers  map[string]bool
	syncMu sync.Mutex
}

func NewNode(chain *Blockchain, self string, peers []string) (*Node, error) {
	n := &Node{chain: chain, self: self, peers: map[string]bool{}}
	for _, address := range peers {
		if err := n.addPeer(address); err != nil {
			return nil, err
		}
	}
	return n, nil
}
func (n *Node) addPeer(address string) error {
	address, err := peerAddress(address)
	if err != nil {
		return err
	}
	if address == n.self {
		return nil
	}
	n.peerMu.Lock()
	defer n.peerMu.Unlock()
	if len(n.peers) >= maxPeers && !n.peers[address] {
		return errors.New("peer limit reached")
	}
	n.peers[address] = true
	return nil
}
func (n *Node) Peers() []string {
	n.peerMu.RLock()
	defer n.peerMu.RUnlock()
	peers := []string{}
	for peer := range n.peers {
		peers = append(peers, peer)
	}
	sort.Strings(peers)
	return peers
}
func (n *Node) hello() Handshake {
	return Handshake{ProtocolVersion, NetworkID, NewGenesisBlock().Header.Hash, n.self, n.Peers()}
}
func compatible(hello Handshake) bool {
	return hello.Version == ProtocolVersion && hello.Network == NetworkID && hello.Genesis == NewGenesisBlock().Header.Hash
}
func (n *Node) connect(address string) error {
	address, err := peerAddress(address)
	if err != nil {
		return err
	}
	var hello Handshake
	if err = requestPeer(address+"/handshake", n.hello(), &hello); err != nil {
		return err
	}
	if !compatible(hello) {
		return errors.New("incompatible peer network")
	}
	if err = n.addPeer(address); err != nil {
		return err
	}
	for _, peer := range hello.Peers {
		_ = n.addPeer(peer)
	}
	return nil
}

type blockPage struct {
	Version int64   `json:"version"`
	Network string  `json:"network"`
	Tip     string  `json:"tip"`
	Total   int     `json:"total"`
	From    int     `json:"from"`
	Blocks  []Block `json:"blocks"`
}

func (n *Node) fetchChain(address string, latest Block) ([]Block, error) {
	candidate := []Block{}
	total := latest.Header.Height + 1
	if total <= 0 || total > 100000 {
		return nil, errors.New("remote chain outside teaching node limit")
	}
	for int64(len(candidate)) < total {
		var page blockPage
		if err := requestPeer(fmt.Sprintf("%s/blocks?from=%d", address, len(candidate)), nil, &page); err != nil {
			return nil, err
		}
		if page.Version != ProtocolVersion || page.Network != NetworkID || page.Tip != latest.Header.Hash || int64(page.Total) != total || page.From != len(candidate) || len(page.Blocks) == 0 || len(page.Blocks) > pageSize {
			return nil, errors.New("remote chain changed or invalid page")
		}
		candidate = append(candidate, page.Blocks...)
		if int64(len(candidate)) > total {
			return nil, errors.New("too many blocks")
		}
	}
	if candidate[len(candidate)-1].Header.Hash != latest.Header.Hash {
		return nil, errors.New("chain tip mismatch")
	}
	return candidate, nil
}

type SyncResult struct {
	Adopted      bool `json:"adopted"`
	PeersReached int  `json:"peers_reached"`
	Pending      int  `json:"pending"`
}

func (n *Node) Synchronize() (SyncResult, error) {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	result := SyncResult{}
	for _, peer := range n.Peers() {
		if err := n.connect(peer); err != nil {
			continue
		}
		result.PeersReached++
		var latest Block
		if requestPeer(peer+"/latest", nil, &latest) != nil {
			continue
		}
		local := n.chain.Latest()
		if latest.Header.Height > local.Header.Height {
			var adopted bool
			var err error
			if latest.Header.Height == local.Header.Height+1 && latest.Header.PreviousHash == local.Header.Hash {
				adopted, err = n.chain.Append(latest)
			} else {
				var blocks []Block
				blocks, err = n.fetchChain(peer, latest)
				if err == nil {
					adopted, err = n.chain.Adopt(blocks)
				}
			}
			var storage StorageError
			if errors.As(err, &storage) {
				return result, err
			}
			result.Adopted = result.Adopted || adopted
		}
		var pending []Transaction
		if requestPeer(peer+"/transactions", nil, &pending) == nil {
			if err := n.chain.MergePool(pending); err != nil {
				var storage StorageError
				if errors.As(err, &storage) {
					return result, err
				}
			}
		}
	}
	result.Pending = len(n.chain.Pending())
	return result, nil
}
func (n *Node) autoSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	timer := time.NewTicker(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if _, err := n.Synchronize(); err != nil {
				log.Printf("automatic sync failed: %v", err)
			}
		}
	}
}
func (n *Node) broadcast(path string, value any) {
	for _, peer := range n.Peers() {
		var result map[string]any
		_ = requestPeer(peer+path, value, &result)
	}
}
func respond(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(encode(value))
}
func apiError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var storage StorageError
	if errors.As(err, &storage) {
		code = http.StatusServiceUnavailable
	}
	respond(w, code, map[string]string{"error": err.Error()})
}
func (n *Node) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if r.Method == http.MethodGet {
		switch {
		case path == "/" || path == "/status":
			latest := n.chain.Latest()
			respond(w, 200, map[string]any{"version": ProtocolVersion, "network": NetworkID, "height": latest.Header.Height, "tip": latest.Header.Hash, "peers": n.Peers(), "pending": len(n.chain.Pending())})
		case path == "/latest":
			respond(w, 200, n.chain.Latest())
		case path == "/peers":
			respond(w, 200, n.Peers())
		case path == "/transactions":
			respond(w, 200, n.chain.Pending())
		case path == "/blocks":
			from := 0
			var err error
			if raw := r.URL.Query().Get("from"); raw != "" {
				from, err = strconv.Atoi(raw)
			}
			blocks := n.chain.Blocks()
			if err != nil || from < 0 || from > len(blocks) {
				apiError(w, errors.New("invalid block offset"))
				return
			}
			end := from + pageSize
			if end > len(blocks) {
				end = len(blocks)
			}
			respond(w, 200, blockPage{ProtocolVersion, NetworkID, blocks[len(blocks)-1].Header.Hash, len(blocks), from, blocks[from:end]})
		case strings.HasPrefix(path, "/accounts/"):
			account, err := n.chain.Account(strings.TrimPrefix(path, "/accounts/"))
			if err != nil {
				apiError(w, err)
				return
			}
			respond(w, 200, account)
		default:
			respond(w, 404, map[string]string{"error": "not found"})
		}
		return
	}
	if r.Method != http.MethodPost {
		respond(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024*1024))
	if err != nil {
		apiError(w, errors.New("request too large"))
		return
	}
	var result any
	code := 200
	switch path {
	case "/handshake":
		var hello Handshake
		err = decode(data, &hello)
		if err == nil && !compatible(hello) {
			err = errors.New("incompatible peer network")
		}
		if err == nil && hello.Address != "" {
			err = n.addPeer(hello.Address)
		}
		result = n.hello()
	case "/peers":
		var value struct {
			Address string `json:"address"`
		}
		err = decode(data, &value)
		if err == nil {
			err = n.connect(value.Address)
		}
		result = n.Peers()
	case "/transactions", "/receive-transaction":
		var tx Transaction
		err = decode(data, &tx)
		if err == nil {
			err = n.chain.Submit(tx)
		}
		if err == nil && path == "/transactions" {
			n.broadcast("/receive-transaction", tx)
		}
		result = map[string]string{"hash": tx.Hash}
		code = 201
	case "/mine":
		var value struct {
			Miner string `json:"miner"`
		}
		err = decode(data, &value)
		if err == nil {
			var block Block
			block, err = n.chain.Mine(value.Miner)
			result = block
			if err == nil {
				n.broadcast("/receive-block", block)
			}
		}
		code = 201
	case "/receive-block":
		var block Block
		err = decode(data, &block)
		if err == nil {
			var accepted bool
			accepted, err = n.chain.Append(block)
			result = map[string]bool{"accepted": accepted}
		}
	case "/sync":
		var value struct{}
		err = decode(data, &value)
		if err == nil {
			result, err = n.Synchronize()
		}
	default:
		respond(w, 404, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	respond(w, code, result)
}
