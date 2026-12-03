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
	return requestJSON(context.Background(), peerClient, address, value, target)
}
func requestPeerContext(ctx context.Context, address string, value any, target any) error {
	return requestJSON(ctx, peerClient, address, value, target)
}
func requestJSON(ctx context.Context, client *http.Client, address string, value any, target any) error {
	method := http.MethodGet
	var body io.Reader
	if value != nil {
		method = http.MethodPost
		body = bytes.NewReader(encode(value))
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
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
	chain        *Blockchain
	self         string
	peerMu       sync.RWMutex
	peers        map[string]bool
	health       map[string]PeerHealth
	removed      map[string]bool
	syncMu       sync.Mutex
	peerPath     string
	lastPeerSave time.Time
	peerDirty    bool
	mining       *miningManager
}

func NewNode(chain *Blockchain, self string, peers []string) (*Node, error) {
	n := &Node{chain: chain, self: self, peers: map[string]bool{}, health: map[string]PeerHealth{}, removed: map[string]bool{}}
	if chain.path != "" {
		n.peerPath = chain.path + ".peers.json"
	}
	if err := n.loadPeers(); err != nil {
		return nil, err
	}
	for _, address := range peers {
		canonical, err := peerAddress(address)
		if err != nil {
			return nil, err
		}
		if canonical != self && !n.removed[canonical] {
			n.peers[canonical] = true
		}
	}
	if len(n.peers) > maxPeers {
		return nil, errors.New("peer limit reached")
	}
	if err := n.FlushPeers(); err != nil {
		return nil, err
	}
	n.mining = newMiningManager(func(ctx context.Context, miner string) (Block, error) {
		block, err := chain.MineContext(ctx, miner)
		if err == nil {
			n.broadcastContext(ctx, "/receive-block", block)
		}
		return block, err
	})
	return n, nil
}
func (n *Node) addPeer(address string) error {
	return n.registerPeer(address, false)
}
func (n *Node) registerPeer(address string, explicit bool) error {
	address, err := peerAddress(address)
	if err != nil {
		return err
	}
	if address == n.self {
		return nil
	}
	n.peerMu.Lock()
	defer n.peerMu.Unlock()
	if n.removed[address] && !explicit {
		return errors.New("peer explicitly removed")
	}
	if len(n.peers) >= maxPeers && !n.peers[address] {
		return errors.New("peer limit reached")
	}
	if n.peers[address] && !n.removed[address] {
		return nil
	}
	peers := copyPeerSet(n.peers)
	removed := copyPeerSet(n.removed)
	peers[address] = true
	delete(removed, address)
	return n.commitPeersLocked(peers, removed)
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
	return n.connectPeer(address, false)
}
func (n *Node) connectPeer(address string, explicit bool) error {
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
	if err = n.registerPeer(address, explicit); err != nil {
		return err
	}
	for _, peer := range hello.Peers {
		if err = n.addPeer(peer); err != nil {
			var storage StorageError
			if errors.As(err, &storage) {
				return err
			}
		}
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

// Probe the local tip at the peer. An extending peer only needs to send its suffix.
func (n *Node) fetchExtension(address string, latest, local Block) ([]Block, bool, error) {
	var anchor blockPage
	if err := requestPeer(fmt.Sprintf("%s/blocks?from=%d", address, local.Header.Height), nil, &anchor); err != nil {
		return nil, false, err
	}
	total := latest.Header.Height + 1
	if anchor.Version != ProtocolVersion || anchor.Network != NetworkID || anchor.Tip != latest.Header.Hash || int64(anchor.Total) != total || int64(anchor.From) != local.Header.Height || len(anchor.Blocks) == 0 {
		return nil, false, errors.New("invalid extension anchor")
	}
	if anchor.Blocks[0].Header.Hash != local.Header.Hash {
		blocks, err := n.fetchChain(address, latest)
		return blocks, false, err
	}
	result := []Block{}
	offset := local.Header.Height + 1
	for offset < total {
		var page blockPage
		if err := requestPeer(fmt.Sprintf("%s/blocks?from=%d", address, offset), nil, &page); err != nil {
			return nil, true, err
		}
		if page.Version != ProtocolVersion || page.Network != NetworkID || page.Tip != latest.Header.Hash || int64(page.Total) != total || int64(page.From) != offset || len(page.Blocks) == 0 || len(page.Blocks) > pageSize {
			return nil, true, errors.New("remote extension changed")
		}
		result = append(result, page.Blocks...)
		offset += int64(len(page.Blocks))
		if offset > total {
			return nil, true, errors.New("too many extension blocks")
		}
	}
	if len(result) == 0 || result[len(result)-1].Header.Hash != latest.Header.Hash {
		return nil, true, errors.New("extension tip mismatch")
	}
	return result, true, nil
}

type SyncResult struct {
	Adopted      bool `json:"adopted"`
	PeersReached int  `json:"peers_reached"`
	Pending      int  `json:"pending"`
}

func (n *Node) Synchronize() (SyncResult, error) {
	return n.synchronize(true)
}
func (n *Node) synchronize(force bool) (SyncResult, error) {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	result := SyncResult{}
	for _, peer := range n.Peers() {
		if !force && !n.canTry(peer, time.Now()) {
			continue
		}
		if err := n.connect(peer); err != nil {
			var storage StorageError
			if errors.As(err, &storage) {
				return result, err
			}
			n.peerResult(peer, err)
			continue
		}
		result.PeersReached++
		var latest Block
		if err := requestPeer(peer+"/latest", nil, &latest); err != nil {
			n.peerResult(peer, err)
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
				var extension bool
				blocks, extension, err = n.fetchExtension(peer, latest, local)
				if err == nil {
					if extension {
						for _, block := range blocks {
							var ok bool
							ok, err = n.chain.Append(block)
							adopted = adopted || ok
							if err != nil {
								break
							}
						}
					} else {
						adopted, err = n.chain.Adopt(blocks)
					}
				}
			}
			var storage StorageError
			if errors.As(err, &storage) {
				return result, err
			}
			if err != nil {
				n.peerResult(peer, err)
				continue
			}
			result.Adopted = result.Adopted || adopted
		}
		var pending []Transaction
		if err := requestPeer(peer+"/transactions", nil, &pending); err == nil {
			if err := n.chain.MergePool(pending); err != nil {
				var storage StorageError
				if errors.As(err, &storage) {
					return result, err
				}
				n.peerResult(peer, err)
				continue
			}
		} else {
			n.peerResult(peer, err)
			continue
		}
		n.peerResult(peer, nil)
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
			if ctx.Err() != nil {
				return
			}
			if _, err := n.synchronize(false); err != nil {
				log.Printf("automatic sync failed: %v", err)
			}
		}
	}
}
func (n *Node) broadcast(path string, value any) {
	n.broadcastContext(context.Background(), path, value)
}
func (n *Node) broadcastContext(ctx context.Context, path string, value any) {
	for _, peer := range n.Peers() {
		if ctx.Err() != nil {
			return
		}
		if !n.canTry(peer, time.Now()) {
			continue
		}
		var result map[string]any
		err := requestPeerContext(ctx, peer+path, value, &result)
		if ctx.Err() != nil {
			return
		}
		var response PeerHTTPError
		if errors.As(err, &response) && response.Status >= 400 && response.Status < 500 {
			err = nil
		}
		n.peerResult(peer, err)
	}
}
func respond(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(encode(value))
}

func queryInteger(r *http.Request, name string, fallback int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, errors.New("invalid " + name)
	}
	return value, nil
}
func apiError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var storage StorageError
	if errors.As(err, &storage) {
		code = http.StatusServiceUnavailable
		log.Printf("storage failure: %v", storage.Cause)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrJobNotFound) {
		code = http.StatusNotFound
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		code = http.StatusRequestTimeout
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
		case path == "/peers/health":
			respond(w, 200, n.PeerHealth())
		case path == "/transactions":
			respond(w, 200, n.chain.Pending())
		case path == "/mining":
			respond(w, 200, n.mining.List())
		case strings.HasPrefix(path, "/mining/"):
			job, err := n.mining.Get(strings.TrimPrefix(path, "/mining/"))
			if err != nil {
				apiError(w, err)
				return
			}
			respond(w, 200, job)
		case strings.HasPrefix(path, "/transactions/"):
			result, err := n.chain.Transaction(strings.TrimPrefix(path, "/transactions/"))
			if err != nil {
				apiError(w, err)
				return
			}
			respond(w, 200, result)
		case path == "/blocks":
			from := 0
			var err error
			if raw := r.URL.Query().Get("from"); raw != "" {
				from, err = strconv.Atoi(raw)
			}
			page, pageErr := n.chain.BlockPage(from, pageSize)
			if err != nil || pageErr != nil {
				apiError(w, errors.New("invalid block offset"))
				return
			}
			respond(w, 200, page)
		case strings.HasPrefix(path, "/history/"):
			offset, err := queryInteger(r, "offset", 0)
			if err != nil {
				apiError(w, err)
				return
			}
			limit, err := queryInteger(r, "limit", 50)
			if err != nil {
				apiError(w, err)
				return
			}
			page, err := n.chain.History(strings.TrimPrefix(path, "/history/"), offset, limit)
			if err != nil {
				apiError(w, err)
				return
			}
			respond(w, 200, page)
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
			value.Address, err = peerAddress(value.Address)
			if err == nil {
				err = n.connectPeer(value.Address, true)
				n.peerResult(value.Address, err)
			}
		}
		result = n.Peers()
	case "/peers/remove":
		var value struct {
			Address string `json:"address"`
		}
		err = decode(data, &value)
		if err == nil {
			err = n.RemovePeer(value.Address)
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
			block, err = n.chain.MineContext(r.Context(), value.Miner)
			result = block
			if err == nil {
				n.broadcastContext(r.Context(), "/receive-block", block)
			}
		}
		code = 201
	case "/compact":
		var value struct{}
		err = decode(data, &value)
		if err == nil {
			result, err = n.chain.Compact()
		}
	case "/mining":
		var value struct {
			Miner string `json:"miner"`
		}
		err = decode(data, &value)
		if err == nil {
			result, err = n.mining.Start(value.Miner)
		}
		code = http.StatusAccepted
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
		if strings.HasPrefix(path, "/mining/") && strings.HasSuffix(path, "/cancel") {
			var value struct{}
			err = decode(data, &value)
			if err == nil {
				id := strings.TrimSuffix(strings.TrimPrefix(path, "/mining/"), "/cancel")
				result, err = n.mining.Cancel(id)
			}
		} else {
			respond(w, 404, map[string]string{"error": "not found"})
			return
		}
	}
	if err != nil {
		apiError(w, err)
		return
	}
	respond(w, code, result)
}
