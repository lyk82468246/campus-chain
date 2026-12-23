package exec

import (
	"errors"
	"math"
	"runtime"
	"sync"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

type txStatus uint8

const (
	statusReady txStatus = iota
	statusExecuting
	statusExecuted
	statusValidating
)

type readEntry struct {
	addr   crypto.Address
	verTx  int
	verInc int
}

type txSlot struct {
	status   txStatus
	inc      int
	readSet  []readEntry
	writeSet map[crypto.Address]state.AccountState
	err      error
}

// BlockSTMStats records microarchitectural execution metrics for performance analysis.
type BlockSTMStats struct {
	Workers      int
	TxCount      int
	Executions   int
	RAWAborts    int
	ReExecutions int
}

// ExecuteSequential is the canonical single-threaded in-order reference executor.
// Returns the dirty account delta and total collected transaction fees.
func ExecuteSequential(base *state.SMT, transfers []core.Transaction) (map[crypto.Address]state.AccountState, uint64, error) {
	dirty := make(map[crypto.Address]state.AccountState, len(transfers)*2)
	get := func(addr crypto.Address) state.AccountState {
		if acc, ok := dirty[addr]; ok {
			return acc
		}
		return base.Get(addr)
	}
	var totalFees uint64
	for _, tx := range transfers {
		fromAcc := get(tx.From)
		if tx.Nonce != fromAcc.Nonce {
			return nil, 0, errors.New("incorrect account nonce")
		}
		cost := tx.Value + tx.Fee
		if cost < tx.Value || fromAcc.Balance < cost {
			return nil, 0, errors.New("insufficient balance")
		}
		if tx.From == tx.To {
			fromAcc.Balance -= tx.Fee
			fromAcc.Nonce++
			dirty[tx.From] = fromAcc
		} else {
			toAcc := get(tx.To)
			if toAcc.Balance > math.MaxUint64-tx.Value {
				return nil, 0, errors.New("recipient balance overflow")
			}
			fromAcc.Balance -= cost
			fromAcc.Nonce++
			toAcc.Balance += tx.Value
			dirty[tx.From] = fromAcc
			dirty[tx.To] = toAcc
		}
		if totalFees > math.MaxUint64-tx.Fee {
			return nil, 0, errors.New("total fee overflow")
		}
		totalFees += tx.Fee
	}
	return dirty, totalFees, nil
}

// ExecuteBlockSTM runs optimistic speculative parallel execution over transfers
// using MVCC (register renaming) + RAW hazard validation + abort/re-execution.
// Its committed dirty account map is mathematically guaranteed to equal ExecuteSequential.
func ExecuteBlockSTM(base *state.SMT, transfers []core.Transaction, workers int) (map[crypto.Address]state.AccountState, uint64, BlockSTMStats, error) {
	n := len(transfers)
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
	}
	stats := BlockSTMStats{Workers: workers, TxCount: n}
	if n == 0 {
		return map[crypto.Address]state.AccountState{}, 0, stats, nil
	}
	if workers == 1 {
		dirty, fees, err := ExecuteSequential(base, transfers)
		stats.Executions = n
		return dirty, fees, stats, err
	}

	mvcc := newMVCCStore(base)
	slots := make([]txSlot, n)

	var (
		mu       sync.Mutex
		execIdx  = 0
		valIdx   = 0
		inFlight = 0
		totalEx  = 0
		aborts   = 0
	)

	const (
		taskNone = iota
		taskExec
		taskVal
		taskDone
	)

	nextTask := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()

		// Prefer executing lower-index ready tasks when execIdx <= valIdx.
		if execIdx < n && execIdx <= valIdx {
			for i := execIdx; i < n; i++ {
				if slots[i].status == statusReady {
					slots[i].status = statusExecuting
					execIdx = i + 1
					inFlight++
					return taskExec, i
				}
			}
			execIdx = n
		}

		// Otherwise validate the lowest pending executed task.
		for valIdx < n && slots[valIdx].status == statusExecuted {
			i := valIdx
			slots[i].status = statusValidating
			valIdx++
			inFlight++
			return taskVal, i
		}

		// Fallback: grab any remaining ready execution task ahead of valIdx.
		if execIdx < n {
			for i := execIdx; i < n; i++ {
				if slots[i].status == statusReady {
					slots[i].status = statusExecuting
					execIdx = i + 1
					inFlight++
					return taskExec, i
				}
			}
			execIdx = n
		}

		if execIdx >= n && valIdx >= n && inFlight == 0 {
			return taskDone, -1
		}
		return taskNone, -1
	}

	executeOne := func(i int) {
		tx := transfers[i]
		mu.Lock()
		inc := slots[i].inc
		oldWrites := slots[i].writeSet
		mu.Unlock()

		reads := make([]readEntry, 0, 2)
		writes := make(map[crypto.Address]state.AccountState, 2)

		fromAcc, fromVer, fromInc := mvcc.Read(tx.From, i)
		reads = append(reads, readEntry{addr: tx.From, verTx: fromVer, verInc: fromInc})

		var execErr error
		if tx.Nonce != fromAcc.Nonce {
			execErr = errors.New("incorrect account nonce")
		} else if cost := tx.Value + tx.Fee; cost < tx.Value || fromAcc.Balance < cost {
			execErr = errors.New("insufficient balance")
		} else if tx.From == tx.To {
			fromAcc.Balance -= tx.Fee
			fromAcc.Nonce++
			writes[tx.From] = fromAcc
		} else {
			toAcc, toVer, toInc := mvcc.Read(tx.To, i)
			reads = append(reads, readEntry{addr: tx.To, verTx: toVer, verInc: toInc})
			if toAcc.Balance > math.MaxUint64-tx.Value {
				execErr = errors.New("recipient balance overflow")
			} else {
				fromAcc.Balance -= cost
				fromAcc.Nonce++
				toAcc.Balance += tx.Value
				writes[tx.From] = fromAcc
				writes[tx.To] = toAcc
			}
		}

		// Publish updated write set into MVCC, removing stale keys if any.
		for addr := range oldWrites {
			if _, still := writes[addr]; !still {
				mvcc.Delete(addr, i)
			}
		}
		for addr, acc := range writes {
			mvcc.Write(addr, i, inc, acc)
		}

		mu.Lock()
		slots[i].readSet = reads
		slots[i].writeSet = writes
		slots[i].err = execErr
		slots[i].status = statusExecuted
		totalEx++
		// Must validate i and any later txs that may have speculatively read stale versions.
		if i < valIdx {
			valIdx = i
		}
		inFlight--
		mu.Unlock()
	}

	validateOne := func(i int) {
		mu.Lock()
		reads := slots[i].readSet
		mu.Unlock()

		valid := true
		for _, r := range reads {
			curTx, curInc := mvcc.ReadVersion(r.addr, i)
			if curTx != r.verTx || curInc != r.verInc {
				valid = false
				break
			}
		}

		if valid {
			mu.Lock()
			slots[i].status = statusExecuted
			inFlight--
			mu.Unlock()
			return
		}

		// RAW hazard detected: while tx i is still held in statusValidating (so no
		// worker can re-execute it yet), purge its stale speculative writes from MVCC.
		mu.Lock()
		oldWrites := slots[i].writeSet
		slots[i].writeSet = nil
		mu.Unlock()

		for addr := range oldWrites {
			mvcc.Delete(addr, i)
		}

		mu.Lock()
		slots[i].inc++
		slots[i].status = statusReady
		aborts++
		if i < execIdx {
			execIdx = i
		}
		if i < valIdx {
			valIdx = i
		}
		inFlight--
		mu.Unlock()
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				kind, idx := nextTask()
				switch kind {
				case taskExec:
					executeOne(idx)
				case taskVal:
					validateOne(idx)
				case taskDone:
					return
				default:
					runtime.Gosched()
				}
			}
		}()
	}
	wg.Wait()

	stats.Executions = totalEx
	stats.RAWAborts = aborts
	if totalEx > n {
		stats.ReExecutions = totalEx - n
	}

	// In-order ROB commit check: if any transaction failed after full hazard convergence,
	// it is genuinely invalid in sequential order.
	var totalFees uint64
	for i := 0; i < n; i++ {
		if slots[i].err != nil {
			return nil, 0, stats, slots[i].err
		}
		if totalFees > math.MaxUint64-transfers[i].Fee {
			return nil, 0, stats, errors.New("total fee overflow")
		}
		totalFees += transfers[i].Fee
	}

	return mvcc.FinalDirtyAccounts(), totalFees, stats, nil
}
