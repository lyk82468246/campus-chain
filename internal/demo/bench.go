package demo

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/exec"
	"campus-chain/internal/p2p"
	"campus-chain/internal/state"
)

type PoWPoint struct {
	Label      string  `json:"label"`
	Cores      int     `json:"cores"`
	Throughput float64 `json:"throughput_mhs"`
	LatencyNs  float64 `json:"latency_ns"`
	Speedup    float64 `json:"speedup_vs_json"`
}

type PipelinePoint struct {
	Workload    string  `json:"workload"`
	Mode        string  `json:"mode"`
	ParallelSMT bool    `json:"parallel_smt"`
	Workers     int     `json:"workers"`
	SigMs       float64 `json:"sig_ms"`
	ExecMs      float64 `json:"exec_ms"`
	SMTM        float64 `json:"smt_ms"`
	TotalMs     float64 `json:"total_ms"`
	Speedup     float64 `json:"speedup"`
	RAWAborts   int     `json:"raw_aborts"`
	DAGWaves    int     `json:"dag_waves"`
	DAGAvgILP   float64 `json:"dag_avg_ilp"`
	UniqueDirty int     `json:"unique_dirty"`
	Match       bool    `json:"state_root_match"`
}

type SPVMetrics struct {
	Blocks             int     `json:"blocks"`
	TxsPerBlock        int     `json:"txs_per_block"`
	Accounts           int     `json:"accounts"`
	FullChainBytes     int     `json:"full_chain_bytes"`
	SPVHeaderBytes     int     `json:"spv_header_bytes"`
	BandwidthSavedPct  float64 `json:"bandwidth_saved_pct"`
	MerkleProofBytes   int     `json:"merkle_proof_bytes"`
	NaiveSMTProofBytes int     `json:"naive_smt_proof_bytes"`
	CompactSMTIncBytes int     `json:"compact_smt_inc_bytes"`
	CompactSMTNonBytes int     `json:"compact_smt_non_bytes"`
}

type DecodeBenchPoint struct {
	Codec     string  `json:"codec"`
	WireBytes int     `json:"wire_bytes"`
	LatencyUs float64 `json:"latency_us"`
	AllocKB   float64 `json:"alloc_kb"`
	Allocs    uint64  `json:"allocs"`
}

type CoWBenchMetrics struct {
	Accounts        int     `json:"accounts"`
	DirtyPerBlock   int     `json:"dirty_per_block"`
	FullCloneUs     float64 `json:"full_clone_us"`
	FullCloneKB     float64 `json:"full_clone_kb"`
	FullCloneAllocs uint64  `json:"full_clone_allocs"`
	CoWUs           float64 `json:"cow_us"`
	CoWKB           float64 `json:"cow_kb"`
	CoWAllocs       uint64  `json:"cow_allocs"`
}

type CompactBlockMetrics struct {
	TxCount        int     `json:"tx_count"`
	FullBlockBytes int     `json:"full_block_bytes"`
	CompactBytes   int     `json:"compact_bytes"`
	SavedPct       float64 `json:"saved_pct"`
}

type HardwareMetrics struct {
	Decode  []DecodeBenchPoint  `json:"block_decode_500tx"`
	CoWSMT  CoWBenchMetrics     `json:"cow_smt_10k"`
	Compact CompactBlockMetrics `json:"compact_block_500tx"`
}

type BenchReport struct {
	CPU      string          `json:"cpu"`
	GoVer    string          `json:"go_version"`
	PoW      []PoWPoint      `json:"pow"`
	Amdahl   []PipelinePoint `json:"amdahl_smt_ablation"`
	ThreeWay []PipelinePoint `json:"three_way_exec"`
	SPV      SPVMetrics      `json:"spv"`
	Hardware HardwareMetrics `json:"hardware_friendliness"`
}

