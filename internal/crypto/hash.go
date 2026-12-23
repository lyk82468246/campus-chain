package crypto

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"errors"
	"hash"
)

// Domain separation tags prevent second-preimage attacks across distinct hash structures.
const (
	DomainTxLeaf     byte = 0x00
	DomainMerkleNode byte = 0x01
	DomainSMTNode    byte = 0x03
	DomainSMTLeaf    byte = 0x04
)

// Hash is a fixed 32-byte SHA-256 digest.
type Hash [32]byte

var ZeroHash Hash

func (h Hash) IsZero() bool { return h == ZeroHash }

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

func (h Hash) Short() string { return hex.EncodeToString(h[:6]) }

func (h Hash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

func (h *Hash) UnmarshalText(text []byte) error {
	parsed, err := HashFromHex(string(text))
	if err != nil {
		return err
	}
	*h = parsed
	return nil
}

func HashFromHex(s string) (Hash, error) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return ZeroHash, errors.New("invalid 32-byte hex hash")
	}
	var h Hash
	copy(h[:], raw)
	return h, nil
}

func SHA256(data []byte) Hash {
	return sha256.Sum256(data)
}

func DoubleSHA256(data []byte) Hash {
	first := sha256.Sum256(data)
	return sha256.Sum256(first[:])
}

// HashDomain computes SHA256(domain || parts...) with zero intermediate slice concatenation.
func HashDomain(domain byte, parts ...[]byte) Hash {
	h := sha256.New()
	var tag [1]byte
	tag[0] = domain
	h.Write(tag[:])
	for _, p := range parts {
		h.Write(p)
	}
	var out Hash
	h.Sum(out[:0])
	return out
}

// Midstate holds the precomputed SHA-256 internal state after compressing
// the first 64-byte static chunk of a 116-byte canonical BlockHeader.
type Midstate struct {
	raw []byte
}

// NewMidstate runs SHA-256 compression once over chunk0 (bytes 0..63).
func NewMidstate(chunk0 [64]byte) Midstate {
	h := sha256.New()
	h.Write(chunk0[:])
	state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		panic(err)
	}
	return Midstate{raw: state}
}

// MidstateHasher is a goroutine-local, zero-allocation SHA-256d engine
// reusing a precomputed 64-byte chunk0 midstate across nonce iterations.
type MidstateHasher struct {
	state []byte
	h     hash.Hash
	unm   encoding.BinaryUnmarshaler
	buf   [32]byte
}

func NewMidstateHasher(m Midstate) *MidstateHasher {
	h := sha256.New()
	return &MidstateHasher{
		state: m.raw,
		h:     h,
		unm:   h.(encoding.BinaryUnmarshaler),
	}
}

// DoubleHashTail finishes SHA256(SHA256(chunk0 || tail)) without re-hashing chunk0.
func (m *MidstateHasher) DoubleHashTail(tail []byte) Hash {
	_ = m.unm.UnmarshalBinary(m.state)
	_, _ = m.h.Write(tail)
	m.h.Sum(m.buf[:0])
	return sha256.Sum256(m.buf[:])
}
