package main

import "errors"

var ErrNotFound = errors.New("transaction not found")

type TransactionResult struct {
	Transaction   Transaction `json:"transaction"`
	Status        string      `json:"status"`
	Height        int64       `json:"height"`
	BlockHash     string      `json:"block_hash,omitempty"`
	Confirmations int64       `json:"confirmations"`
}
type HistoryPage struct {
	Address      string              `json:"address"`
	Offset       int                 `json:"offset"`
	Total        int                 `json:"total"`
	Transactions []TransactionResult `json:"transactions"`
}

func (c *Blockchain) indexPending() {
	c.pendingTx = map[string]Transaction{}
	for _, tx := range c.pending {
		c.pendingTx[tx.Hash] = tx
	}
}
func (c *Blockchain) indexBlock(block Block) {
	for _, tx := range block.Transactions {
		c.confirmedTx[tx.Hash] = TransactionResult{Transaction: tx, Status: "confirmed", Height: block.Header.Height, BlockHash: block.Header.Hash}
		if tx.From != "" {
			c.accountTx[tx.From] = append(c.accountTx[tx.From], tx.Hash)
		}
		if tx.To != tx.From {
			c.accountTx[tx.To] = append(c.accountTx[tx.To], tx.Hash)
		}
	}
}
func (c *Blockchain) rebuildIndexes() {
	c.confirmedTx = map[string]TransactionResult{}
	c.accountTx = map[string][]string{}
	for _, block := range c.blocks {
		c.indexBlock(block)
	}
	c.indexPending()
}
func (c *Blockchain) transactionLocked(hash string) (TransactionResult, error) {
	if result, ok := c.confirmedTx[hash]; ok {
		result.Confirmations = c.blocks[len(c.blocks)-1].Header.Height - result.Height + 1
		return result, nil
	}
	if tx, ok := c.pendingTx[hash]; ok {
		return TransactionResult{Transaction: tx, Status: "pending", Height: -1}, nil
	}
	return TransactionResult{}, ErrNotFound
}
func (c *Blockchain) Transaction(hash string) (TransactionResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.transactionLocked(hash)
}
func (c *Blockchain) History(address string, offset, limit int) (HistoryPage, error) {
	address, err := normalizeAddress(address)
	if err != nil {
		return HistoryPage{}, err
	}
	if offset < 0 || limit < 1 || limit > 100 {
		return HistoryPage{}, errors.New("invalid history pagination")
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := []string{}
	for i := len(c.pending) - 1; i >= 0; i-- {
		tx := c.pending[i]
		if tx.From == address || tx.To == address {
			ids = append(ids, tx.Hash)
		}
	}
	confirmed := c.accountTx[address]
	total := len(ids) + len(confirmed)
	result := HistoryPage{Address: address, Offset: offset, Total: total, Transactions: []TransactionResult{}}
	if offset > total {
		return result, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	for position := offset; position < end; position++ {
		var id string
		if position < len(ids) {
			id = ids[position]
		} else {
			id = confirmed[len(confirmed)-1-(position-len(ids))]
		}
		tx, _ := c.transactionLocked(id)
		result.Transactions = append(result.Transactions, tx)
	}
	return result, nil
}
