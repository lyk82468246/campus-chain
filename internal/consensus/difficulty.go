package consensus

import (
	"math/big"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
)

const (
	// DefaultGenesisBits (~12 leading zero bits, ~4096 expected hashes per block).
	DefaultGenesisBits uint32 = 0x1f0fffff
	// MaxTargetBits is the easiest allowed difficulty target (~9 leading zero bits).
	MaxTargetBits uint32 = 0x1f7fffff
	// DefaultTargetBlockTime is the desired spacing between blocks (seconds) for LWMA.
	DefaultTargetBlockTime uint32 = 2
	// LWMAWindow is the number of recent intervals used by LWMA-1 difficulty adjustment.
	LWMAWindow = 10
)

var (
	oneLsh256 = new(big.Int).Lsh(big.NewInt(1), 256)
	bigOne    = big.NewInt(1)
	maxTarget = CompactToTarget(MaxTargetBits)
)

// Params controls difficulty adjustment behavior.
type Params struct {
	GenesisBits     uint32
	TargetBlockTime uint32
	LWMAWindow      int
	FixedDifficulty bool // if true, always require GenesisBits (useful for deterministic tests)
}

func DefaultParams() Params {
	return Params{
		GenesisBits:     DefaultGenesisBits,
		TargetBlockTime: DefaultTargetBlockTime,
		LWMAWindow:      LWMAWindow,
	}
}

// CompactToTarget decodes Bitcoin-style compact target representation (nBits).
func CompactToTarget(bits uint32) *big.Int {
	exp := bits >> 24
	mant := bits & 0x007fffff
	if bits&0x00800000 != 0 {
		return big.NewInt(0)
	}
	target := big.NewInt(int64(mant))
	if exp <= 3 {
		target.Rsh(target, uint(8*(3-exp)))
	} else {
		target.Lsh(target, uint(8*(exp-3)))
	}
	return target
}

// TargetToCompact encodes a 256-bit target into Bitcoin-style nBits.
func TargetToCompact(target *big.Int) uint32 {
	if target.Sign() <= 0 {
		return 0
	}
	raw := target.Bytes()
	size := uint32(len(raw))
	var compact uint32
	if size <= 3 {
		for _, b := range raw {
			compact = (compact << 8) | uint32(b)
		}
		compact <<= 8 * (3 - size)
	} else {
		compact = uint32(raw[0])<<16 | uint32(raw[1])<<8 | uint32(raw[2])
	}
	if compact&0x00800000 != 0 {
		compact >>= 8
		size++
	}
	return (size << 24) | (compact & 0x007fffff)
}

// TargetBytes32 converts compact nBits into a 32-byte big-endian threshold
// for zero-allocation comparison inside the PoW inner loop.
func TargetBytes32(bits uint32) ([32]byte, bool) {
	var out [32]byte
	t := CompactToTarget(bits)
	if t.Sign() <= 0 || t.Cmp(maxTarget) > 0 {
		return out, false
	}
	raw := t.Bytes()
	if len(raw) > 32 {
		return out, false
	}
	copy(out[32-len(raw):], raw)
	return out, true
}

// CheckProofOfWork validates that hash <= target(bits) and bits is within valid bounds.
func CheckProofOfWork(hash crypto.Hash, bits uint32) bool {
	targetBytes, ok := TargetBytes32(bits)
	if !ok {
		return false
	}
	return hashLETarget(hash, targetBytes)
}

// BlockWork computes the expected number of hashes required to satisfy bits:
//   work = floor(2^256 / (target + 1))
// Fork choice selects the chain with highest cumulative BlockWork (heaviest chain).
func BlockWork(bits uint32) *big.Int {
	t := CompactToTarget(bits)
	if t.Sign() <= 0 {
		return big.NewInt(0)
	}
	denom := new(big.Int).Add(t, bigOne)
	return new(big.Int).Div(oneLsh256, denom)
}

// NextRequiredBits computes the next block's compact difficulty target using Zawy's LWMA-1
// (Linearly Weighted Moving Average), giving more weight to recent solve times and clamping
// each adjustment to [0.5x, 2x] to prevent abrupt difficulty oscillation.
func NextRequiredBits(headers []core.BlockHeader, params Params) uint32 {
	if params.FixedDifficulty || len(headers) < 2 {
		if params.GenesisBits != 0 {
			return params.GenesisBits
		}
		return DefaultGenesisBits
	}
	win := params.LWMAWindow
	if win <= 0 {
		win = LWMAWindow
	}
	targetTime := int64(params.TargetBlockTime)
	if targetTime <= 0 {
		targetTime = int64(DefaultTargetBlockTime)
	}

	n := len(headers) - 1
	if n > win {
		n = win
	}
	start := len(headers) - 1 - n

	var weightedSum int64
	avgTarget := big.NewInt(0)
	maxSolveTime := 6 * targetTime

	for i := 1; i <= n; i++ {
		prevTS := int64(headers[start+i-1].Timestamp)
		currTS := int64(headers[start+i].Timestamp)
		st := currTS - prevTS
		if st < 1 {
			st = 1
		}
		if st > maxSolveTime {
			st = maxSolveTime
		}
		weightedSum += int64(i) * st
		avgTarget.Add(avgTarget, CompactToTarget(headers[start+i].Bits))
	}
	avgTarget.Div(avgTarget, big.NewInt(int64(n)))

	// Denominator K = N * (N + 1) / 2 * T
	denom := int64(n) * int64(n+1) / 2 * targetTime
	// Clamp adjustment factor to [0.5x, 2.0x] per block.
	if weightedSum < denom/2 {
		weightedSum = denom / 2
	}
	if weightedSum > denom*2 {
		weightedSum = denom * 2
	}

	nextTarget := new(big.Int).Mul(avgTarget, big.NewInt(weightedSum))
	nextTarget.Div(nextTarget, big.NewInt(denom))
	if nextTarget.Cmp(maxTarget) > 0 {
		nextTarget = new(big.Int).Set(maxTarget)
	}
	if nextTarget.Sign() <= 0 {
		nextTarget = big.NewInt(1)
	}
	return TargetToCompact(nextTarget)
}