// RunAblationBenchmarks executes reproducible microarchitectural ablations and optionally writes JSON metrics.
func RunAblationBenchmarks(jsonOut string) error {
	report := BenchReport{
		CPU:   fmt.Sprintf("%d logical cores (%s/%s)", runtime.NumCPU(), runtime.GOOS, runtime.GOARCH),
		GoVer: runtime.Version(),
	}

	fmt.Printf("=== Campus-Chain v3 Microarchitectural Ablation Suite ===\n")
	fmt.Printf("Host: %s, %s\n\n", report.CPU, report.GoVer)

	report.PoW = benchPoW()
	fmt.Println()
	var err error
	report.Amdahl, report.ThreeWay, err = benchThreeWayPipeline()
	if err != nil {
		return err
	}
	fmt.Println()
	report.SPV = benchSPVFootprint()
	fmt.Println()
	report.Hardware = benchHardwareFriendliness()

	if jsonOut != "" {
		if err := os.MkdirAll(filepath.Dir(jsonOut), 0o755); err != nil {
			return err
		}
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(jsonOut, raw, 0o644); err != nil {
			return err
		}
		fmt.Printf("\nSaved benchmark JSON to %s\n", jsonOut)
	}
	return nil
}

func benchPoW() []PoWPoint {
	fmt.Println("## Experiment 1: BlockHeader Encoding, SHA-256 Midstate & SPMD Multi-Core Scaling")
	h := core.BlockHeader{
		Version:    core.ProtocolVersion,
		Network:    core.NetworkMagic,
		Height:     1,
		PrevHash:   crypto.SHA256([]byte("prev")),
		MerkleRoot: crypto.SHA256([]byte("merkle")),
		StateRoot:  crypto.SHA256([]byte("state")),
		Timestamp:  1735000000,
		Bits:       consensus.DefaultGenesisBits,
	}

	const jsonIters = 150_000
	t0 := time.Now()
	for i := uint32(0); i < jsonIters; i++ {
		h.Nonce = i
		_ = consensus.HashHeaderJSON(h)
	}
	jsonDur := time.Since(t0)
	jsonRate := float64(jsonIters) / jsonDur.Seconds() / 1e6

	const binIters = 1_000_000
	t1 := time.Now()
	for i := uint32(0); i < binIters; i++ {
		h.Nonce = i
		_ = consensus.HashHeaderBinary(h)
	}
	binDur := time.Since(t1)
	binRate := float64(binIters) / binDur.Seconds() / 1e6

	c0, tail := h.SplitChunks()
	mid := crypto.NewMidstate(c0)
	mh := crypto.NewMidstateHasher(mid)
	t2 := time.Now()
	for i := uint32(0); i < binIters; i++ {
		binary.LittleEndian.PutUint32(tail[48:52], i)
		_ = mh.DoubleHashTail(tail[:])
	}
	midDur := time.Since(t2)
	midRate := float64(binIters) / midDur.Seconds() / 1e6

	points := []PoWPoint{
		{Label: "JSON (1c)", Cores: 1, Throughput: jsonRate, LatencyNs: float64(jsonDur.Nanoseconds()) / jsonIters, Speedup: 1.0},
		{Label: "116B Binary (1c)", Cores: 1, Throughput: binRate, LatencyNs: float64(binDur.Nanoseconds()) / binIters, Speedup: binRate / jsonRate},
		{Label: "Midstate (1c)", Cores: 1, Throughput: midRate, LatencyNs: float64(midDur.Nanoseconds()) / binIters, Speedup: midRate / jsonRate},
	}

	fmt.Println("| Configuration | Throughput (MH/s) | Latency (ns/hash) | Speedup vs JSON | Speedup vs 1c Midstate |")
	fmt.Println("|---|---:|---:|---:|---:|")
	fmt.Printf("| JSON Marshal + SHA-256d (1 core) | %.3f | %.1f | 1.00x | — |\n", points[0].Throughput, points[0].LatencyNs)
	fmt.Printf("| 116B Binary, No Midstate (1 core) | %.3f | %.1f | %.2fx | — |\n", points[1].Throughput, points[1].LatencyNs, points[1].Speedup)
	fmt.Printf("| 116B Binary + Midstate (1 core) | %.3f | %.1f | %.2fx | 1.00x |\n", points[2].Throughput, points[2].LatencyNs, points[2].Speedup)

	maxC := runtime.NumCPU()
	for _, w := range []int{2, 4, 8} {
		if w > maxC {
			continue
		}
		perWorker := uint32(1_000_000)
		total := uint64(perWorker) * uint64(w)
		start := time.Now()
		var wg sync.WaitGroup
		for id := 0; id < w; id++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				lmh := crypto.NewMidstateHasher(mid)
				ltail := tail
				for i := uint32(0); i < perWorker; i++ {
					binary.LittleEndian.PutUint32(ltail[48:52], i*uint32(w)+uint32(wid))
					_ = lmh.DoubleHashTail(ltail[:])
				}
			}(id)
		}
		wg.Wait()
		dur := time.Since(start)
		rate := float64(total) / dur.Seconds() / 1e6
		lat := float64(dur.Nanoseconds()) / float64(total)
		points = append(points, PoWPoint{
			Label:      fmt.Sprintf("Midstate+SPMD (%dc)", w),
			Cores:      w,
			Throughput: rate,
			LatencyNs:  lat,
			Speedup:    rate / jsonRate,
		})
		fmt.Printf("| 116B Binary + Midstate + SPMD (%d cores) | %.3f | %.1f | %.2fx | %.2fx |\n",
			w, rate, lat, rate/jsonRate, rate/midRate)
	}
	return points
}

