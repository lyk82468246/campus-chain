package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/exec"
)

type peerConn struct {
	addr         string
	conn         net.Conn
	inbound      bool
	writeMu      sync.Mutex
	batchMu      sync.Mutex
	lastBatchTip crypto.Hash
}

func (p *peerConn) setLastBatchTip(h crypto.Hash) {
	p.batchMu.Lock()
	p.lastBatchTip = h
	p.batchMu.Unlock()
}

func (p *peerConn) consumeBatchTip(h crypto.Hash) bool {
	p.batchMu.Lock()
	defer p.batchMu.Unlock()
	if !p.lastBatchTip.IsZero() && p.lastBatchTip == h {
		p.lastBatchTip = crypto.ZeroHash
		return true
	}
	return false
}

func (p *peerConn) send(msgType byte, payload []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return WriteFrame(p.conn, msgType, payload)
}

type partialCompact struct {
	header  core.BlockHeader
	txs     []core.Transaction
	missing []uint32
}

const maxPendingCompact = 32

// Node runs a native binary TCP P2P server (Headers-First + BlockLocator + Inv/GetData
// + BIP-152 Compact Blocks + SPV Proof serving) alongside an optional HTTP JSON RPC endpoint.
type Node struct {
	bc          *chain.Blockchain
	p2pLn       net.Listener
	p2pAddr     string
	rpcSrv      *http.Server
	rpcLn       net.Listener
	rpcAddr     string
	peerMu      sync.RWMutex
	peers       map[string]*peerConn
	ephemeral   map[net.Conn]struct{}
	knownPeers  map[string]struct{}
	compactMu   sync.Mutex
	compactPend map[crypto.Hash]*partialCompact
	closed      atomic.Bool
	wg          sync.WaitGroup
	stopCh      chan struct{}
	mineWorkers int

	// Compact-block observability counters (for verification & benchmarks).
	CompactReconstructed atomic.Uint64
	CompactGapRequests   atomic.Uint64

	// Optional malicious-node simulation toggle (0 = honest full node).
	tamperBalanceDelta atomic.Uint64
}

type NodeConfig struct {
	P2PAddr     string // e.g. "127.0.0.1:19001" or "127.0.0.1:0"
	RPCAddr     string // optional local HTTP RPC, e.g. "127.0.0.1:18001"
	SeedPeers   []string
	MineWorkers int
}

func NewNode(bc *chain.Blockchain, cfg NodeConfig) (*Node, error) {
	if cfg.P2PAddr == "" {
		cfg.P2PAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", cfg.P2PAddr)
	if err != nil {
		return nil, err
	}
	n := &Node{
		bc:          bc,
		p2pLn:       ln,
		p2pAddr:     ln.Addr().String(),
		peers:       make(map[string]*peerConn),
		ephemeral:   make(map[net.Conn]struct{}),
		knownPeers:  make(map[string]struct{}),
		compactPend: make(map[crypto.Hash]*partialCompact),
		stopCh:      make(chan struct{}),
		mineWorkers: cfg.MineWorkers,
	}

	if cfg.RPCAddr != "" {
		rpcLn, err := net.Listen("tcp", cfg.RPCAddr)
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		n.rpcLn = rpcLn
		n.rpcAddr = rpcLn.Addr().String()
		n.rpcSrv = &http.Server{Handler: n.rpcHandler()}
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			_ = n.rpcSrv.Serve(rpcLn)
		}()
	}

	n.wg.Add(1)
	go n.acceptLoop()

	for _, seed := range cfg.SeedPeers {
		seed = strings.TrimSpace(seed)
		if seed != "" && seed != n.p2pAddr {
			_ = n.Connect(seed)
		}
	}
	return n, nil
}

func (n *Node) P2PAddr() string { return n.p2pAddr }
func (n *Node) RPCAddr() string { return n.rpcAddr }
func (n *Node) Chain() *chain.Blockchain { return n.bc }

// SetTamperBalanceDelta simulates a malicious full node forging balances in state proof replies.
func (n *Node) SetTamperBalanceDelta(delta uint64) {
	n.tamperBalanceDelta.Store(delta)
}

