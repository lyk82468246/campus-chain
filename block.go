package main

import (
	"context"
	"encoding/hex"
	"errors"
	"math"
	"strings"
)

const Difficulty int64 = 3

type BlockHeader struct {
	Version      int64  `json:"version"`
	Network      string `json:"network"`
	Height       int64  `json:"height"`
	PreviousHash string `json:"previous_hash"`
	MerkleRoot   string `json:"merkle_root"`
	Timestamp    int64  `json:"timestamp"`
	Difficulty   int64  `json:"difficulty"`
	Nonce        int64  `json:"nonce"`
	Hash         string `json:"hash"`
}
type Block struct {
	Header       BlockHeader   `json:"header"`
	Transactions []Transaction `json:"transactions"`
}

func (h *BlockHeader) UnmarshalJSON(data []byte) error {
	if err := required(data, "version", "network", "height", "previous_hash", "merkle_root", "timestamp", "difficulty", "nonce", "hash"); err != nil {
		return err
	}
	type plain BlockHeader
	return decode(data, (*plain)(h))
}
func (b *Block) UnmarshalJSON(data []byte) error {
	if err := required(data, "header", "transactions"); err != nil {
		return err
	}
	type plain Block
	return decode(data, (*plain)(b))
}

// Hash commits to the header, excluding its own Hash field; the Merkle root commits to ordered transactions.
func (h BlockHeader) CalculateHash() string {
	return hashValue(struct {
		Version      int64  `json:"version"`
		Network      string `json:"network"`
		Height       int64  `json:"height"`
		PreviousHash string `json:"previous_hash"`
		MerkleRoot   string `json:"merkle_root"`
		Timestamp    int64  `json:"timestamp"`
		Difficulty   int64  `json:"difficulty"`
		Nonce        int64  `json:"nonce"`
	}{h.Version, h.Network, h.Height, h.PreviousHash, h.MerkleRoot, h.Timestamp, h.Difficulty, h.Nonce})
}

// Leaves are SHA256(transaction preimage). Odd levels duplicate the last hash.
// Parents hash the concatenation of two raw 32-byte digests, not their hexadecimal text.
func CalculateMerkleRoot(transactions []Transaction) string {
	if len(transactions) == 0 {
		return hashBytes(nil)
	}
	level := make([]string, len(transactions))
	for i, tx := range transactions {
		level[i] = tx.CalculateHash()
	}
	for len(level) > 1 {
		next := []string{}
		for i := 0; i < len(level); i += 2 {
			j := i + 1
			if j == len(level) {
				j = i
			}
			left, _ := hex.DecodeString(level[i])
			right, _ := hex.DecodeString(level[j])
			next = append(next, hashBytes(append(left, right...)))
		}
		level = next
	}
	return level[0]
}
func NewGenesisBlock() Block {
	h := BlockHeader{Version: ProtocolVersion, Network: NetworkID, PreviousHash: strings.Repeat("0", 64), MerkleRoot: CalculateMerkleRoot(nil), Difficulty: Difficulty}
	h.Hash = h.CalculateHash()
	return Block{Header: h, Transactions: []Transaction{}}
}
func NewBlock(previous Block, miner string, transfers []Transaction, timestamp int64) Block {
	if timestamp < previous.Header.Timestamp {
		timestamp = previous.Header.Timestamp
	}
	for _, tx := range transfers {
		if tx.Timestamp > timestamp {
			timestamp = tx.Timestamp
		}
	}
	transactions := append([]Transaction{coinbase(miner, previous.Header.Height+1, timestamp)}, transfers...)
	h := BlockHeader{Version: ProtocolVersion, Network: NetworkID, Height: previous.Header.Height + 1, PreviousHash: previous.Header.Hash,
		MerkleRoot: CalculateMerkleRoot(transactions), Timestamp: timestamp, Difficulty: Difficulty}
	return Block{Header: h, Transactions: transactions}
}
func CheckProofOfWork(header BlockHeader) bool {
	return header.Hash == header.CalculateHash() && strings.HasPrefix(header.Hash, strings.Repeat("0", int(Difficulty)))
}
func mineBlock(block *Block) error {
	return mineBlockContext(context.Background(), block)
}
func mineBlockContext(ctx context.Context, block *Block) error {
	return searchProof(ctx, block, int(Difficulty))
}
func searchProof(ctx context.Context, block *Block, zeros int) error {
	if zeros < 1 || zeros > 64 {
		return errors.New("invalid proof target")
	}
	prefix := strings.Repeat("0", zeros)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		block.Header.Hash = block.Header.CalculateHash()
		if strings.HasPrefix(block.Header.Hash, prefix) {
			return nil
		}
		if block.Header.Nonce == math.MaxInt64 {
			return errors.New("nonce exhausted")
		}
		block.Header.Nonce++
	}
}

func validateNext(previous Block, block Block, state State) error {
	h := block.Header
	if h.Version != ProtocolVersion || h.Network != NetworkID || h.Difficulty != Difficulty {
		return errors.New("incompatible block protocol")
	}
	if h.Height != previous.Header.Height+1 || h.Height <= 0 || h.PreviousHash != previous.Header.Hash {
		return errors.New("broken block link")
	}
	if h.Timestamp < previous.Header.Timestamp || h.Nonce < 0 || !CheckProofOfWork(h) {
		return errors.New("invalid timestamp or proof of work")
	}
	if len(block.Transactions) < 1 || len(block.Transactions) > MaxTransfers+1 {
		return errors.New("invalid transaction count")
	}
	if h.MerkleRoot != CalculateMerkleRoot(block.Transactions) {
		return errors.New("Merkle root mismatch")
	}
	reward := block.Transactions[0]
	if _, err := publicKey(reward.To); err != nil {
		return err
	}
	if reward != coinbase(reward.To, h.Height, h.Timestamp) {
		return errors.New("invalid coinbase")
	}
	for _, tx := range block.Transactions[1:] {
		if tx.Timestamp > h.Timestamp {
			return errors.New("transaction is newer than block")
		}
		if err := state.apply(tx); err != nil {
			return err
		}
	}
	// The current block's reward is unavailable to transfers in the same block.
	if state.Balances[reward.To] > math.MaxInt64-BlockReward {
		return errors.New("reward overflow")
	}
	state.Balances[reward.To] += BlockReward
	return nil
}
func validateChain(blocks []Block) (State, error) {
	state := emptyState()
	if len(blocks) == 0 || string(encode(blocks[0])) != string(encode(NewGenesisBlock())) {
		return state, errors.New("incorrect genesis block")
	}
	for i := 1; i < len(blocks); i++ {
		if err := validateNext(blocks[i-1], blocks[i], state); err != nil {
			return state, err
		}
	}
	return state, nil
}
