package chain

import (
	"context"
	"errors"
	"math/big"
	"sync"
	"time"

	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/exec"
	"campus-chain/internal/state"
	"campus-chain/internal/storage"
)

var (
	ErrBlockNotFound   = errors.New("block not found")
	ErrTxNotFound      = errors.New("transaction not found")
	ErrUnknownParent   = errors.New("unknown parent block")
	ErrFutureTimestamp = errors.New("block timestamp exceeds 2-minute future clock tolerance")
)

const MaxFutureBlockDrift uint32 = 120 // seconds; prevents LWMA difficulty manipulation via future timestamps

type TxLocation struct {
	BlockHash crypto.Hash `json:"block_hash"`
	Height    uint32      `json:"height"`
	TxIndex   int         `json:"tx_index"`
}

type blockNode struct {
	block     core.Block
	hash      crypto.Hash
	parent    *blockNode
	totalWork *big.Int
	world     *state.SMT
}

// Blockchain manages the full block DAG, heaviest-chain fork choice (Cumulative Chainwork),
// Block-STM parallel validation, fee-priority mempool (with RBF), and node-isolated storage.
type Blockchain struct {
	mu        sync.RWMutex
	params    consensus.Params
	store     *storage.Store
	genesis   *blockNode
	tip       *blockNode
	byHash    map[crypto.Hash]*blockNode
	mainChain []*blockNode
	txIndex   map[crypto.Hash]TxLocation
	mempool   *Mempool
	workers   int
}

type Config struct {
	DataDir string           // empty = in-memory only
	Params  consensus.Params // zero value uses consensus.DefaultParams()
	Workers int              // 0 = runtime.NumCPU()
}

func New(cfg Config) (*Blockchain, error) {
	params := cfg.Params
	if params.GenesisBits == 0 {
		params = consensus.DefaultParams()
	}

	var store *storage.Store
	if cfg.DataDir != "" {
		var err error
		store, err = storage.Open(cfg.DataDir)
		if err != nil {
			return nil, err
		}
	}

	genBlk := core.GenesisBlock(params.GenesisBits, state.EmptyRoot())
	genNode := &blockNode{
		block:     genBlk,
		hash:      genBlk.Hash(),
		totalWork: big.NewInt(0),
		world:     state.NewSMT(),
	}

	bc := &Blockchain{
		params:    params,
		store:     store,
		genesis:   genNode,
		tip:       genNode,
		byHash:    map[crypto.Hash]*blockNode{genNode.hash: genNode},
		mainChain: []*blockNode{genNode},
		txIndex:   make(map[crypto.Hash]TxLocation),
		mempool:   newMempool(),
		workers:   cfg.Workers,
	}

	if store != nil {
		blocks, err := store.LoadBlocks()
		if err != nil {
			return nil, err
		}
		for _, blk := range blocks {
			if _, _, err := bc.addBlockInternal(blk, false); err != nil {
				return nil, err
			}
		}
		pending, err := store.LoadMempool()
		if err != nil {
			return nil, err
		}
		for _, tx := range pending {
			_, _ = bc.mempool.Add(tx, bc.tip.world)
		}
	}
	return bc, nil
}

func (bc *Blockchain) Params() consensus.Params { return bc.params }

func (bc *Blockchain) GenesisHash() crypto.Hash { return bc.genesis.hash }

func (bc *Blockchain) TipHeader() core.BlockHeader {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return bc.tip.block.Header
}

func (bc *Blockchain) TipWork() *big.Int {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return new(big.Int).Set(bc.tip.totalWork)
}

func (bc *Blockchain) Height() uint32 {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return bc.tip.block.Header.Height
}

func (bc *Blockchain) HasBlock(h crypto.Hash) bool {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	_, ok := bc.byHash[h]
	return ok
}

func (bc *Blockchain) BlockByHash(h crypto.Hash) (core.Block, bool) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	n, ok := bc.byHash[h]
	if !ok {
		return core.Block{}, false
	}
	return n.block, true
}

func (bc *Blockchain) BlockByHeight(height uint32) (core.Block, bool) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	if int(height) >= len(bc.mainChain) {
		return core.Block{}, false
	}
	return bc.mainChain[height].block, true
}