func (n *Node) Peers() []string {
	n.peerMu.RLock()
	defer n.peerMu.RUnlock()
	out := make([]string, 0, len(n.peers))
	for addr := range n.peers {
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

func (n *Node) Close() error {
	if !n.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(n.stopCh)
	_ = n.p2pLn.Close()
	if n.rpcSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = n.rpcSrv.Shutdown(ctx)
		cancel()
	}
	n.peerMu.Lock()
	for _, p := range n.peers {
		_ = p.conn.Close()
	}
	for c := range n.ephemeral {
		_ = c.Close()
	}
	n.peers = make(map[string]*peerConn)
	n.ephemeral = make(map[net.Conn]struct{})
	n.peerMu.Unlock()
	n.wg.Wait()
	return nil
}

func (n *Node) versionMsg() VersionMsg {
	return VersionMsg{
		Version:    core.ProtocolVersion,
		Network:    core.NetworkMagic,
		Genesis:    n.bc.GenesisHash(),
		Height:     n.bc.Height(),
		TotalWork:  n.bc.TipWork(),
		ListenAddr: n.p2pAddr,
		Peers:      n.Peers(),
	}
}

func (n *Node) acceptLoop() {
	defer n.wg.Done()
	for {
		conn, err := n.p2pLn.Accept()
		if err != nil {
			if n.closed.Load() {
				return
			}
			continue
		}
		n.wg.Add(1)
		go func(c net.Conn) {
			defer n.wg.Done()
			n.handleInbound(c)
		}(conn)
	}
}

func (n *Node) Connect(addr string) error {
	if addr == "" || addr == n.p2pAddr {
		return nil
	}
	n.peerMu.RLock()
	_, already := n.peers[addr]
	n.peerMu.RUnlock()
	if already {
		return nil
	}

	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	pc := &peerConn{addr: addr, conn: conn}
	if err := pc.send(MsgVersion, n.versionMsg().MarshalBinary()); err != nil {
		_ = conn.Close()
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	mType, payload, err := ReadFrame(conn)
	if err != nil || mType != MsgVersion {
		_ = conn.Close()
		return errors.New("handshake failed: expected Version")
	}
	remoteVer, err := UnmarshalVersion(payload)
	if err != nil || !n.compatible(remoteVer) {
		_ = conn.Close()
		return errors.New("incompatible peer protocol or genesis")
	}
	if err := pc.send(MsgVerAck, nil); err != nil {
		_ = conn.Close()
		return err
	}
	mType, _, err = ReadFrame(conn)
	if err != nil || mType != MsgVerAck {
		_ = conn.Close()
		return errors.New("handshake failed: expected VerAck")
	}
	_ = conn.SetReadDeadline(time.Time{})

	if remoteVer.ListenAddr != "" {
		pc.addr = remoteVer.ListenAddr
	}
	n.registerPeer(pc, remoteVer, false)
	return nil
}

func (n *Node) handleInbound(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	mType, payload, err := ReadFrame(conn)
	if err != nil || mType != MsgVersion {
		_ = conn.Close()
		return
	}
	remoteVer, err := UnmarshalVersion(payload)
	if err != nil || !n.compatible(remoteVer) {
		_ = conn.Close()
		return
	}
	pc := &peerConn{addr: remoteVer.ListenAddr, conn: conn, inbound: true}
	if pc.addr == "" {
		pc.addr = conn.RemoteAddr().String()
	}
	if err := pc.send(MsgVersion, n.versionMsg().MarshalBinary()); err != nil {
		_ = conn.Close()
		return
	}
	mType, _, err = ReadFrame(conn)
	if err != nil || mType != MsgVerAck {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	// Ephemeral SPV light clients advertise an empty ListenAddr; serve their read-only requests
	// with a bounded idle deadline and track the socket so Node.Close() never deadlocks.
	if remoteVer.ListenAddr == "" {
		n.peerMu.Lock()
		if n.closed.Load() {
			n.peerMu.Unlock()
			_ = conn.Close()
			return
		}
		n.ephemeral[conn] = struct{}{}
		n.peerMu.Unlock()
		defer func() {
			n.peerMu.Lock()
			delete(n.ephemeral, conn)
			n.peerMu.Unlock()
		}()
		if err := pc.send(MsgVerAck, nil); err != nil {
			_ = conn.Close()
			return
		}
		n.readLoop(pc, false)
		return
	}
	n.registerPeer(pc, remoteVer, true)
}

func (n *Node) compatible(v VersionMsg) bool {
	return v.Version == core.ProtocolVersion && v.Network == core.NetworkMagic && v.Genesis == n.bc.GenesisHash()
}

func (n *Node) registerPeer(pc *peerConn, remoteVer VersionMsg, sendVerAck bool) {
	if sendVerAck {
		pc.writeMu.Lock()
	}
	n.peerMu.Lock()
	if n.closed.Load() {
		n.peerMu.Unlock()
		if sendVerAck {
			pc.writeMu.Unlock()
		}
		_ = pc.conn.Close()
		return
	}
	oldPeer := n.peers[pc.addr]
	if oldPeer != nil && oldPeer.inbound != pc.inbound {
		// Deterministic simultaneous-connect tie-breaker:
		// Keep the socket initiated by the lexicographically smaller P2P address
		// (outbound when n.p2pAddr < pc.addr; inbound when n.p2pAddr > pc.addr).
		// Both peers independently agree on the exact same surviving TCP connection.
		preferNew := (n.p2pAddr < pc.addr && !pc.inbound) || (n.p2pAddr > pc.addr && pc.inbound)
		if !preferNew {
			n.peerMu.Unlock()
			if sendVerAck {
				_ = pc.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_ = WriteFrame(pc.conn, MsgVerAck, nil)
				pc.writeMu.Unlock()
			}
			_ = pc.conn.Close()
			return
		}
	}
	n.peers[pc.addr] = pc
	n.knownPeers[pc.addr] = struct{}{}
	n.wg.Add(1) // tracked atomically under peerMu while !closed -> cannot race with Close().wg.Wait()
	var toDial []string
	for _, p := range remoteVer.Peers {
		if p != "" && p != n.p2pAddr {
			if _, ok := n.peers[p]; !ok {
				toDial = append(toDial, p)
			}
		}
	}
	n.wg.Add(len(toDial))
	n.peerMu.Unlock()

	if sendVerAck {
		_ = pc.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err := WriteFrame(pc.conn, MsgVerAck, nil)
		pc.writeMu.Unlock()
		if err != nil {
			_ = pc.conn.Close()
		}
	}
	if oldPeer != nil {
		_ = oldPeer.conn.Close()
	}

	// Kick off Headers-First sync if peer has strictly more work or higher height, and pull mempool.
	if remoteVer.TotalWork != nil && remoteVer.TotalWork.Cmp(n.bc.TipWork()) > 0 {
		_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
	}
	_ = pc.send(MsgGetMempool, nil)

	// Opportunistically connect to peers advertised in handshake.
	for _, p := range toDial {
		go func(target string) {
			defer n.wg.Done()
			if !n.closed.Load() {
				_ = n.Connect(target)
			}
		}(p)
	}

	go func() {
		defer n.wg.Done()
		n.readLoop(pc, true)
	}()
}

func (n *Node) readLoop(pc *peerConn, registered bool) {
	defer func() {
		_ = pc.conn.Close()
		if registered {
			n.peerMu.Lock()
			if cur, ok := n.peers[pc.addr]; ok && cur == pc {
				delete(n.peers, pc.addr)
			}
			n.peerMu.Unlock()
		}
	}()
	for {
		if !registered {
			_ = pc.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		}
		mType, payload, err := ReadFrame(pc.conn)
		if err != nil {
			return
		}
		n.dispatch(pc, mType, payload)
	}
}

func (n *Node) dispatch(pc *peerConn, msgType byte, payload []byte) {
	switch msgType {
	case MsgInv:
		items, err := DecodeInv(payload)
		if err != nil {
			return
		}
		var want []InvItem
		for _, it := range items {
			if it.Type == InvBlock && !n.bc.HasBlock(it.Hash) {
				want = append(want, it)
			} else if it.Type == InvTx {
				if _, _, _, _, exists := n.bc.TxStatus(it.Hash); !exists {
					want = append(want, it)
				}
			}
		}
		if len(want) > 0 {
			_ = pc.send(MsgGetData, EncodeInv(want))
		}

	case MsgGetData:
		items, err := DecodeInv(payload)
		if err != nil {
			return
		}
		for _, it := range items {
			if it.Type == InvBlock {
				if blk, ok := n.bc.BlockByHash(it.Hash); ok {
					_ = pc.send(MsgBlock, blk.MarshalBinary())
				}
			} else if it.Type == InvTx {
				if tx, ok := n.bc.PendingByHash(it.Hash); ok {
					_ = pc.send(MsgTx, tx.MarshalBinary())
				}
			}
		}

	case MsgBlock:
		blk, err := core.UnmarshalBlock(payload)
		if err != nil {
			return
		}
		adopted, _, err := n.bc.AddBlock(blk)
		if errors.Is(err, chain.ErrUnknownParent) {
			// Missing ancestor: trigger O(log N) BlockLocator Headers-First catch-up!
			_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
			return
		}
		if err == nil && adopted {
			n.broadcastInv([]InvItem{{Type: InvBlock, Hash: blk.Hash()}}, pc.addr)
			if pc.consumeBatchTip(blk.Hash()) {
				// Event-driven continuation for >256-block catch-up (zero hardcoded sleeps).
				_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
			} else {
				_ = pc.send(MsgGetMempool, nil)
			}
		}

	case MsgTx:
		if len(payload) != core.TxSize {
			return
		}
		tx, _, err := core.UnmarshalTransaction(payload)
		if err != nil {
			return
		}
		if _, _, _, _, exists := n.bc.TxStatus(tx.Hash()); exists {
			return
		}
		if _, err := n.bc.SubmitTx(tx); err == nil {
			n.broadcastInv([]InvItem{{Type: InvTx, Hash: tx.Hash()}}, pc.addr)
		}

	case MsgGetHeaders:
		locator, err := DecodeHashes(payload)
		if err != nil {
			return
		}
		headers := n.bc.HeadersAfterLocator(locator, 256)
		_ = pc.send(MsgHeaders, EncodeHeaders(headers))

	case MsgHeaders:
		headers, err := DecodeHeaders(payload)
		if err != nil || len(headers) == 0 {
			return
		}
		var need []InvItem
		for _, h := range headers {
			hash := h.Hash()
			if !consensus.CheckProofOfWork(hash, h.Bits) {
				return
			}
			if !n.bc.HasBlock(hash) {
				need = append(need, InvItem{Type: InvBlock, Hash: hash})
			}
		}
		if len(headers) == 256 {
			if len(need) > 0 {
				// Record the last block hash in this 256-header batch; once downloaded & adopted,
				// MsgBlock automatically triggers the next GetHeaders batch without fixed sleeps.
				pc.setLastBatchTip(need[len(need)-1].Hash)
			} else {
				_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
			}
		}
		if len(need) > 0 {
			_ = pc.send(MsgGetData, EncodeInv(need))
		}

	case MsgGetMempool:
		pending := n.bc.Pending()
		if len(pending) == 0 {
			return
		}
		items := make([]InvItem, 0, len(pending))
		for _, tx := range pending {
			items = append(items, InvItem{Type: InvTx, Hash: tx.Hash()})
		}
		_ = pc.send(MsgInv, EncodeInv(items))

	case MsgGetTxProof:
		if len(payload) != 32 {
			return
		}
		var txHash crypto.Hash
		copy(txHash[:], payload)
		hdr, tx, proof, err := n.bc.ProveTx(txHash)
		if err != nil {
			_ = pc.send(MsgTxProof, TxProofResp{Found: false}.MarshalBinary())
			return
		}
		_ = pc.send(MsgTxProof, TxProofResp{Found: true, Header: hdr, Tx: tx, Proof: proof}.MarshalBinary())

	case MsgGetStateProof:
		if len(payload) != 20 {
			return
		}
		var addr crypto.Address
		copy(addr[:], payload)
		hdr, acc, proof := n.bc.ProveAccount(addr)
		if delta := n.tamperBalanceDelta.Load(); delta > 0 {
			acc.Balance += delta
		}
		_ = pc.send(MsgStateProof, StateProofResp{
			Header:  hdr,
			Address: addr,
			Account: acc,
			Proof:   proof,
		}.MarshalBinary())

	case MsgCompactBlock:
		cb, err := UnmarshalCompactBlock(payload)
		if err != nil {
			return
		}
		bh := cb.Header.Hash()
		if n.bc.HasBlock(bh) {
			return
		}
		if !consensus.CheckProofOfWork(bh, cb.Header.Bits) {
			return
		}
		// Short-circuit if parent block is missing: trigger O(log N) BlockLocator sync
		// immediately instead of wasting a GetBlockTxn round-trip on an orphan compact block.
		if !n.bc.HasBlock(cb.Header.PrevHash) {
			_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
			return
		}
		// Reconstruct full block locally from Mempool using 6-byte short txids.
		memMap := make(map[ShortID]core.Transaction)
		for _, tx := range n.bc.Pending() {
			memMap[ComputeShortTxID(bh, tx.Hash())] = tx
		}
		txs := make([]core.Transaction, 1+len(cb.ShortIDs))
		txs[0] = cb.Coinbase
		var missing []uint32
		for i, sid := range cb.ShortIDs {
			if tx, ok := memMap[sid]; ok {
				txs[i+1] = tx
			} else {
				missing = append(missing, uint32(i+1))
			}
		}
		if len(missing) == 0 {
			blk := core.Block{Header: cb.Header, Transactions: txs}
			adopted, _, err := n.bc.AddBlock(blk)
			if errors.Is(err, chain.ErrUnknownParent) {
				_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
				return
			}
			if err != nil {
				// BIP-152 fallback: on short-ID collision or reconstruction failure, request full block.
				_ = pc.send(MsgGetData, EncodeInv([]InvItem{{Type: InvBlock, Hash: bh}}))
				return
			}
			n.CompactReconstructed.Add(1)
			if adopted {
				n.broadcastCompactBlock(blk, pc.addr)
			}
			return
		}
		// Partial miss: bound pending compact cache to prevent memory exhaustion on peer drop.
		n.compactMu.Lock()
		if len(n.compactPend) >= maxPendingCompact {
			n.compactPend = make(map[crypto.Hash]*partialCompact)
		}
		n.compactPend[bh] = &partialCompact{header: cb.Header, txs: txs, missing: missing}
		n.compactMu.Unlock()
		n.CompactGapRequests.Add(1)
		_ = pc.send(MsgGetBlockTxn, GetBlockTxn{BlockHash: bh, Indices: missing}.MarshalBinary())

	case MsgGetBlockTxn:
		req, err := UnmarshalGetBlockTxn(payload)
		if err != nil {
			return
		}
		blk, ok := n.bc.BlockByHash(req.BlockHash)
		if !ok {
			return
		}
		resp := BlockTxn{BlockHash: req.BlockHash, Txs: make([]core.Transaction, 0, len(req.Indices))}
		for _, idx := range req.Indices {
			if int(idx) >= len(blk.Transactions) {
				return
			}
			resp.Txs = append(resp.Txs, blk.Transactions[idx])
		}
		_ = pc.send(MsgBlockTxn, resp.MarshalBinary())

	case MsgBlockTxn:
		resp, err := UnmarshalBlockTxn(payload)
		if err != nil {
			return
		}
		n.compactMu.Lock()
		part, ok := n.compactPend[resp.BlockHash]
		if ok {
			delete(n.compactPend, resp.BlockHash)
		}
		n.compactMu.Unlock()
		if !ok || len(resp.Txs) != len(part.missing) {
			return
		}
		for i, idx := range part.missing {
			part.txs[idx] = resp.Txs[i]
		}
		blk := core.Block{Header: part.header, Transactions: part.txs}
		adopted, _, err := n.bc.AddBlock(blk)
		if errors.Is(err, chain.ErrUnknownParent) {
			_ = pc.send(MsgGetHeaders, EncodeHashes(n.bc.BlockLocator()))
			return
		}
		if err != nil {
			// BIP-152 fallback: fetch full block if partial reconstruction fails validation.
			_ = pc.send(MsgGetData, EncodeInv([]InvItem{{Type: InvBlock, Hash: resp.BlockHash}}))
			return
		}
		n.CompactReconstructed.Add(1)
		if adopted {
			n.broadcastCompactBlock(blk, pc.addr)
		}
	}
}

func (n *Node) broadcastCompactBlock(blk core.Block, excludeAddr string) {
	payload := BuildCompactBlock(blk).MarshalBinary()
	n.peerMu.RLock()
	targets := make([]*peerConn, 0, len(n.peers))
	for addr, p := range n.peers {
		if addr != excludeAddr {
			targets = append(targets, p)
		}
	}
	n.peerMu.RUnlock()
	for _, p := range targets {
		_ = p.send(MsgCompactBlock, payload)
	}
}

func (n *Node) broadcastInv(items []InvItem, excludeAddr string) {
	if len(items) == 0 {
		return
	}
	payload := EncodeInv(items)
	n.peerMu.RLock()
	targets := make([]*peerConn, 0, len(n.peers))
	for addr, p := range n.peers {
		if addr != excludeAddr {
			targets = append(targets, p)
		}
	}
	n.peerMu.RUnlock()
	for _, p := range targets {
		_ = p.send(MsgInv, payload)
	}
}

// SubmitAndBroadcast adds a signed transaction locally and gossips its Inv to all peers.
func (n *Node) SubmitAndBroadcast(tx core.Transaction) (bool, error) {
	replaced, err := n.bc.SubmitTx(tx)
	if err != nil {
		return false, err
	}
	n.broadcastInv([]InvItem{{Type: InvTx, Hash: tx.Hash()}}, "")
	return replaced, nil
}

// MineAndBroadcast mines a new block with Midstate SPMD PoW and broadcasts it via
// BIP-152 Compact Blocks (116B header + 168B coinbase + 6B short txids) to all peers.
func (n *Node) MineAndBroadcast(ctx context.Context, miner crypto.Address) (core.Block, consensus.MineStats, exec.PipelineMetrics, error) {
	blk, mineStats, execMetrics, err := n.bc.MineBlock(ctx, miner, n.mineWorkers)
	if err != nil {
		return core.Block{}, mineStats, execMetrics, err
	}
	n.broadcastCompactBlock(blk, "")
	return blk, mineStats, execMetrics, nil
}

// SyncAllPeers triggers Headers-First sync and mempool sync across every connected peer.
func (n *Node) SyncAllPeers() {
	locator := EncodeHashes(n.bc.BlockLocator())
	n.peerMu.RLock()
	targets := make([]*peerConn, 0, len(n.peers))
	for _, p := range n.peers {
		targets = append(targets, p)
	}
	n.peerMu.RUnlock()
	for _, p := range targets {
		_ = p.send(MsgGetHeaders, locator)
		_ = p.send(MsgGetMempool, nil)
	}
}

// --- Thin Local HTTP JSON RPC (CLI control plane) ---

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (n *Node) rpcHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		tip := n.bc.TipHeader()
		writeJSON(w, 200, map[string]any{
			"version":     core.ProtocolVersion,
			"network":     core.NetworkMagic,
			"p2p_addr":    n.p2pAddr,
			"rpc_addr":    n.rpcAddr,
			"height":      tip.Height,
			"tip":         tip.Hash(),
			"state_root":  tip.StateRoot,
			"bits":        tip.Bits,
			"total_work":  n.bc.TipWork().String(),
			"pending":     len(n.bc.Pending()),
			"peers":       n.Peers(),
		})
	})
	mux.HandleFunc("/peers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req struct {
				Addr string `json:"addr"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			if err := n.Connect(req.Addr); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
		}
		writeJSON(w, 200, n.Peers())
	})
	mux.HandleFunc("/sync", func(w http.ResponseWriter, r *http.Request) {
		n.SyncAllPeers()
		writeJSON(w, 200, map[string]any{"peers": len(n.Peers()), "height": n.bc.Height()})
	})
	mux.HandleFunc("/blocks", func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.Atoi(r.URL.Query().Get("from"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		blocks := n.bc.MainChainBlocks(from, limit)
		type blockSummary struct {
			Height     uint32      `json:"height"`
			Hash       crypto.Hash `json:"hash"`
			PrevHash   crypto.Hash `json:"prev_hash"`
			MerkleRoot crypto.Hash `json:"merkle_root"`
			StateRoot  crypto.Hash `json:"state_root"`
			Timestamp  uint32      `json:"timestamp"`
			Bits       uint32      `json:"bits"`
			Nonce      uint32      `json:"nonce"`
			TxCount    int         `json:"tx_count"`
		}
		out := make([]blockSummary, 0, len(blocks))
		for _, b := range blocks {
			out = append(out, blockSummary{
				Height:     b.Header.Height,
				Hash:       b.Hash(),
				PrevHash:   b.Header.PrevHash,
				MerkleRoot: b.Header.MerkleRoot,
				StateRoot:  b.Header.StateRoot,
				Timestamp:  b.Header.Timestamp,
				Bits:       b.Header.Bits,
				Nonce:      b.Header.Nonce,
				TxCount:    len(b.Transactions),
			})
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("/pending", func(w http.ResponseWriter, r *http.Request) {
		txs := n.bc.Pending()
		out := make([]map[string]any, 0, len(txs))
		for _, tx := range txs {
			out = append(out, map[string]any{
				"hash":  tx.Hash(),
				"from":  tx.From,
				"to":    tx.To,
				"value": tx.Value,
				"fee":   tx.Fee,
				"nonce": tx.Nonce,
			})
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("/accounts/", func(w http.ResponseWriter, r *http.Request) {
		addrStr := strings.TrimPrefix(r.URL.Path, "/accounts/")
		addr, err := crypto.ParseAddress(addrStr)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		acc := n.bc.Account(addr)
		writeJSON(w, 200, map[string]any{
			"address": addr,
			"balance": acc.Balance,
			"nonce":   acc.Nonce,
		})
	})
	mux.HandleFunc("/tx", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "POST required"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		tx, _, err := core.UnmarshalTransaction(body)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		replaced, err := n.SubmitAndBroadcast(tx)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, map[string]any{"hash": tx.Hash(), "rbf_replaced": replaced})
	})
	mux.HandleFunc("/tx/", func(w http.ResponseWriter, r *http.Request) {
		hashStr := strings.TrimPrefix(r.URL.Path, "/tx/")
		h, err := crypto.HashFromHex(hashStr)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		status, loc, tx, confs, ok := n.bc.TxStatus(h)
		if !ok {
			writeJSON(w, 404, map[string]string{"error": "transaction not found"})
			return
		}
		writeJSON(w, 200, map[string]any{
			"hash":          h,
			"status":        status,
			"block_hash":    loc.BlockHash,
			"height":        loc.Height,
			"confirmations": confs,
			"from":          tx.From,
			"to":            tx.To,
			"value":         tx.Value,
			"fee":           tx.Fee,
			"nonce":         tx.Nonce,
		})
	})
	mux.HandleFunc("/mine", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "POST required"})
			return
		}
		var req struct {
			Miner string `json:"miner"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		miner, err := crypto.ParseAddress(req.Miner)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		blk, mineStats, execMetrics, err := n.MineAndBroadcast(r.Context(), miner)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, map[string]any{
			"height":       blk.Header.Height,
			"hash":         blk.Hash(),
			"merkle_root":  blk.Header.MerkleRoot,
			"state_root":   blk.Header.StateRoot,
			"bits":         blk.Header.Bits,
			"nonce":        blk.Header.Nonce,
			"tx_count":     len(blk.Transactions),
			"mine_hashes":  mineStats.Hashes,
			"mine_workers": mineStats.Workers,
			"mine_ms":      float64(mineStats.Elapsed.Microseconds()) / 1000.0,
			"raw_aborts":   execMetrics.RAWAborts,
		})
	})
	return mux
}
