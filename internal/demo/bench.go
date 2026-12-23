package demo

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/exec"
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

type BenchReport struct {
	CPU      string          `json:"cpu"`
	GoVer    string          `json:"go_version"`
	PoW      []PoWPoint      `json:"pow"`
	Amdahl   []PipelinePoint `json:"amdahl_smt_ablation"`
	ThreeWay []PipelinePoint `json:"three_way_exec"`
	SPV      SPVMetrics      `json:"spv"`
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

func measurePipeline(base *state.SMT, blk core.Block, workload string, mode exec.ExecMode, workers int, parSMT bool, seqMs float64, seqRoot crypto.Hash) (PipelinePoint, crypto.Hash, error) {
	// 1 warmup + 5 measured runs, taking median by total latency to filter OS scheduler jitter.
	if _, _, err := exec.ExecuteBlockWithOptions(base, blk, mode, workers, parSMT); err != nil {
		return PipelinePoint{}, crypto.ZeroHash, err
	}
	const runs = 5
	samples := make([]exec.PipelineMetrics, 0, runs)
	for r := 0; r < runs; r++ {
		_, m, err := exec.ExecuteBlockWithOptions(base, blk, mode, workers, parSMT)
		if err != nil {
			return PipelinePoint{}, crypto.ZeroHash, err
		}
		samples = append(samples, m)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].Total < samples[j].Total })
	med := samples[runs/2]

	totMs := float64(med.Total.Microseconds()) / 1000.0
	if seqMs == 0 {
		seqMs = totMs
		seqRoot = med.StateRoot
	}
	return PipelinePoint{
		Workload:    workload,
		Mode:        string(mode),
		ParallelSMT: parSMT,
		Workers:     workers,
		SigMs:       float64(med.SigVerify.Microseconds()) / 1000.0,
		ExecMs:      float64(med.Execution.Microseconds()) / 1000.0,
		SMTM:        float64(med.SMTCommit.Microseconds()) / 1000.0,
		TotalMs:     totMs,
		Speedup:     seqMs / totMs,
		RAWAborts:   med.RAWAborts,
		DAGWaves:    med.DAGWaves,
		DAGAvgILP:   med.DAGAvgILP,
		Match:       med.StateRoot == seqRoot,
	}, med.StateRoot, nil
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
	pSeq, lowRoot, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeSequential, 1, false, 0, crypto.ZeroHash)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pSeq)
	fmt.Printf("| Sequential Baseline (Serial SMT) | 1 | %.2f | %.2f | %.2f | %.2f | 1.00x |\n", pSeq.SigMs, pSeq.ExecMs, pSeq.SMTM, pSeq.TotalMs)

	pSerialSMT, _, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeBlockSTM, maxC, false, pSeq.TotalMs, lowRoot)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pSerialSMT)
	fmt.Printf("| Parallel Sig + Block-STM (Serial SMT) | %d | %.2f | %.2f | %.2f | %.2f | %.2fx |\n",
		maxC, pSerialSMT.SigMs, pSerialSMT.ExecMs, pSerialSMT.SMTM, pSerialSMT.TotalMs, pSerialSMT.Speedup)

	pParSMT, _, err := measurePipeline(lowBase, lowBlk, profiles[0].name, exec.ModeBlockSTM, maxC, true, pSeq.TotalMs, lowRoot)
	if err != nil {
		return nil, nil, err
	}
	amdahl = append(amdahl, pParSMT)
	fmt.Printf("| Parallel Sig + Block-STM + 8-Way Parallel SMT | %d | %.2f | %.2f | %.2f | %.2f | %.2fx |\n\n",
		maxC, pParSMT.SigMs, pParSMT.ExecMs, pParSMT.SMTM, pParSMT.TotalMs, pParSMT.Speedup)

	// Experiment 2B: 3-Way Architecture Comparison (Sequential vs Static DAG vs Dynamic Block-STM)
	fmt.Println("## Experiment 2B: 3-Way Execution Engine Comparison (Sequential vs Static DAG vs Dynamic Block-STM, 500 Txs)")
	fmt.Println("| Workload | Engine | Workers | Sig (ms) | Exec (ms) | SMT (ms) | Total (ms) | Speedup | DAG Waves (ILP) | RAW Aborts | Match |")
	fmt.Println("|---|---|---:|---:|---:|---:|---:|---:|---|---:|---|")

	var threeWay []PipelinePoint
	for idx, prof := range profiles {
		base, blk := lowBase, lowBlk
		if idx > 0 {
			base, blk, err = buildWorkloadBlock(int64(100+idx), 500, prof)
			if err != nil {
				return nil, nil, err
			}
		}

		seqPt, seqRoot, err := measurePipeline(base, blk, prof.name, exec.ModeSequential, 1, false, 0, crypto.ZeroHash)
		if err != nil {
			return nil, nil, err
		}
		threeWay = append(threeWay, seqPt)
		fmt.Printf("| %s | Sequential | 1 | %.2f | %.2f | %.2f | %.2f | 1.00x | — | 0 | PASS |\n",
			prof.name, seqPt.SigMs, seqPt.ExecMs, seqPt.SMTM, seqPt.TotalMs)

		for _, mode := range []exec.ExecMode{exec.ModeStaticDAG, exec.ModeBlockSTM} {
			for _, w := range []int{2, 4, 8} {
				if w > maxC {
					continue
				}
				pt, _, err := measurePipeline(base, blk, prof.name, mode, w, true, seqPt.TotalMs, seqRoot)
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
				fmt.Printf("| %s | %s | %d | %.2f | %.2f | %.2f | %.2f | %.2fx | %s | %d | %s |\n",
					prof.name, mode, w, pt.SigMs, pt.ExecMs, pt.SMTM, pt.TotalMs, pt.Speedup, waveStr, pt.RAWAborts, matchStr)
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
