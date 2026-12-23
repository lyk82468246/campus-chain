package consensus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
)

// paddedCounter occupies a full 64-byte CPU cache line to eliminate L1 false sharing
// between concurrent SPMD mining workers.
type paddedCounter struct {
	hashes uint64
	_      [56]byte
}

// MineStats reports quantitative Proof-of-Work metrics for observability and benchmarks.
type MineStats struct {
	Nonce   uint32        `json:"nonce"`
	Hash    crypto.Hash   `json:"hash"`
	Hashes  uint64        `json:"hashes"`
	Workers int           `json:"workers"`
	Elapsed time.Duration `json:"elapsed_ns"`
}

// hashLETarget performs a zero-allocation big-endian 256-bit comparison: hash <= target.
func hashLETarget(hash crypto.Hash, target [32]byte) bool {
	for i := 0; i < 32; i += 8 {
		hv := binary.BigEndian.Uint64(hash[i : i+8])
		tv := binary.BigEndian.Uint64(target[i : i+8])
		if hv < tv {
			return true
		}
		if hv > tv {
			return false
		}
	}
	return true
}

// MineMidstateSPMD searches the 32-bit nonce space using:
//   1. SHA-256 Midstate precomputation over the static 64-byte Chunk 0 of the 116-byte header
//   2. Zero-allocation goroutine-local hashers & 256-bit big-endian target comparison
//   3. Multi-core SPMD interleaved nonce partitioning with 64-byte cache-line padded counters
func MineMidstateSPMD(ctx context.Context, header *core.BlockHeader, workers int) (MineStats, error) {
	targetBytes, ok := TargetBytes32(header.Bits)
	if !ok {
		return MineStats{}, errors.New("invalid difficulty bits")
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
	}

	c0, tailTemplate := header.SplitChunks()
	midstate := crypto.NewMidstate(c0)

	start := time.Now()
	var (
		found        uint32
		winningNonce uint32
		winningHash  crypto.Hash
		winMu        sync.Mutex
		wg           sync.WaitGroup
	)
	counters := make([]paddedCounter, workers)
	stride := uint64(workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			mh := crypto.NewMidstateHasher(midstate)
			localTail := tailTemplate
			var localCount uint64

			for n := uint64(workerID); n <= math.MaxUint32; n += stride {
				if localCount&1023 == 0 {
					if atomic.LoadUint32(&found) != 0 || ctx.Err() != nil {
						break
					}
				}
				binary.LittleEndian.PutUint32(localTail[48:52], uint32(n))
				h := mh.DoubleHashTail(localTail[:])
				localCount++
				if hashLETarget(h, targetBytes) {
					if atomic.CompareAndSwapUint32(&found, 0, 1) {
						winMu.Lock()
						winningNonce = uint32(n)
						winningHash = h
						winMu.Unlock()
					}
					break
				}
			}
			counters[workerID].hashes = localCount
		}(w)
	}

	wg.Wait()
	elapsed := time.Since(start)

	var totalHashes uint64
	for i := range counters {
		totalHashes += counters[i].hashes
	}
	if atomic.LoadUint32(&found) == 0 {
		if ctx.Err() != nil {
			return MineStats{Hashes: totalHashes, Workers: workers, Elapsed: elapsed}, ctx.Err()
		}
		return MineStats{Hashes: totalHashes, Workers: workers, Elapsed: elapsed}, errors.New("nonce space exhausted")
	}

	header.Nonce = winningNonce
	return MineStats{
		Nonce:   winningNonce,
		Hash:    winningHash,
		Hashes:  totalHashes,
		Workers: workers,
		Elapsed: elapsed,
	}, nil
}

// --- Ablation Baseline Helpers (used by benchmarks to quantify Midstate & Binary encoding gains) ---

// HashHeaderJSON is the naive JSON-serialization baseline (allocates + encodes ~260 bytes per nonce).
func HashHeaderJSON(h core.BlockHeader) crypto.Hash {
	raw, _ := json.Marshal(h)
	return crypto.DoubleSHA256(raw)
}

// HashHeaderBinary hashes the 116-byte canonical binary header without Midstate caching.
func HashHeaderBinary(h core.BlockHeader) crypto.Hash {
	raw := h.EncodeBytes()
	return crypto.DoubleSHA256(raw[:])
}