type contentionProfile struct {
	name          string
	totalAccounts int
	hotAccounts   int
	hotProb       float64
}

func buildWorkloadBlock(seed int64, txCount int, prof contentionProfile) (*state.SMT, core.Block, error) {
	rng := rand.New(rand.NewSource(seed))
	keys := make([]*crypto.KeyPair, prof.totalAccounts)
	for i := range keys {
		kp, err := crypto.GenerateKeyPair()
		if err != nil {
			return nil, core.Block{}, err
		}
		keys[i] = kp
	}
	base := state.NewSMT()
	nonces := make([]uint64, prof.totalAccounts)
	for _, kp := range keys {
		base.Set(kp.Address(), state.AccountState{Balance: 10_000_000, Nonce: 0})
	}

	transfers := make([]core.Transaction, 0, txCount)
	var totalFees uint64
	for i := 0; i < txCount; i++ {
		var from, to int
		if prof.hotProb == 0 {
			from = (i * 2) % prof.totalAccounts
			to = (i*2 + 1) % prof.totalAccounts
		} else {
			if rng.Float64() < prof.hotProb {
				from = rng.Intn(prof.hotAccounts)
			} else {
				from = prof.hotAccounts + rng.Intn(prof.totalAccounts-prof.hotAccounts)
			}
			if rng.Float64() < prof.hotProb {
				to = rng.Intn(prof.hotAccounts)
			} else {
				to = prof.hotAccounts + rng.Intn(prof.totalAccounts-prof.hotAccounts)
			}
		}
		fee := uint64(10)
		tx, err := core.NewTransfer(keys[from], keys[to].Address(), 100, fee, nonces[from], 1735000010)
		if err != nil {
			return nil, core.Block{}, err
		}
		nonces[from]++
		totalFees += fee
		transfers = append(transfers, tx)
	}
	cb := core.NewCoinbase(keys[0].Address(), 1, core.BlockReward+totalFees, 1735000010)
	blk := core.Block{
		Header:       core.BlockHeader{Height: 1, Timestamp: 1735000010},
		Transactions: append([]core.Transaction{cb}, transfers...),
	}
	return base, blk, nil
}

