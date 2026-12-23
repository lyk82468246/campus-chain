package chain

import (
	"errors"
	"sort"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

const MaxMempoolSize = 4096

type senderNonceKey struct {
	from  crypto.Address
	nonce uint64
}

// Mempool maintains unconfirmed transfer transactions with:
//   - Fee-rate priority selection (highest fee/byte first, respecting per-sender nonce order)
//   - Replace-By-Fee (RBF): a new tx with identical (From, Nonce) and strictly higher Fee replaces the old tx
type Mempool struct {
	byHash   map[crypto.Hash]core.Transaction
	bySender map[senderNonceKey]crypto.Hash
}

func newMempool() *Mempool {
	return &Mempool{
		byHash:   make(map[crypto.Hash]core.Transaction),
		bySender: make(map[senderNonceKey]crypto.Hash),
	}
}

func (m *Mempool) Has(h crypto.Hash) bool {
	_, ok := m.byHash[h]
	return ok
}

func (m *Mempool) Get(h crypto.Hash) (core.Transaction, bool) {
	tx, ok := m.byHash[h]
	return tx, ok
}

func (m *Mempool) Len() int { return len(m.byHash) }

func (m *Mempool) All() []core.Transaction {
	out := make([]core.Transaction, 0, len(m.byHash))
	for _, tx := range m.byHash {
		out = append(out, tx)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From == out[j].From {
			return out[i].Nonce < out[j].Nonce
		}
		if out[i].FeeRate() != out[j].FeeRate() {
			return out[i].FeeRate() > out[j].FeeRate()
		}
		hi, hj := out[i].Hash(), out[j].Hash()
		for k := 0; k < 32; k++ {
			if hi[k] != hj[k] {
				return hi[k] < hj[k]
			}
		}
		return false
	})
	return out
}

// Add validates tx against confirmed state and existing pending transactions of the same sender,
// enforcing nonce monotonicity, balance sufficiency, and Replace-By-Fee (RBF).
func (m *Mempool) Add(tx core.Transaction, confirmed *state.SMT) (replaced bool, err error) {
	if err := tx.ValidateStateless(); err != nil {
		return false, err
	}
	h := tx.Hash()
	if _, exists := m.byHash[h]; exists {
		return false, nil
	}

	baseAcc := confirmed.Get(tx.From)
	if tx.Nonce < baseAcc.Nonce {
		return false, errors.New("nonce already confirmed (replay rejected)")
	}

	key := senderNonceKey{from: tx.From, nonce: tx.Nonce}
	if oldHash, exists := m.bySender[key]; exists {
		oldTx := m.byHash[oldHash]
		if tx.Fee <= oldTx.Fee {
			return false, errors.New("RBF rejected: replacement fee must strictly exceed existing tx fee")
		}
		// Simulate sender's pending chain with the replacement tx to ensure sufficient balance.
		if err := m.verifySenderBalance(tx.From, baseAcc, &tx); err != nil {
			return false, err
		}
		delete(m.byHash, oldHash)
		m.byHash[h] = tx
		m.bySender[key] = h
		return true, nil
	}

	if len(m.byHash) >= MaxMempoolSize {
		return false, errors.New("mempool full")
	}

	// Ensure contiguous nonce or check balance over sender's pending queue.
	if err := m.verifySenderBalance(tx.From, baseAcc, &tx); err != nil {
		return false, err
	}

	m.byHash[h] = tx
	m.bySender[key] = h
	return false, nil
}

