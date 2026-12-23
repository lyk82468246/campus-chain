package core

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

const GenesisTimestamp uint32 = 1735000000

// Block combines a 116-byte canonical header with its ordered transaction list.
type Block struct {
	Header       BlockHeader   `json:"header"`
	Transactions []Transaction `json:"transactions"`
}

func (b Block) Hash() crypto.Hash {
	return b.Header.Hash()
}

func (b Block) TxHashes() []crypto.Hash {
	hashes := make([]crypto.Hash, len(b.Transactions))
	for i, tx := range b.Transactions {
		hashes[i] = tx.Hash()
	}
	return hashes
}

func GenesisBlock(genesisBits uint32, emptyStateRoot crypto.Hash) Block {
	return Block{
		Header: BlockHeader{
			Version:    ProtocolVersion,
			Network:    NetworkMagic,
			Height:     0,
			PrevHash:   crypto.ZeroHash,
			MerkleRoot: crypto.ZeroHash,
			StateRoot:  emptyStateRoot,
			Timestamp:  GenesisTimestamp,
			Bits:       genesisBits,
			Nonce:      0,
		},
		Transactions: nil,
	}
}

// MarshalBinary encodes the block in a single contiguous allocation:
//   [116B Header][4B TxCount][TxCount * 168B Fixed Transactions]
// Enables O(1) stride indexing (offset = 120 + i*168) with zero per-tx allocations.
func (b Block) MarshalBinary() []byte {
	hdr := b.Header.EncodeBytes()
	out := make([]byte, HeaderSize+4+len(b.Transactions)*TxSize)
	copy(out[:HeaderSize], hdr[:])
	binary.LittleEndian.PutUint32(out[HeaderSize:HeaderSize+4], uint32(len(b.Transactions)))
	off := HeaderSize + 4
	for i := range b.Transactions {
		b.Transactions[i].EncodeInto(out[off : off+TxSize])
		off += TxSize
	}
	return out
}

// UnmarshalBlock decodes a full block with a single slice allocation (zero per-tx heap allocs).
func UnmarshalBlock(data []byte) (Block, error) {
	if len(data) < HeaderSize+4 {
		return Block{}, errors.New("block buffer too short")
	}
	hdr, err := DecodeHeader(data[:HeaderSize])
	if err != nil {
		return Block{}, err
	}
	txCount := int(binary.LittleEndian.Uint32(data[HeaderSize : HeaderSize+4]))
	if txCount > MaxBlockTxs+1 {
		return Block{}, errors.New("block exceeds max transaction count")
	}
	expectedLen := HeaderSize + 4 + txCount*TxSize
	if len(data) != expectedLen {
		return Block{}, errors.New("block byte length mismatch for fixed 168B transactions")
	}
	txs := make([]Transaction, txCount)
	off := HeaderSize + 4
	for i := 0; i < txCount; i++ {
		tx, _, err := UnmarshalTransaction(data[off : off+TxSize])
		if err != nil {
			return Block{}, err
		}
		txs[i] = tx
		off += TxSize
	}
	return Block{Header: hdr, Transactions: txs}, nil
}