func measurePipeline(base *state.SMT, blk core.Block, workload string, mode exec.ExecMode, workers int, parSMT bool, fixedSigMs float64, seqMs float64, seqRoot crypto.Hash) (PipelinePoint, crypto.Hash, error) {
	// Warmup + correctness verification through the full 4-stage pipeline.
	_, refMetrics, err := exec.ExecuteBlockWithOptions(base, blk, mode, workers, parSMT)
	if err != nil {
		return PipelinePoint{}, crypto.ZeroHash, err
	}

	transfers := blk.Transactions[1:]
	cb := blk.Transactions[0]

	// Stage 1: ECDSA signature verification (averaged over multiple iterations to suppress OS jitter).
	sigMs := fixedSigMs
	if sigMs <= 0 {
		sigWorkers := workers
		if mode == exec.ModeSequential {
			sigWorkers = 1
		}
		const sigIters = 15
		_ = exec.ParallelVerifySignatures(transfers, sigWorkers)
		t1 := time.Now()
		for i := 0; i < sigIters; i++ {
			if err := exec.ParallelVerifySignatures(transfers, sigWorkers); err != nil {
				return PipelinePoint{}, crypto.ZeroHash, err
			}
		}
		sigMs = float64(time.Since(t1).Microseconds()) / 1000.0 / float64(sigIters)
	}

	// Stage 2: High-resolution multi-iteration loop (eliminates Windows ~0.5 ms monotonic clock quantization).
	const execIters = 200
	var (
		dirty      map[crypto.Address]state.AccountState
		totalFees  uint64
		rawAborts  int
		dagWaves   int
		dagAvgILP  float64
	)
	t2 := time.Now()
	for i := 0; i < execIters; i++ {
		switch mode {
		case exec.ModeSequential:
			dirty, totalFees, err = exec.ExecuteSequential(base, transfers)
		case exec.ModeStaticDAG:
			var ds exec.StaticDAGStats
			dirty, totalFees, ds, err = exec.ExecuteStaticDAG(base, transfers, workers)
			dagWaves = ds.Waves
			dagAvgILP = ds.AverageParallelism
		case exec.ModeBlockSTM:
			var ss exec.BlockSTMStats
			dirty, totalFees, ss, err = exec.ExecuteBlockSTM(base, transfers, workers)
			rawAborts = ss.RAWAborts
		}
		if err != nil {
			return PipelinePoint{}, crypto.ZeroHash, err
		}
	}
	execMs := float64(time.Since(t2).Microseconds()) / 1000.0 / float64(execIters)

	// Credit miner coinbase reward after transfers to match ExecuteBlockWithOptions exactly.
	minerAcc, ok := dirty[cb.To]
	if !ok {
		minerAcc = base.Get(cb.To)
	}
	minerAcc.Balance += core.BlockReward + totalFees
	dirty[cb.To] = minerAcc

	// Stage 3: High-resolution multi-iteration SMT commitment (serial vs 8-way CoW parallel).
	const smtIters = 15
	var lastRoot crypto.Hash
	t3 := time.Now()
	for i := 0; i < smtIters; i++ {
		var next *state.SMT
		if parSMT && workers > 1 {
			next = base.ApplyBatchCoW(dirty, workers)
		} else {
			next = base.ApplyBatch(dirty)
		}
		lastRoot = next.Root()
	}
	smtMs := float64(time.Since(t3).Microseconds()) / 1000.0 / float64(smtIters)
	if lastRoot != refMetrics.StateRoot {
		return PipelinePoint{}, crypto.ZeroHash, fmt.Errorf("benchmark state root mismatch")
	}

	totMs := sigMs + execMs + smtMs
	if seqMs == 0 {
		seqMs = totMs
		seqRoot = lastRoot
	}
	return PipelinePoint{
		Workload:    workload,
		Mode:        string(mode),
		ParallelSMT: parSMT,
		Workers:     workers,
		SigMs:       sigMs,
		ExecMs:      execMs,
		SMTM:        smtMs,
		TotalMs:     totMs,
		Speedup:     seqMs / totMs,
		RAWAborts:   rawAborts,
		DAGWaves:    dagWaves,
		DAGAvgILP:   dagAvgILP,
		UniqueDirty: len(dirty),
		Match:       lastRoot == seqRoot,
	}, lastRoot, nil
}

