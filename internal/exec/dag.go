package exec

import (
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

// StaticDAGStats reports dependency-graph microarchitectural metrics for static scheduling.
type StaticDAGStats struct {
	Workers           int
	TxCount           int
	Waves             int     // critical-path depth D (number of sequential barrier waves)
	MaxWaveWidth      int     // maximum number of independent txs in a single wave
	AverageParallelism float64 // N / D (theoretical average ILP bound)
}

// ExecuteStaticDAG implements static access-list dependency-graph scheduling
// (analogous to CPU static scoreboarding / Solana Sealevel).
//
// Because every transfer transaction's read/write footprint {From, To} is known
// a priori, we partition the block into conflict-free topological waves in O(N) time:
//   wave[i] = 1 + max(lastWave[From], lastWave[To])   (0 if no earlier tx touched From/To)
// All transactions within the same wave touch strictly disjoint accounts and therefore
// execute concurrently across worker threads with ZERO locks, ZERO MVCC overhead, and
// ZERO RAW aborts. Waves commit in strict topological order (0 -> D-1), guaranteeing
// bit-for-bit identical state to sequential execution.
func ExecuteStaticDAG(base *state.SMT, transfers []core.Transaction, workers int) (map[crypto.Address]state.AccountState, uint64, StaticDAGStats, error) {
	n := len(transfers)
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
	}
	stats := StaticDAGStats{Workers: workers, TxCount: n}
	if n == 0 {
		return map[crypto.Address]state.AccountState{}, 0, stats, nil
	}

	// Phase A: O(N) static dependency graph construction -> topological wave assignment.
	lastWave := make(map[crypto.Address]int, n*2)
	var waves [][]int
	for i, tx := range transfers {
		w := 0
		if lw, ok := lastWave[tx.From]; ok && lw+1 > w {
			w = lw + 1
		}
		if lw, ok := lastWave[tx.To]; ok && lw+1 > w {
			w = lw + 1
		}
		lastWave[tx.From] = w
		lastWave[tx.To] = w
		for len(waves) <= w {
			waves = append(waves, nil)
		}
		waves[w] = append(waves[w], i)
	}

	stats.Waves = len(waves)
	for _, wave := range waves {
		if len(wave) > stats.MaxWaveWidth {
			stats.MaxWaveWidth = len(wave)
		}
	}
	stats.AverageParallelism = float64(n) / float64(len(waves))

	// Phase B: Wave-by-wave lock-free parallel execution.
	// Pre-populate dirty map with every touched account so workers write ONLY to
	// distinct pre-allocated slots (no concurrent map resizing or key collisions!).
	addrIndex := make(map[crypto.Address]int, len(lastWave))
	addrs := make([]crypto.Address, 0, len(lastWave))
	accs := make([]state.AccountState, 0, len(lastWave))
	for addr := range lastWave {
		addrIndex[addr] = len(addrs)
		addrs = append(addrs, addr)
		accs = append(accs, base.Get(addr))
	}

	type txSlots struct {
		fromIdx int
		toIdx   int
	}
	mapped := make([]txSlots, n)
	for i, tx := range transfers {
		mapped[i] = txSlots{
			fromIdx: addrIndex[tx.From],
			toIdx:   addrIndex[tx.To],
		}
	}

	execTx := func(txIdx int) error {
		tx := transfers[txIdx]
		fi := mapped[txIdx].fromIdx
		ti := mapped[txIdx].toIdx
		fromAcc := accs[fi]
		if tx.Nonce != fromAcc.Nonce {
			return errors.New("incorrect account nonce")
		}
		cost := tx.Value + tx.Fee
		if cost < tx.Value || fromAcc.Balance < cost {
			return errors.New("insufficient balance")
		}
		if fi == ti {
			fromAcc.Balance -= tx.Fee
			fromAcc.Nonce++
			accs[fi] = fromAcc
			return nil
		}
		toAcc := accs[ti]
		if toAcc.Balance > math.MaxUint64-tx.Value {
			return errors.New("recipient balance overflow")
		}
		fromAcc.Balance -= cost
		fromAcc.Nonce++
		toAcc.Balance += tx.Value
		accs[fi] = fromAcc
		accs[ti] = toAcc
		return nil
	}

	for _, wave := range waves {
		if workers == 1 || len(wave) < 4 {
			for _, txIdx := range wave {
				if err := execTx(txIdx); err != nil {
					return nil, 0, stats, err
				}
			}
			continue
		}
		wCount := workers
		if wCount > len(wave) {
			wCount = len(wave)
		}
		var (
			cursor int64 = -1
			failed int32
			errMu  sync.Mutex
			first  error
			wg     sync.WaitGroup
		)
		for w := 0; w < wCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					if atomic.LoadInt32(&failed) != 0 {
						return
					}
					pos := int(atomic.AddInt64(&cursor, 1))
					if pos >= len(wave) {
						return
					}
					if err := execTx(wave[pos]); err != nil {
						if atomic.CompareAndSwapInt32(&failed, 0, 1) {
							errMu.Lock()
							first = err
							errMu.Unlock()
						}
						return
					}
				}
			}()
		}
		wg.Wait()
		if first != nil {
			return nil, 0, stats, first
		}
	}

	var totalFees uint64
	for _, tx := range transfers {
		if totalFees > math.MaxUint64-tx.Fee {
			return nil, 0, stats, errors.New("total fee overflow")
		}
		totalFees += tx.Fee
	}

	dirty := make(map[crypto.Address]state.AccountState, len(addrs))
	for i, addr := range addrs {
		dirty[addr] = accs[i]
	}
	return dirty, totalFees, stats, nil
}
