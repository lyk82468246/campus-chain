package consensus

import (
	"context"
	"math/big"
	"testing"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
)

func TestCompactTargetAndChainwork(t *testing.T) {
	bits := DefaultGenesisBits
	target := CompactToTarget(bits)
	roundTrip := TargetToCompact(target)
	if roundTrip != bits {
		t.Fatalf("compact round-trip mismatch: %08x != %08x", roundTrip, bits)
	}

	// Harder target (smaller target) must have strictly greater BlockWork.
	hardBits := uint32(0x1f03ffff) // 4x harder than 0x1f0fffff
	easyWork := BlockWork(bits)
	hardWork := BlockWork(hardBits)
	if hardWork.Cmp(easyWork) <= 0 {
		t.Fatalf("expected hardWork %s > easyWork %s", hardWork, easyWork)
	}
	// 2 hard blocks (~8x easy) must outweigh 4 easy blocks (~4x easy).
	twoHard := new(big.Int).Mul(hardWork, big.NewInt(2))
	fourEasy := new(big.Int).Mul(easyWork, big.NewInt(4))
	if twoHard.Cmp(fourEasy) <= 0 {
		t.Fatalf("expected 2 hard blocks (%s) > 4 easy blocks (%s)", twoHard, fourEasy)
	}
}

func TestLWMADifficultyRespondsToSolveTime(t *testing.T) {
	params := DefaultParams()
	params.TargetBlockTime = 10

	// Fast blocks (1s each vs 10s target) -> target must shrink (harder).
	fast := make([]core.BlockHeader, 12)
	for i := range fast {
		fast[i] = core.BlockHeader{Height: uint32(i), Timestamp: 1735000000 + uint32(i), Bits: DefaultGenesisBits}
	}
	harderBits := NextRequiredBits(fast, params)
	if CompactToTarget(harderBits).Cmp(CompactToTarget(DefaultGenesisBits)) >= 0 {
		t.Fatalf("expected LWMA to tighten difficulty on fast blocks: %08x vs %08x", harderBits, DefaultGenesisBits)
	}

	// Slow blocks (40s each vs 10s target) -> target must expand (easier).
	slow := make([]core.BlockHeader, 12)
	for i := range slow {
		slow[i] = core.BlockHeader{Height: uint32(i), Timestamp: 1735000000 + uint32(i*40), Bits: DefaultGenesisBits}
	}
	easierBits := NextRequiredBits(slow, params)
	if CompactToTarget(easierBits).Cmp(CompactToTarget(DefaultGenesisBits)) <= 0 {
		t.Fatalf("expected LWMA to relax difficulty on slow blocks: %08x vs %08x", easierBits, DefaultGenesisBits)
	}
}

func TestMineMidstateSPMDProducesValidPoW(t *testing.T) {
	h := core.BlockHeader{
		Version:    core.ProtocolVersion,
		Network:    core.NetworkMagic,
		Height:     1,
		PrevHash:   crypto.SHA256([]byte("genesis")),
		MerkleRoot: crypto.SHA256([]byte("merkle")),
		StateRoot:  crypto.SHA256([]byte("state")),
		Timestamp:  1735000002,
		Bits:       DefaultGenesisBits,
	}
	stats, err := MineMidstateSPMD(context.Background(), &h, 4)
	if err != nil {
		t.Fatalf("mining failed: %v", err)
	}
	if stats.Hash != h.Hash() {
		t.Fatal("mined hash does not match full header hash")
	}
	if !CheckProofOfWork(h.Hash(), h.Bits) {
		t.Fatal("mined header failed CheckProofOfWork")
	}
}

func BenchmarkHeaderHashJSON(b *testing.B) {
	h := core.BlockHeader{Version: core.ProtocolVersion, Network: core.NetworkMagic, Height: 1, Bits: DefaultGenesisBits}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h.Nonce = uint32(i)
		_ = HashHeaderJSON(h)
	}
}

func BenchmarkHeaderHashBinaryNoMidstate(b *testing.B) {
	h := core.BlockHeader{Version: core.ProtocolVersion, Network: core.NetworkMagic, Height: 1, Bits: DefaultGenesisBits}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h.Nonce = uint32(i)
		_ = HashHeaderBinary(h)
	}
}

func BenchmarkHeaderHashBinaryMidstate(b *testing.B) {
	h := core.BlockHeader{Version: core.ProtocolVersion, Network: core.NetworkMagic, Height: 1, Bits: DefaultGenesisBits}
	c0, tail := h.SplitChunks()
	mh := crypto.NewMidstateHasher(crypto.NewMidstate(c0))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tail[48] = byte(i)
		tail[49] = byte(i >> 8)
		tail[50] = byte(i >> 16)
		tail[51] = byte(i >> 24)
		_ = mh.DoubleHashTail(tail[:])
	}
}