func benchThreeWayPipeline() ([]PipelinePoint, []PipelinePoint, error) {
	profiles := []contentionProfile{
		{name: "Low (0% Disjoint)", totalAccounts: 1000, hotAccounts: 0, hotProb: 0.0},
		{name: "Medium (40% Hot-8)", totalAccounts: 200, hotAccounts: 8, hotProb: 0.4},
		{name: "High (90% Hot-4)", totalAccounts: 200, hotAccounts: 4, hotProb: 0.9},
	}

	maxC := runtime.NumCPU()
	if maxC > 8 {
		maxC = 8
	}

	// Experiment 2A: Amdahl's Law Stage-3 SMT Parallelization Ablation (Low Contention, 500 Txs)
	fmt.Println("## Experiment 2A: Stage-3 Amdahl Bottleneck Ablation (Low Contention, 500 Txs / 1000 Accounts)")
	fmt.Println("| Pipeline Variant | Workers | SigVerify (ms) | Exec (ms) | SMT (ms) | Total (ms) | Speedup |")
	fmt.Println("|---|---:|---:|---:|---:|---:|---:|")

	lowBase, lowBlk, err := buildWorkloadBlock(100, 500, profiles[0])
	if err != nil {
		return nil, nil, err
	}
	var amdahl []PipelinePoint
	pSeq, lowRoot, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeSequential, 1, false, 0, 0, crypto.ZeroHash)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pSeq)
	fmt.Printf("| Sequential Baseline (Serial SMT) | 1 | %.2f | %.3f | %.2f | %.2f | 1.00x |\n", pSeq.SigMs, pSeq.ExecMs, pSeq.SMTM, pSeq.TotalMs)

	pSerialSMT, _, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeBlockSTM, maxC, false, 0, pSeq.TotalMs, lowRoot)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pSerialSMT)
	fmt.Printf("| Parallel Sig + Block-STM (Serial SMT) | %d | %.2f | %.3f | %.2f | %.2f | %.2fx |\n",
		maxC, pSerialSMT.SigMs, pSerialSMT.ExecMs, pSerialSMT.SMTM, pSerialSMT.TotalMs, pSerialSMT.Speedup)

	// Hold Stage-1 SigVerify constant at pSerialSMT.SigMs to isolate the exact Stage-3 SMT ablation delta.
	pParSMT, _, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeBlockSTM, maxC, true, pSerialSMT.SigMs, pSeq.TotalMs, lowRoot)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pParSMT)
	fmt.Printf("| Parallel Sig + Block-STM + 8-Way Parallel SMT | %d | %.2f | %.3f | %.2f | %.2f | %.2fx |\n\n",
		maxC, pParSMT.SigMs, pParSMT.ExecMs, pParSMT.SMTM, pParSMT.TotalMs, pParSMT.Speedup)

	// Experiment 2B: 3-Way Architecture Comparison (Sequential vs Static DAG vs Dynamic Block-STM)
	fmt.Println("## Experiment 2B: 3-Way Execution Engine Comparison (Sequential vs Static DAG vs Dynamic Block-STM, 500 Txs)")
	fmt.Println("| Workload | Engine | Workers | Sig (ms) | Exec (ms) | SMT (ms) | Total (ms) | Speedup | DAG Waves (ILP) | RAW Aborts | Dirty | Match |")
	fmt.Println("|---|---|---:|---:|---:|---:|---:|---:|---|---:|---:|---|")

	var threeWay []PipelinePoint
	for idx, prof := range profiles {
		base, blk := lowBase, lowBlk
		if idx > 0 {
			base, blk, err = buildWorkloadBlock(int64(100+idx), 500, prof)
			if err != nil {
				return nil, nil, err
			}
		}

		seqPt, seqRoot, err := measurePipeline(base, blk, prof.name, exec.ModeSequential, 1, false, 0, 0, crypto.ZeroHash)
		if err != nil {
			return nil, nil, err
		}
		threeWay = append(threeWay, seqPt)
		fmt.Printf("| %s | Sequential | 1 | %.2f | %.3f | %.2f | %.2f | 1.00x | — | 0 | %d | PASS |\n",
			prof.name, seqPt.SigMs, seqPt.ExecMs, seqPt.SMTM, seqPt.TotalMs, seqPt.UniqueDirty)

		// Pre-measure Stage-1 SigVerify once per (workload, workers) so Static DAG vs Block-STM
		// comparisons isolate true Stage-2 execution differences without Stage-1 OS noise.
		sigByWorkers := make(map[int]float64)
		for _, w := range []int{2, 4, 8} {
			if w > maxC {
				continue
			}
			const sigIters = 15
			_ = exec.ParallelVerifySignatures(blk.Transactions[1:], w)
			ts := time.Now()
			for i := 0; i < sigIters; i++ {
				_ = exec.ParallelVerifySignatures(blk.Transactions[1:], w)
			}
			sigByWorkers[w] = float64(time.Since(ts).Microseconds()) / 1000.0 / float64(sigIters)
		}

		for _, mode := range []exec.ExecMode{exec.ModeStaticDAG, exec.ModeBlockSTM} {
			for _, w := range []int{2, 4, 8} {
				if w > maxC {
					continue
				}
				pt, _, err := measurePipeline(base, blk, prof.name, mode, w, true, sigByWorkers[w], seqPt.TotalMs, seqRoot)
				if err != nil {
					return nil, nil, err
				}
				threeWay = append(threeWay, pt)
				waveStr := "—"
				if mode == exec.ModeStaticDAG {
					waveStr = fmt.Sprintf("%d (%.1fx)", pt.DAGWaves, pt.DAGAvgILP)
				}
				matchStr := "PASS"
				if !pt.Match {
					matchStr = "FAIL"
				}
				fmt.Printf("| %s | %s | %d | %.2f | %.3f | %.2f | %.2f | %.2fx | %s | %d | %d | %s |\n",
					prof.name, mode, w, pt.SigMs, pt.ExecMs, pt.SMTM, pt.TotalMs, pt.Speedup, waveStr, pt.RAWAborts, pt.UniqueDirty, matchStr)
			}
		}
	}
	return amdahl, threeWay, nil
}

