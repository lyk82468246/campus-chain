package exec

import (
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

// ExecMode selects the Stage-2 transaction execution engine.
type ExecMode string

const (
	ModeSequential ExecMode = "sequential"
	ModeStaticDAG  ExecMode = "static-dag"
	ModeBlockSTM   ExecMode = "block-stm"
)

// PipelineMetrics provides stage-by-stage timing breakdown of the 4-stage
// block validation pipeline (SigVerify -> Exec -> SMT Commit).
type PipelineMetrics struct {
	Mode        ExecMode      `json:"mode"`
	TxCount     int           `json:"tx_count"`
	Workers     int           `json:"workers"`
	SigVerify   time.Duration `json:"sig_verify_ns"`
	Execution   time.Duration `json:"execution_ns"`
	SMTCommit   time.Duration `json:"smt_commit_ns"`
	Total       time.Duration `json:"total_ns"`
	RAWAborts   int           `json:"raw_aborts"`
	Executions  int           `json:"executions"`
	DAGWaves    int           `json:"dag_waves"`
	DAGAvgILP   float64       `json:"dag_avg_ilp"`
	StateRoot   crypto.Hash   `json:"state_root"`
}

// ParallelVerifySignatures runs Stage 1 (stateless ECDSA P-256 verification)
// concurrently across workers with zero lock contention.
func ParallelVerifySignatures(transfers []core.Transaction, workers int) error {
	n := len(transfers)
	if n == 0 {
		return nil
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if workers == 1 || n < 4 {
		for _, tx := range transfers {
			if err := tx.ValidateStateless(); err != nil {
				return err
			}
		}
		return nil
	}
	if workers > n {
		workers = n
	}

	var (
		next   int64 = -1
		failed int32
		errMu  sync.Mutex
		first  error
		wg     sync.WaitGroup
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if atomic.LoadInt32(&failed) != 0 {
					return
				}
				idx := int(atomic.AddInt64(&next, 1))
				if idx >= n {
					return
				}
				if err := transfers[idx].ValidateStateless(); err != nil {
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
	return first
}

// ExecuteBlock executes a block's transactions using the default Block-STM engine
// (or sequential when workers==1) with parallel SMT commit.
func ExecuteBlock(base *state.SMT, block core.Block, workers int) (*state.SMT, PipelineMetrics, error) {
	mode := ModeBlockSTM
	if workers == 1 {
		mode = ModeSequential
	}
	return ExecuteBlockWithOptions(base, block, mode, workers, workers > 1)
}

// ExecuteBlockWithOptions runs the 4-stage validation pipeline with selectable Stage-2
// execution engine (Sequential / Static-DAG / Block-STM) and selectable Stage-3 SMT mode
// (serial vs. 8-way parallel prefix subtree commit) for controlled microarchitectural ablations.
func ExecuteBlockWithOptions(base *state.SMT, block core.Block, mode ExecMode, workers int, parallelSMT bool) (*state.SMT, PipelineMetrics, error) {
	totalStart := time.Now()
	if len(block.Transactions) < 1 || len(block.Transactions) > core.MaxBlockTxs+1 {
		return nil, PipelineMetrics{}, errors.New("invalid block transaction count")
	}
	cb := block.Transactions[0]
	if cb.Type != core.TxCoinbase || cb.Network != core.NetworkMagic ||
		!cb.From.IsZero() || cb.To.IsZero() || !cb.Signature.IsZero() ||
		cb.Fee != 0 || cb.Nonce != uint64(block.Header.Height) ||
		cb.Timestamp != block.Header.Timestamp {
		return nil, PipelineMetrics{}, errors.New("invalid coinbase transaction")
	}

	transfers := block.Transactions[1:]
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
	}

	// Stage 1: Parallel Stateless Validation & ECDSA Signature Verification
	t1 := time.Now()
	sigWorkers := workers
	if mode == ModeSequential {
		sigWorkers = 1
	}
	if err := ParallelVerifySignatures(transfers, sigWorkers); err != nil {
		return nil, PipelineMetrics{}, err
	}
	sigDur := time.Since(t1)

	// Stage 2: Transaction Execution (Sequential vs. Static DAG vs. Dynamic Block-STM)
	t2 := time.Now()
	var (
		dirty      map[crypto.Address]state.AccountState
		totalFees  uint64
		rawAborts  int
		executions = len(transfers)
		dagWaves   int
		dagAvgILP  float64
		err        error
	)
	switch mode {
	case ModeSequential:
		dirty, totalFees, err = ExecuteSequential(base, transfers)
	case ModeStaticDAG:
		var dStats StaticDAGStats
		dirty, totalFees, dStats, err = ExecuteStaticDAG(base, transfers, workers)
		dagWaves = dStats.Waves
		dagAvgILP = dStats.AverageParallelism
	case ModeBlockSTM:
		var stmStats BlockSTMStats
		dirty, totalFees, stmStats, err = ExecuteBlockSTM(base, transfers, workers)
		rawAborts = stmStats.RAWAborts
		executions = stmStats.Executions
	default:
		return nil, PipelineMetrics{}, errors.New("unknown execution mode")
	}
	if err != nil {
		return nil, PipelineMetrics{}, err
	}
	execDur := time.Since(t2)

	expectedReward := core.BlockReward + totalFees
	if expectedReward < core.BlockReward || cb.Value != expectedReward {
		return nil, PipelineMetrics{}, errors.New("coinbase reward does not match block reward + fees")
	}

	// Credit miner coinbase reward AFTER transfers so same-block rewards cannot be spent early.
	minerAcc, ok := dirty[cb.To]
	if !ok {
		minerAcc = base.Get(cb.To)
	}
	if minerAcc.Balance > math.MaxUint64-cb.Value {
		return nil, PipelineMetrics{}, errors.New("miner balance overflow")
	}
	minerAcc.Balance += cb.Value
	dirty[cb.To] = minerAcc

	// Stage 3: Immutable Path-Copying (CoW) SMT State Commitment
	// Zero full-tree clone: shares all unmodified subtrees immutably with parent state.
	t3 := time.Now()
	var nextState *state.SMT
	if parallelSMT && workers > 1 {
		nextState = base.ApplyBatchCoW(dirty, workers)
	} else {
		nextState = base.ApplyBatch(dirty)
	}
	stateRoot := nextState.Root()
	smtDur := time.Since(t3)

	metrics := PipelineMetrics{
		Mode:       mode,
		TxCount:    len(transfers),
		Workers:    workers,
		SigVerify:  sigDur,
		Execution:  execDur,
		SMTCommit:  smtDur,
		Total:      time.Since(totalStart),
		RAWAborts:  rawAborts,
		Executions: executions,
		DAGWaves:   dagWaves,
		DAGAvgILP:  dagAvgILP,
		StateRoot:  stateRoot,
	}
	return nextState, metrics, nil
}