func (m *Mempool) verifySenderBalance(sender crypto.Address, base state.AccountState, candidate *core.Transaction) error {
	var senderTxs []core.Transaction
	for _, tx := range m.byHash {
		if tx.From == sender && (candidate == nil || tx.Nonce != candidate.Nonce) {
			senderTxs = append(senderTxs, tx)
		}
	}
	if candidate != nil {
		senderTxs = append(senderTxs, *candidate)
	}
	sort.Slice(senderTxs, func(i, j int) bool { return senderTxs[i].Nonce < senderTxs[j].Nonce })

	bal := base.Balance
	expectedNonce := base.Nonce
	for _, tx := range senderTxs {
		if tx.Nonce != expectedNonce {
			return errors.New("nonce gap in sender pending queue")
		}
		cost := tx.Value + tx.Fee
		if cost < tx.Value || bal < cost {
			return errors.New("insufficient balance for pending transaction")
		}
		if tx.From == tx.To {
			bal -= tx.Fee
		} else {
			bal -= cost
		}
		expectedNonce++
	}
	return nil
}

// SelectForBlock picks up to maxTxs executable transactions ordered by highest fee-rate
// while preserving strict per-sender nonce order and verifying balances against confirmed state.
func (m *Mempool) SelectForBlock(confirmed *state.SMT, maxTxs int) []core.Transaction {
	if len(m.byHash) == 0 || maxTxs <= 0 {
		return nil
	}
	bySender := make(map[crypto.Address][]core.Transaction)
	for _, tx := range m.byHash {
		bySender[tx.From] = append(bySender[tx.From], tx)
	}
	for s := range bySender {
		sort.Slice(bySender[s], func(i, j int) bool { return bySender[s][i].Nonce < bySender[s][j].Nonce })
	}

	sim := make(map[crypto.Address]state.AccountState)
	get := func(a crypto.Address) state.AccountState {
		if acc, ok := sim[a]; ok {
			return acc
		}
		return confirmed.Get(a)
	}

	selected := make([]core.Transaction, 0, maxTxs)
	for len(selected) < maxTxs {
		var (
			bestSender crypto.Address
			bestTx     core.Transaction
			found      bool
		)
		for sender, queue := range bySender {
			if len(queue) == 0 {
				continue
			}
			tx := queue[0]
			acc := get(sender)
			if tx.Nonce != acc.Nonce {
				continue
			}
			cost := tx.Value + tx.Fee
			if cost < tx.Value || acc.Balance < cost {
				continue
			}
			if !found || tx.FeeRate() > bestTx.FeeRate() ||
				(tx.FeeRate() == bestTx.FeeRate() && tx.Fee > bestTx.Fee) {
				bestSender = sender
				bestTx = tx
				found = true
			}
		}
		if !found {
			break
		}
		selected = append(selected, bestTx)
		bySender[bestSender] = bySender[bestSender][1:]

		fromAcc := get(bestTx.From)
		if bestTx.From == bestTx.To {
			fromAcc.Balance -= bestTx.Fee
			fromAcc.Nonce++
			sim[bestTx.From] = fromAcc
		} else {
			toAcc := get(bestTx.To)
			fromAcc.Balance -= bestTx.Value + bestTx.Fee
			fromAcc.Nonce++
			toAcc.Balance += bestTx.Value
			sim[bestTx.From] = fromAcc
			sim[bestTx.To] = toAcc
		}
	}
	return selected
}

// Reconcile drops confirmed/invalid transactions and re-admits orphaned transactions after a reorg.
func (m *Mempool) Reconcile(confirmed *state.SMT, extraCandidates []core.Transaction) {
	all := make([]core.Transaction, 0, len(m.byHash)+len(extraCandidates))
	all = append(all, extraCandidates...)
	for _, tx := range m.byHash {
		all = append(all, tx)
	}
	// Sort by nonce ascending so multi-tx chains from the same sender re-admit cleanly.
	sort.Slice(all, func(i, j int) bool {
		if all[i].Nonce != all[j].Nonce {
			return all[i].Nonce < all[j].Nonce
		}
		return all[i].Fee > all[j].Fee
	})

	fresh := newMempool()
	for _, tx := range all {
		_, _ = fresh.Add(tx, confirmed)
	}
	m.byHash = fresh.byHash
	m.bySender = fresh.bySender
}