func benchSPVFootprint() SPVMetrics {
	fmt.Println("## Experiment 3: SPV Light Client Bandwidth & Bitmap-Compressed SMT Proof Footprint")
	const blocks = 20
	const txsPerBlock = 50

	alice, _ := crypto.GenerateKeyPair()
	bob, _ := crypto.GenerateKeyPair()
	smt := state.NewSMT()
	var fullBytes int
	var lastTxHashes []crypto.Hash

	for b := 1; b <= blocks; b++ {
		txs := make([]core.Transaction, 0, txsPerBlock+1)
		txs = append(txs, core.NewCoinbase(alice.Address(), uint32(b), core.BlockReward, 1735000000+uint32(b)))
		for t := 0; t < txsPerBlock; t++ {
			kp, _ := crypto.GenerateKeyPair()
			smt.Set(kp.Address(), state.AccountState{Balance: 1000, Nonce: 1})
			tx, _ := core.NewTransfer(alice, kp.Address(), 100, 5, uint64((b-1)*txsPerBlock+t), 1735000000+uint32(b))
			txs = append(txs, tx)
		}
		blk := core.Block{
			Header:       core.BlockHeader{Height: uint32(b), StateRoot: smt.Root()},
			Transactions: txs,
		}
		fullBytes += len(blk.MarshalBinary())
		lastTxHashes = blk.TxHashes()
	}

	headerBytes := blocks * core.HeaderSize
	mProof, _ := core.BuildMerkleProof(lastTxHashes, 10)
	_, sProofInc := smt.Prove(alice.Address())
	_, sProofNon := smt.Prove(bob.Address())

	m := SPVMetrics{
		Blocks:             blocks,
		TxsPerBlock:        txsPerBlock,
		Accounts:           smt.AccountCount(),
		FullChainBytes:     fullBytes,
		SPVHeaderBytes:     headerBytes,
		BandwidthSavedPct:  (1.0 - float64(headerBytes)/float64(fullBytes)) * 100.0,
		MerkleProofBytes:   len(mProof.MarshalBinary()),
		NaiveSMTProofBytes: 8192,
		CompactSMTIncBytes: len(sProofInc.MarshalBinary()),
		CompactSMTNonBytes: len(sProofNon.MarshalBinary()),
	}

	fmt.Println("| Metric | Size (Bytes) | Compression / Reduction |")
	fmt.Println("|---|---:|---|")
	fmt.Printf("| Full Chain (%d blocks x %d txs) | %d | Baseline (1.0x) |\n", blocks, txsPerBlock, m.FullChainBytes)
	fmt.Printf("| SPV Header Chain (%d x 116B) | %d | %.1fx smaller (%.2f%% bandwidth saved) |\n",
		blocks, m.SPVHeaderBytes, float64(m.FullChainBytes)/float64(m.SPVHeaderBytes), m.BandwidthSavedPct)
	fmt.Printf("| Merkle Inclusion Proof (%d txs/block) | %d | O(log2 N) siblings |\n", txsPerBlock+1, m.MerkleProofBytes)
	fmt.Printf("| Naive Uncompressed 256-level SMT Proof | %d | 256 x 32B siblings |\n", m.NaiveSMTProofBytes)
	fmt.Printf("| Bitmap-Compressed SMT Inclusion Proof (%d accts) | %d | %.1fx smaller than naive SMT |\n",
		m.Accounts, m.CompactSMTIncBytes, float64(m.NaiveSMTProofBytes)/float64(m.CompactSMTIncBytes))
	fmt.Printf("| Bitmap-Compressed SMT Non-Inclusion Proof | %d | %.1fx smaller than naive SMT |\n",
		m.CompactSMTNonBytes, float64(m.NaiveSMTProofBytes)/float64(m.CompactSMTNonBytes))
	return m
}