func (bc *Blockchain) MainChainBlocks(from, limit int) []core.Block {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	if from < 0 || from >= len(bc.mainChain) || limit <= 0 {
		return nil
	}
	end := from + limit
	if end > len(bc.mainChain) {
		end = len(bc.mainChain)
	}
	out := make([]core.Block, 0, end-from)
	for i := from; i < end; i++ {
		out = append(out, bc.mainChain[i].block)
	}
	return out
}

// BlockLocator builds a Bitcoin-style exponential-backoff hash list
// (last 10 tips densely, then stepping -2, -4, -8, ..., ending at genesis)
// enabling O(log N) fork-point discovery during Headers-First sync.
func (bc *Blockchain) BlockLocator() []crypto.Hash {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return BuildBlockLocator(bc.mainHeadersLocked())
}

func BuildBlockLocator(headers []core.BlockHeader) []crypto.Hash {
	if len(headers) == 0 {
		return nil
	}
	locator := make([]crypto.Hash, 0, 24)
	step := 1
	idx := len(headers) - 1
	for idx >= 0 {
		locator = append(locator, headers[idx].Hash())
		if idx == 0 {
			break
		}
		if len(locator) >= 10 {
			step *= 2
		}
		idx -= step
		if idx < 0 {
			idx = 0
		}
	}
	return locator
}

// HeadersAfterLocator finds the first locator hash present on the active main chain
// and returns up to maxHeaders subsequent 116-byte headers.
func (bc *Blockchain) HeadersAfterLocator(locator []crypto.Hash, maxHeaders int) []core.BlockHeader {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	if maxHeaders <= 0 {
		maxHeaders = 256
	}
	startHeight := 0
	for _, h := range locator {
		if n, ok := bc.byHash[h]; ok {
			if int(n.block.Header.Height) < len(bc.mainChain) && bc.mainChain[n.block.Header.Height] == n {
				startHeight = int(n.block.Header.Height) + 1
				break
			}
		}
	}
	if startHeight >= len(bc.mainChain) {
		return nil
	}
	end := startHeight + maxHeaders
	if end > len(bc.mainChain) {
		end = len(bc.mainChain)
	}
	out := make([]core.BlockHeader, 0, end-startHeight)
	for i := startHeight; i < end; i++ {
		out = append(out, bc.mainChain[i].block.Header)
	}
	return out
}

func (bc *Blockchain) Account(addr crypto.Address) state.AccountState {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return bc.tip.world.Get(addr)
}

func (bc *Blockchain) Pending() []core.Transaction {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return bc.mempool.All()
}

func (bc *Blockchain) PendingByHash(h crypto.Hash) (core.Transaction, bool) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return bc.mempool.Get(h)
}

func (bc *Blockchain) TxStatus(h crypto.Hash) (status string, loc TxLocation, tx core.Transaction, confirmations uint32, ok bool) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	if l, found := bc.txIndex[h]; found {
		blk := bc.mainChain[l.Height].block
		confs := bc.tip.block.Header.Height - l.Height + 1
		return "confirmed", l, blk.Transactions[l.TxIndex], confs, true
	}
	if ptx, found := bc.mempool.Get(h); found {
		return "pending", TxLocation{}, ptx, 0, true
	}
	return "", TxLocation{}, core.Transaction{}, 0, false
}

// ProveTx builds a cryptographic Merkle inclusion proof for a confirmed transaction.
func (bc *Blockchain) ProveTx(txHash crypto.Hash) (core.BlockHeader, core.Transaction, core.MerkleProof, error) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	loc, ok := bc.txIndex[txHash]
	if !ok {
		return core.BlockHeader{}, core.Transaction{}, core.MerkleProof{}, ErrTxNotFound
	}
	blk := bc.mainChain[loc.Height].block
	proof, err := core.BuildMerkleProof(blk.TxHashes(), loc.TxIndex)
	if err != nil {
		return core.BlockHeader{}, core.Transaction{}, core.MerkleProof{}, err
	}
	return blk.Header, blk.Transactions[loc.TxIndex], proof, nil
}

// ProveAccount builds a cryptographic SMT inclusion or non-inclusion proof against the current tip's StateRoot.
func (bc *Blockchain) ProveAccount(addr crypto.Address) (core.BlockHeader, state.AccountState, state.StateProof) {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	acc, proof := bc.tip.world.Prove(addr)
	return bc.tip.block.Header, acc, proof
}

