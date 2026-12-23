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

func (b Block) MarshalBinary() []byte {
	hdr := b.Header.EncodeBytes()
	size := HeaderSize + 4
	encodedTxs := make([][]byte, len(b.Transactions))
	for i, tx := range b.Transactions {
		raw := tx.MarshalBinary()
		encodedTxs[i] = raw
		size += len(raw)
	}
	out := make([]byte, size)
	copy(out[:HeaderSize], hdr[:])
	binary.LittleEndian.PutUint32(out[HeaderSize:HeaderSize+4], uint32(len(b.Transactions)))
	off := HeaderSize + 4
	for _, raw := range encodedTxs {
		copy(out[off:], raw)
		off += len(raw)
	}
	return out
}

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
	off := HeaderSize + 4
	txs := make([]Transaction, 0, txCount)
	for i := 0; i < txCount; i++ {
		tx, n, err := UnmarshalTransaction(data[off:])
		if err != nil {
			return Block{}, err
		}
		txs = append(txs, tx)
		off += n
	}
	if off != len(data) {
		return Block{}, errors.New("trailing bytes in block")
	}
	return Block{Header: hdr, Transactions: txs}, nil
}