func measureMemAndTime(iters int, fn func()) (avgUs float64, avgBytes float64, avgAllocs uint64) {
	fn() // warmup
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	start := time.Now()
	for i := 0; i < iters; i++ {
		fn()
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&m1)
	avgUs = float64(elapsed.Microseconds()) / float64(iters)
	avgBytes = float64(m1.TotalAlloc-m0.TotalAlloc) / float64(iters)
	avgAllocs = (m1.Mallocs - m0.Mallocs) / uint64(iters)
	return
}

func benchHardwareFriendliness() HardwareMetrics {
	fmt.Println("## Experiment 4: Hardware-Friendliness Horizontal Ablation (Wire Decode, CoW SMT & Compact Blocks)")

	// Build a realistic 500-tx block.
	_, blk, _ := buildWorkloadBlock(777, 500, contentionProfile{name: "decode", totalAccounts: 1000, hotProb: 0})
	jsonRaw, _ := json.Marshal(blk)
	var gobBuf bytes.Buffer
	_ = gob.NewEncoder(&gobBuf).Encode(blk)
	gobRaw := gobBuf.Bytes()
	binRaw := blk.MarshalBinary()

	jsonUs, jsonB, jsonA := measureMemAndTime(20, func() {
		var out core.Block
		_ = json.Unmarshal(jsonRaw, &out)
	})
	gobUs, gobB, gobA := measureMemAndTime(50, func() {
		var out core.Block
		_ = gob.NewDecoder(bytes.NewReader(gobRaw)).Decode(&out)
	})
	binUs, binB, binA := measureMemAndTime(500, func() {
		_, _ = core.UnmarshalBlock(binRaw)
	})

	decodePts := []DecodeBenchPoint{
		{Codec: "JSON (Web/Tutorial)", WireBytes: len(jsonRaw), LatencyUs: jsonUs, AllocKB: jsonB / 1024.0, Allocs: jsonA},
		{Codec: "Go Gob (Jeiwan Baseline)", WireBytes: len(gobRaw), LatencyUs: gobUs, AllocKB: gobB / 1024.0, Allocs: gobA},
		{Codec: "Fixed-168B Binary (v3)", WireBytes: len(binRaw), LatencyUs: binUs, AllocKB: binB / 1024.0, Allocs: binA},
	}

	fmt.Println("### 4A: 500-Tx Block Deserialization (Zero-FSM Fixed Stride vs JSON & Go Gob)")
	fmt.Println("| Codec | Wire Size (B) | Latency (us) | Heap Alloc (KiB) | Allocs/Block | Speedup vs JSON |")
	fmt.Println("|---|---:|---:|---:|---:|---:|")
	for _, p := range decodePts {
		fmt.Printf("| %s | %d | %.1f | %.1f | %d | %.1fx |\n",
			p.Codec, p.WireBytes, p.LatencyUs, p.AllocKB, p.Allocs, jsonUs/p.LatencyUs)
	}

	// 4B: 10,000-Account World State Transition (10 dirty accounts/block): Full-Clone vs CoW Path-Copying
	const totalAccts = 10_000
	const dirtyCount = 10
	rng := rand.New(rand.NewSource(2026))
	addrs := make([]crypto.Address, totalAccts)
	initMap := make(map[crypto.Address]state.AccountState, totalAccts)
	for i := 0; i < totalAccts; i++ {
		for j := 0; j < 20; j++ {
			addrs[i][j] = byte(rng.Intn(256))
		}
		initMap[addrs[i]] = state.AccountState{Balance: uint64(i+1) * 100, Nonce: 1}
	}
	base10k := state.NewSMT().ApplyBatchCoW(initMap, runtime.NumCPU())
	dirty10 := make(map[crypto.Address]state.AccountState, dirtyCount)
	for i := 0; i < dirtyCount; i++ {
		dirty10[addrs[i]] = state.AccountState{Balance: 999999 + uint64(i), Nonce: 2}
	}

	fullUs, fullB, fullA := measureMemAndTime(10, func() {
		cp := base10k.CloneDeep()
		_ = cp.ApplyBatch(dirty10)
	})
	cowUs, cowB, cowA := measureMemAndTime(50, func() {
		_ = base10k.ApplyBatch(dirty10)
	})

	cow := CoWBenchMetrics{
		Accounts:        totalAccts,
		DirtyPerBlock:   dirtyCount,
		FullCloneUs:     fullUs,
		FullCloneKB:     fullB / 1024.0,
		FullCloneAllocs: fullA,
		CoWUs:           cowUs,
		CoWKB:           cowB / 1024.0,
		CoWAllocs:       cowA,
	}
	fmt.Println("\n### 4B: 10,000-Account World State Update (10 Dirty Accounts/Block: Full-Clone vs CoW SMT)")
	fmt.Println("| SMT Strategy | Latency (us) | Heap Alloc (KiB) | Allocs/Block | Speedup | Memory Ratio |")
	fmt.Println("|---|---:|---:|---:|---:|---:|")
	fmt.Printf("| Full-Tree Deep Clone + Update | %.1f | %.1f | %d | 1.0x | — |\n", cow.FullCloneUs, cow.FullCloneKB, cow.FullCloneAllocs)
	fmt.Printf("| Immutable CoW Path-Copying SMT | %.1f | %.1f | %d | %.1fx | %.1fx |\n",
		cow.CoWUs, cow.CoWKB, cow.CoWAllocs, cow.FullCloneUs/cow.CoWUs, cow.FullCloneKB/cow.CoWKB)

	// 4C: BIP-152 Compact Block Broadcast Bandwidth (500 transfers + 1 coinbase)
	cbBytes := len(p2p.BuildCompactBlock(blk).MarshalBinary())
	cmp := CompactBlockMetrics{
		TxCount:        len(blk.Transactions) - 1,
		FullBlockBytes: len(binRaw),
		CompactBytes:   cbBytes,
		SavedPct:       (1.0 - float64(cbBytes)/float64(len(binRaw))) * 100.0,
	}
	fmt.Println("\n### 4C: 500-Tx Block Broadcast Footprint (Full Binary Block vs BIP-152 Compact Block)")
	fmt.Println("| Broadcast Mode | Wire Size (Bytes) | Reduction |")
	fmt.Println("|---|---:|---|")
	fmt.Printf("| Full Binary Block (116B Hdr + 501 x 168B Tx) | %d | 1.0x |\n", cmp.FullBlockBytes)
	fmt.Printf("| BIP-152 Compact Block (116B Hdr + 168B CB + 500 x 6B SID) | %d | %.1fx smaller (%.2f%% bandwidth saved) |\n",
		cmp.CompactBytes, float64(cmp.FullBlockBytes)/float64(cmp.CompactBytes), cmp.SavedPct)

	return HardwareMetrics{Decode: decodePts, CoWSMT: cow, Compact: cmp}
}