func (bc *Blockchain) SubmitTx(tx core.Transaction) (bool, error) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	replaced, err := bc.mempool.Add(tx, bc.tip.world)
	if err != nil {
		return false, err
	}
	if bc.store != nil {
		if err := bc.store.SaveMempool(bc.mempool.All()); err != nil {
			return replaced, err
		}
	}
	return replaced, nil
}

func (bc *Blockchain) AddBlock(blk core.Block) (bool, exec.PipelineMetrics, error) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return bc.addBlockInternal(blk, true)
}

func (bc *Blockchain) addBlockInternal(blk core.Block, persist bool) (bool, exec.PipelineMetrics, error) {
	h := blk.Hash()
	if _, exists := bc.byHash[h]; exists {
		return false, exec.PipelineMetrics{}, nil
	}
	hdr := blk.Header
	if hdr.Version != core.ProtocolVersion || hdr.Network != core.NetworkMagic {
		return false, exec.PipelineMetrics{}, errors.New("incompatible block protocol or network")
	}
	parent, ok := bc.byHash[hdr.PrevHash]
	if !ok {
		return false, exec.PipelineMetrics{}, ErrUnknownParent
	}
	if hdr.Height != parent.block.Header.Height+1 {
		return false, exec.PipelineMetrics{}, errors.New("invalid block height")
	}
	if hdr.Timestamp < parent.block.Header.Timestamp {
		return false, exec.PipelineMetrics{}, errors.New("block timestamp regressed below parent")
	}
	if uint64(hdr.Timestamp) > uint64(time.Now().Unix())+uint64(MaxFutureBlockDrift) {
		return false, exec.PipelineMetrics{}, ErrFutureTimestamp
	}

	parentHeaders := headersAlongBranch(parent)
	expectedBits := consensus.NextRequiredBits(parentHeaders, bc.params)
	if hdr.Bits != expectedBits {
		return false, exec.PipelineMetrics{}, errors.New("block difficulty bits do not match LWMA target")
	}
	if !consensus.CheckProofOfWork(h, hdr.Bits) {
		return false, exec.PipelineMetrics{}, errors.New("invalid proof of work")
	}
	if hdr.MerkleRoot != core.ComputeMerkleRoot(blk.TxHashes()) {
		return false, exec.PipelineMetrics{}, errors.New("merkle root mismatch")
	}

	// Execute block through the 4-stage parallel validation pipeline (SigVerify -> Block-STM -> SMT Commit).
	nextWorld, metrics, err := exec.ExecuteBlock(parent.world, blk, bc.workers)
	if err != nil {
		return false, metrics, err
	}
	if metrics.StateRoot != hdr.StateRoot {
		return false, metrics, errors.New("state root mismatch")
	}

	if persist && bc.store != nil {
		if err := bc.store.AppendBlock(blk); err != nil {
			return false, metrics, err
		}
	}

	totalWork := new(big.Int).Add(parent.totalWork, consensus.BlockWork(hdr.Bits))
	node := &blockNode{
		block:     blk,
		hash:      h,
		parent:    parent,
		totalWork: totalWork,
		world:     nextWorld,
	}
	bc.byHash[h] = node

	// Heaviest-chain fork choice: adopt iff strictly greater cumulative Chainwork.
	if totalWork.Cmp(bc.tip.totalWork) <= 0 {
		return false, metrics, nil
	}

	if parent == bc.tip {
		// Fast-path extension.
		bc.tip = node
		bc.mainChain = append(bc.mainChain, node)
		bc.indexBlockTxsLocked(node)
		bc.mempool.Reconcile(bc.tip.world, nil)
	} else {
		// Reorg onto heavier branch; return orphaned transfers to mempool.
		bc.reorgLocked(node)
	}
	if persist && bc.store != nil {
		_ = bc.store.SaveMempool(bc.mempool.All())
	}
	return true, metrics, nil
}

