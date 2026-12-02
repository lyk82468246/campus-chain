package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Blockchain struct {
	mu             sync.RWMutex
	blocks         []Block
	pending        []Transaction
	path           string
	journal        *stateJournal
	confirmed      State
	projected      State
	confirmedTx    map[string]TransactionResult
	accountTx      map[string][]string
	pendingTx      map[string]Transaction
	compactRecords int64
	compactBytes   int64
}

func cloneState(s State) State {
	result := emptyState()
	for key, value := range s.Balances {
		result.Balances[key] = value
	}
	for key, value := range s.Nonces {
		result.Nonces[key] = value
	}
	return result
}
func cloneBlocks(blocks []Block) []Block {
	result := make([]Block, len(blocks))
	copy(result, blocks)
	for i := range result {
		result[i].Transactions = append([]Transaction{}, blocks[i].Transactions...)
	}
	return result
}
func NewBlockchain(path string) (*Blockchain, error) {
	c := &Blockchain{blocks: []Block{NewGenesisBlock()}, pending: []Transaction{}, path: path, compactRecords: DefaultCompactRecords, compactBytes: DefaultCompactBytes}
	if path != "" {
		saved, journal, exists, err := readJournal(path)
		if err != nil {
			return nil, err
		}
		if exists {
			c.blocks = saved.Blocks
			c.pending = saved.Pending
			c.journal = journal
		}
	}
	var err error
	c.confirmed, err = validateChain(c.blocks)
	if err != nil {
		return nil, err
	}
	if err = checkFutureTimestamp(c.blocks[len(c.blocks)-1].Header.Timestamp, time.Now()); err != nil {
		return nil, err
	}
	for _, tx := range c.pending {
		if err = checkFutureTimestamp(tx.Timestamp, time.Now()); err != nil {
			return nil, err
		}
	}
	c.projected, err = replayPool(c.confirmed, c.pending)
	if err != nil {
		return nil, err
	}
	c.rebuildIndexes()
	if c.journal == nil && path != "" {
		if err = c.initializeJournal(); err != nil {
			return nil, err
		}
	}
	return c, nil
}
func (c *Blockchain) initializeJournal() error {
	if c.path == "" {
		return nil
	}
	if err := saveState(c.path, c.blocks, c.pending); err != nil {
		return err
	}
	c.journal = &stateJournal{path: c.path, head: hashValue(diskState{ProtocolVersion, NetworkID, c.blocks, c.pending})}
	return nil
}
func (c *Blockchain) persist(record journalRecord) error {
	return c.persistContext(context.Background(), record)
}
func (c *Blockchain) persistContext(ctx context.Context, record journalRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.path == "" {
		return nil
	}
	if c.journal == nil || c.journal.path != c.path {
		if err := c.initializeJournal(); err != nil {
			return err
		}
	}
	if c.shouldCompactLocked() {
		if _, err := c.compactLocked(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.journal.append(record)
}
func (c *Blockchain) Blocks() []Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneBlocks(c.blocks)
}
func (c *Blockchain) Pending() []Transaction {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]Transaction{}, c.pending...)
}
func (c *Blockchain) Latest() Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	b := c.blocks[len(c.blocks)-1]
	b.Transactions = append([]Transaction{}, b.Transactions...)
	return b
}
func (c *Blockchain) BlockPage(from, limit int) (blockPage, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if from < 0 || from > len(c.blocks) || limit < 1 || limit > pageSize {
		return blockPage{}, errors.New("invalid block offset")
	}
	end := from + limit
	if end > len(c.blocks) {
		end = len(c.blocks)
	}
	return blockPage{ProtocolVersion, NetworkID, c.blocks[len(c.blocks)-1].Header.Hash, len(c.blocks), from, cloneBlocks(c.blocks[from:end])}, nil
}
func (c *Blockchain) Submit(tx Transaction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := checkFutureTimestamp(tx.Timestamp, time.Now()); err != nil {
		return err
	}
	if len(c.pending) >= MaxPending {
		return errors.New("transaction pool full")
	}
	projected := cloneState(c.projected)
	if err := projected.apply(tx); err != nil {
		return err
	}
	if err := c.persist(journalRecord{Kind: "transaction", Transaction: &tx}); err != nil {
		return err
	}
	c.pending = append(c.pending, tx)
	c.projected = projected
	c.pendingTx[tx.Hash] = tx
	return nil
}
func validPool(state State, candidates []Transaction) []Transaction {
	pending := []Transaction{}
	remaining := append([]Transaction{}, candidates...)
	for len(remaining) > 0 && len(pending) < MaxPending {
		next := []Transaction{}
		progress := false
		for _, tx := range remaining {
			if len(pending) >= MaxPending {
				break
			}
			if state.apply(tx) == nil {
				pending = append(pending, tx)
				progress = true
			} else {
				next = append(next, tx)
			}
		}
		if !progress {
			break
		}
		remaining = next
	}
	return pending
}
func (c *Blockchain) MergePool(candidates []Transaction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(candidates) > MaxPending {
		return errors.New("remote transaction pool too large")
	}
	admitted := append([]Transaction{}, c.pending...)
	now := time.Now()
	for _, tx := range candidates {
		if checkFutureTimestamp(tx.Timestamp, now) == nil {
			admitted = append(admitted, tx)
		}
	}
	projected := cloneState(c.confirmed)
	pending := validPool(projected, admitted)
	if string(encode(pending)) == string(encode(c.pending)) {
		return nil
	}
	if err := c.persist(journalRecord{Kind: "pool", Pending: pending}); err != nil {
		return err
	}
	c.pending = pending
	c.projected = projected
	c.indexPending()
	return nil
}
func (c *Blockchain) Adopt(blocks []Block) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(blocks) > 0 {
		if err := checkFutureTimestamp(blocks[len(blocks)-1].Header.Timestamp, time.Now()); err != nil {
			return false, err
		}
	}
	confirmed, err := validateChain(blocks)
	if err != nil {
		return false, err
	}
	if len(blocks) <= len(c.blocks) {
		return false, nil
	}
	candidates := []Transaction{}
	for _, block := range c.blocks[1:] {
		candidates = append(candidates, block.Transactions[1:]...)
	}
	projected := cloneState(confirmed)
	pending := validPool(projected, append(candidates, c.pending...))
	snapshot := diskState{ProtocolVersion, NetworkID, blocks, pending}
	if err = c.persist(journalRecord{Kind: "checkpoint", Snapshot: &snapshot}); err != nil {
		return false, err
	}
	c.blocks = cloneBlocks(blocks)
	c.pending = pending
	c.confirmed = confirmed
	c.projected = projected
	c.rebuildIndexes()
	return true, nil
}
func (c *Blockchain) Append(block Block) (bool, error) {
	return c.appendContext(context.Background(), block)
}
func (c *Blockchain) appendContext(ctx context.Context, block Block) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := checkFutureTimestamp(block.Header.Timestamp, time.Now()); err != nil {
		return false, err
	}
	confirmed := cloneState(c.confirmed)
	if err := validateNext(c.blocks[len(c.blocks)-1], block, confirmed); err != nil {
		return false, err
	}
	projected := cloneState(confirmed)
	pending := validPool(projected, c.pending)
	if err := c.persistContext(ctx, journalRecord{Kind: "block", Block: &block}); err != nil {
		return false, err
	}
	c.blocks = append(c.blocks, cloneBlocks([]Block{block})[0])
	c.pending = pending
	c.confirmed = confirmed
	c.projected = projected
	c.indexBlock(block)
	c.indexPending()
	return true, nil
}
func (c *Blockchain) Mine(miner string) (Block, error) {
	return c.MineContext(context.Background(), miner)
}
func (c *Blockchain) MineContext(ctx context.Context, miner string) (Block, error) {
	if err := ctx.Err(); err != nil {
		return Block{}, err
	}
	miner, err := normalizeAddress(miner)
	if err != nil {
		return Block{}, err
	}
	c.mu.RLock()
	previous := c.blocks[len(c.blocks)-1]
	pending := append([]Transaction{}, c.pending...)
	c.mu.RUnlock()
	if len(pending) > MaxTransfers {
		pending = pending[:MaxTransfers]
	}
	block := NewBlock(previous, miner, pending, time.Now().Unix())
	if err = checkFutureTimestamp(block.Header.Timestamp, time.Now()); err != nil {
		return Block{}, err
	}
	if err = mineBlockContext(ctx, &block); err != nil {
		return Block{}, err
	}
	if _, err = c.appendContext(ctx, block); err != nil {
		return Block{}, err
	}
	return block, nil
}

type Account struct {
	Address   string `json:"address"`
	Balance   int64  `json:"balance"`
	Nonce     int64  `json:"nonce"`
	Available int64  `json:"available"`
	NextNonce int64  `json:"next_nonce"`
}

func (c *Blockchain) Account(address string) (Account, error) {
	address, err := normalizeAddress(address)
	if err != nil {
		return Account{}, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Account{address, c.confirmed.Balances[address], c.confirmed.Nonces[address], c.projected.Balances[address], c.projected.Nonces[address]}, nil
}
