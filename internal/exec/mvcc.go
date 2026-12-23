package exec

import (
	"sync"

	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

const mvccShards = 64

type mvccVersion struct {
	txIdx int
	inc   int
	acc   state.AccountState
}

type mvccShard struct {
	mu   sync.RWMutex
	data map[crypto.Address][]mvccVersion // kept sorted by txIdx ascending
}

// mvccStore implements Multi-Version Concurrency Control for Block-STM.
// Analogous to hardware register renaming (Tomasulo's algorithm), maintaining
// per-tx versions eliminates WAR and WAW false data hazards across concurrent workers.
type mvccStore struct {
	base   *state.SMT
	shards [mvccShards]mvccShard
}

func newMVCCStore(base *state.SMT) *mvccStore {
	s := &mvccStore{base: base}
	for i := range s.shards {
		s.shards[i].data = make(map[crypto.Address][]mvccVersion)
	}
	return s
}

func (s *mvccStore) shard(addr crypto.Address) *mvccShard {
	return &s.shards[addr[0]&(mvccShards-1)]
}

// Read returns the latest version written by any tx with index < txIdx,
// or the confirmed base state (version -1, inc 0) if no earlier tx touched addr.
func (s *mvccStore) Read(addr crypto.Address, txIdx int) (state.AccountState, int, int) {
	sh := s.shard(addr)
	sh.mu.RLock()
	entries := sh.data[addr]
	bestIdx := -1
	bestInc := 0
	var bestAcc state.AccountState
	found := false
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].txIdx < txIdx {
			bestIdx = entries[i].txIdx
			bestInc = entries[i].inc
			bestAcc = entries[i].acc
			found = true
			break
		}
	}
	sh.mu.RUnlock()
	if !found {
		return s.base.Get(addr), -1, 0
	}
	return bestAcc, bestIdx, bestInc
}

// ReadVersion returns only the (txIdx, inc) metadata visible to txIdx, used during RAW validation.
func (s *mvccStore) ReadVersion(addr crypto.Address, txIdx int) (int, int) {
	sh := s.shard(addr)
	sh.mu.RLock()
	entries := sh.data[addr]
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].txIdx < txIdx {
			t, inc := entries[i].txIdx, entries[i].inc
			sh.mu.RUnlock()
			return t, inc
		}
	}
	sh.mu.RUnlock()
	return -1, 0
}

// Write inserts or updates txIdx's speculative write for addr.
func (s *mvccStore) Write(addr crypto.Address, txIdx, inc int, acc state.AccountState) {
	sh := s.shard(addr)
	sh.mu.Lock()
	entries := sh.data[addr]
	inserted := false
	for i := range entries {
		if entries[i].txIdx == txIdx {
			entries[i].inc = inc
			entries[i].acc = acc
			inserted = true
			break
		}
		if entries[i].txIdx > txIdx {
			entries = append(entries, mvccVersion{})
			copy(entries[i+1:], entries[i:])
			entries[i] = mvccVersion{txIdx: txIdx, inc: inc, acc: acc}
			inserted = true
			break
		}
	}
	if !inserted {
		entries = append(entries, mvccVersion{txIdx: txIdx, inc: inc, acc: acc})
	}
	sh.data[addr] = entries
	sh.mu.Unlock()
}

// Delete removes txIdx's speculative write for addr upon abort or write-set shrinkage.
func (s *mvccStore) Delete(addr crypto.Address, txIdx int) {
	sh := s.shard(addr)
	sh.mu.Lock()
	entries := sh.data[addr]
	for i := range entries {
		if entries[i].txIdx == txIdx {
			entries = append(entries[:i], entries[i+1:]...)
			if len(entries) == 0 {
				delete(sh.data, addr)
			} else {
				sh.data[addr] = entries
			}
			break
		}
	}
	sh.mu.Unlock()
}

// FinalDirtyAccounts collects the highest-index committed account value for every touched address.
func (s *mvccStore) FinalDirtyAccounts() map[crypto.Address]state.AccountState {
	dirty := make(map[crypto.Address]state.AccountState)
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.RLock()
		for addr, entries := range sh.data {
			if len(entries) > 0 {
				dirty[addr] = entries[len(entries)-1].acc
			}
		}
		sh.mu.RUnlock()
	}
	return dirty
}
