package core

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

const (
	ProtocolVersion uint16 = 3
	NetworkMagic    uint16 = 0xCC03

	// HeaderSize is strictly 116 bytes (<= 119 bytes), so SHA-256 padding (9 bytes)
	// fits in EXACTLY TWO 64-byte SHA-256 compression chunks.
	// Bytes 0..63 are invariant across nonce sweeps and precomputed into a Midstate.
	HeaderSize     = 116
	HeaderChunk0Sz = 64
	HeaderTailSz   = HeaderSize - HeaderChunk0Sz // 52 bytes
)

// BlockHeader is a fixed-width, cache-friendly canonical binary header.
//
// Byte layout (Little-Endian):
//   [0..1]     Version    (uint16)  \
//   [2..3]     Network    (uint16)   |
//   [4..7]     Height     (uint32)   |-> Chunk 0 (64 bytes, static Midstate)
//   [8..39]    PrevHash   (32B)      |
//   [40..63]   MerkleRoot[0:24]     /
//   [64..71]   MerkleRoot[24:32]    \
//   [72..103]  StateRoot  (32B)      |-> Chunk 1 (52 bytes + 12B SHA-256 pad = 64B)
//   [104..107] Timestamp  (uint32)   |
//   [108..111] Bits       (uint32)   |
//   [112..115] Nonce      (uint32)  /
type BlockHeader struct {
	Version    uint16      `json:"version"`
	Network    uint16      `json:"network"`
	Height     uint32      `json:"height"`
	PrevHash   crypto.Hash `json:"prev_hash"`
	MerkleRoot crypto.Hash `json:"merkle_root"`
	StateRoot  crypto.Hash `json:"state_root"`
	Timestamp  uint32      `json:"timestamp"`
	Bits       uint32      `json:"bits"`
	Nonce      uint32      `json:"nonce"`
}

func (h BlockHeader) EncodeBytes() [HeaderSize]byte {
	var b [HeaderSize]byte
	binary.LittleEndian.PutUint16(b[0:2], h.Version)
	binary.LittleEndian.PutUint16(b[2:4], h.Network)
	binary.LittleEndian.PutUint32(b[4:8], h.Height)
	copy(b[8:40], h.PrevHash[:])
	copy(b[40:72], h.MerkleRoot[:])
	copy(b[72:104], h.StateRoot[:])
	binary.LittleEndian.PutUint32(b[104:108], h.Timestamp)
	binary.LittleEndian.PutUint32(b[108:112], h.Bits)
	binary.LittleEndian.PutUint32(b[112:116], h.Nonce)
	return b
}

func DecodeHeader(b []byte) (BlockHeader, error) {
	if len(b) < HeaderSize {
		return BlockHeader{}, errors.New("header buffer too short")
	}
	var h BlockHeader
	h.Version = binary.LittleEndian.Uint16(b[0:2])
	h.Network = binary.LittleEndian.Uint16(b[2:4])
	h.Height = binary.LittleEndian.Uint32(b[4:8])
	copy(h.PrevHash[:], b[8:40])
	copy(h.MerkleRoot[:], b[40:72])
	copy(h.StateRoot[:], b[72:104])
	h.Timestamp = binary.LittleEndian.Uint32(b[104:108])
	h.Bits = binary.LittleEndian.Uint32(b[108:112])
	h.Nonce = binary.LittleEndian.Uint32(b[112:116])
	return h, nil
}

func (h BlockHeader) Hash() crypto.Hash {
	raw := h.EncodeBytes()
	return crypto.DoubleSHA256(raw[:])
}

// SplitChunks partitions the canonical header into the static 64-byte Midstate chunk
// and the 52-byte dynamic tail (where Nonce occupies tail[48:52]).
func (h BlockHeader) SplitChunks() ([HeaderChunk0Sz]byte, [HeaderTailSz]byte) {
	raw := h.EncodeBytes()
	var c0 [HeaderChunk0Sz]byte
	var tail [HeaderTailSz]byte
	copy(c0[:], raw[:HeaderChunk0Sz])
	copy(tail[:], raw[HeaderChunk0Sz:])
	return c0, tail
}