func (bc *Blockchain) reorgLocked(newTip *blockNode) {
	// Collect orphaned blocks from old tip back to LCA.
	newBranch := make(map[*blockNode]bool)
	for cur := newTip; cur != nil; cur = cur.parent {
		newBranch[cur] = true
	}
	var orphanedTxs []core.Transaction
	for cur := bc.tip; cur != nil && !newBranch[cur]; cur = cur.parent {
		if len(cur.block.Transactions) > 1 {
			orphanedTxs = append(orphanedTxs, cur.block.Transactions[1:]...)
		}
	}

	// Rebuild mainChain from genesis to newTip.
	chain := make([]*blockNode, newTip.block.Header.Height+1)
	for cur := newTip; cur != nil; cur = cur.parent {
		chain[cur.block.Header.Height] = cur
	}
	bc.mainChain = chain
	bc.tip = newTip
	bc.txIndex = make(map[crypto.Hash]TxLocation)
	for _, n := range bc.mainChain[1:] {
		bc.indexBlockTxsLocked(n)
	}
	bc.mempool.Reconcile(bc.tip.world, orphanedTxs)
}

func (bc *Blockchain) indexBlockTxsLocked(n *blockNode) {
	for i, tx := range n.block.Transactions {
		bc.txIndex[tx.Hash()] = TxLocation{
			BlockHash: n.hash,
			Height:    n.block.Header.Height,
			TxIndex:   i,
		}
	}
}

func (bc *Blockchain) mainHeadersLocked() []core.BlockHeader {
	out := make([]core.BlockHeader, len(bc.mainChain))
	for i, n := range bc.mainChain {
		out[i] = n.block.Header
	}
	return out
}

func headersAlongBranch(tip *blockNode) []core.BlockHeader {
	h := make([]core.BlockHeader, tip.block.Header.Height+1)
	for cur := tip; cur != nil; cur = cur.parent {
		h[cur.block.Header.Height] = cur.block.Header
	}
	return h
}

// BuildCandidateBlock constructs an unmined block template from the current tip and mempool.
func (bc *Blockchain) BuildCandidateBlock(miner crypto.Address, timestamp uint32) (core.Block, exec.PipelineMetrics, error) {
	bc.mu.RLock()
	parent := bc.tip
	parentHeaders := bc.mainHeadersLocked()
	transfers := bc.mempool.SelectForBlock(parent.world, core.MaxBlockTxs)
	parentWorld := parent.world
	bc.mu.RUnlock()

	if timestamp < parent.block.Header.Timestamp {
		timestamp = parent.block.Header.Timestamp
	}
	for _, tx := range transfers {
		if tx.Timestamp > timestamp {
			timestamp = tx.Timestamp
		}
	}
	var totalFees uint64
	for _, tx := range transfers {
		totalFees += tx.Fee
	}
	height := parent.block.Header.Height + 1
	cb := core.NewCoinbase(miner, height, core.BlockReward+totalFees, timestamp)
	txs := append([]core.Transaction{cb}, transfers...)

	bits := consensus.NextRequiredBits(parentHeaders, bc.params)
	blk := core.Block{
		Header: core.BlockHeader{
			Version:    core.ProtocolVersion,
			Network:    core.NetworkMagic,
			Height:     height,
			PrevHash:   parent.hash,
			MerkleRoot: core.ComputeMerkleRoot(core.Block{Transactions: txs}.TxHashes()),
			Timestamp:  timestamp,
			Bits:       bits,
		},
		Transactions: txs,
	}
	_, metrics, err := exec.ExecuteBlock(parentWorld, blk, bc.workers)
	if err != nil {
		return core.Block{}, metrics, err
	}
	blk.Header.StateRoot = metrics.StateRoot
	return blk, metrics, nil
}

// MineBlock builds a candidate block, runs multi-core Midstate SPMD PoW without holding
// the chain lock, and commits the mined block to the blockchain.
func (bc *Blockchain) MineBlock(ctx context.Context, miner crypto.Address, mineWorkers int) (core.Block, consensus.MineStats, exec.PipelineMetrics, error) {
	if miner.IsZero() {
		return core.Block{}, consensus.MineStats{}, exec.PipelineMetrics{}, errors.New("miner address cannot be zero")
	}
	now := uint32(time.Now().Unix())
	blk, _, err := bc.BuildCandidateBlock(miner, now)
	if err != nil {
		return core.Block{}, consensus.MineStats{}, exec.PipelineMetrics{}, err
	}
	mineStats, err := consensus.MineMidstateSPMD(ctx, &blk.Header, mineWorkers)
	if err != nil {
		return core.Block{}, mineStats, exec.PipelineMetrics{}, err
	}
	_, execMetrics, err := bc.AddBlock(blk)
	if err != nil {
		return core.Block{}, mineStats, execMetrics, err
	}
	return blk, mineStats, execMetrics, nil
}
