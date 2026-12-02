package main

import (
	"errors"
	"sync"
	"time"
)

type Blockchain struct {
	mu      sync.RWMutex
	blocks  []Block
	pending []Transaction
	path    string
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
	chain := &Blockchain{blocks: []Block{NewGenesisBlock()}, pending: []Transaction{}, path: path}
	if path != "" {
		saved, exists, err := loadState(path)
		if err != nil {
			return nil, err
		}
		if exists {
			chain.blocks = saved.Blocks
			chain.pending = saved.Pending
		}
	}
	state, err := validateChain(chain.blocks)
	if err != nil {
		return nil, err
	}
	if err = checkFutureTimestamp(chain.blocks[len(chain.blocks)-1].Header.Timestamp, time.Now()); err != nil {
		return nil, err
	}
	if len(chain.pending) > MaxPending {
		return nil, errors.New("stored transaction pool too large")
	}
	for _, tx := range chain.pending {
		if err = checkFutureTimestamp(tx.Timestamp, time.Now()); err != nil {
			return nil, err
		}
		if err = state.apply(tx); err != nil {
			return nil, err
		}
	}
	if err = saveState(path, chain.blocks, chain.pending); err != nil {
		return nil, err
	}
	return chain, nil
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
func (c *Blockchain) Latest() Block { blocks := c.Blocks(); return blocks[len(blocks)-1] }
func (c *Blockchain) Submit(tx Transaction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := checkFutureTimestamp(tx.Timestamp, time.Now()); err != nil {
		return err
	}
	if len(c.pending) >= MaxPending {
		return errors.New("transaction pool full")
	}
	state, err := validateChain(c.blocks)
	if err != nil {
		return err
	}
	for _, pending := range c.pending {
		if err = state.apply(pending); err != nil {
			return err
		}
	}
	if err = state.apply(tx); err != nil {
		return err
	}
	pending := append(append([]Transaction{}, c.pending...), tx)
	if err = saveState(c.path, c.blocks, pending); err != nil {
		return err
	}
	c.pending = pending
	return nil
}

// Retry unresolved transactions so cross-account dependencies do not depend on peer order.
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
	state, err := validateChain(c.blocks)
	if err != nil {
		return err
	}
	admitted := []Transaction{}
	now := time.Now()
	for _, tx := range candidates {
		if checkFutureTimestamp(tx.Timestamp, now) == nil {
			admitted = append(admitted, tx)
		}
	}
	pending := validPool(state, append(append([]Transaction{}, c.pending...), admitted...))
	if string(encode(pending)) == string(encode(c.pending)) {
		return nil
	}
	if err = saveState(c.path, c.blocks, pending); err != nil {
		return err
	}
	c.pending = pending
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
	state, err := validateChain(blocks)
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
	pending := validPool(state, append(candidates, c.pending...))
	if err = saveState(c.path, blocks, pending); err != nil {
		return false, err
	}
	c.blocks = cloneBlocks(blocks)
	c.pending = pending
	return true, nil
}
func (c *Blockchain) Append(block Block) (bool, error) { return c.Adopt(append(c.Blocks(), block)) }
func (c *Blockchain) Mine(miner string) (Block, error) {
	miner, err := normalizeAddress(miner)
	if err != nil {
		return Block{}, err
	}
	c.mu.RLock()
	base := cloneBlocks(c.blocks)
	pending := append([]Transaction{}, c.pending...)
	c.mu.RUnlock()
	if len(pending) > MaxTransfers {
		pending = pending[:MaxTransfers]
	}
	block := NewBlock(base[len(base)-1], miner, pending, time.Now().Unix())
	if err = checkFutureTimestamp(block.Header.Timestamp, time.Now()); err != nil {
		return Block{}, err
	}
	if err = mineBlock(&block); err != nil {
		return Block{}, err
	}
	ok, err := c.Adopt(append(base, block))
	if err != nil {
		return Block{}, err
	}
	if !ok {
		return Block{}, errors.New("chain advanced while mining; retry")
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
	state, err := validateChain(c.blocks)
	if err != nil {
		return Account{}, err
	}
	account := Account{Address: address, Balance: state.Balances[address], Nonce: state.Nonces[address]}
	for _, tx := range c.pending {
		if err = state.apply(tx); err != nil {
			return Account{}, err
		}
	}
	account.Available = state.Balances[address]
	account.NextNonce = state.Nonces[address]
	return account, nil
}
