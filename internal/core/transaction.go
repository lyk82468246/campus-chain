package core

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

const (
	TxCoinbase uint8 = 0
	TxTransfer uint8 = 1

	BlockReward uint64 = 50_000
	MaxBlockTxs        = 2000

	// TxSize is strictly 168 bytes (8-byte word aligned, zero variable-length fields,
	// zero heap pointers). Enables O(1) fixed-stride indexing and zero-FSM hardware decoding.
	txBodyFixedSize = 1 + 2 + 8 + 20 + 20 + 8 + 8 + 4 + 33 // 104 bytes
	TxSize          = txBodyFixedSize + crypto.SignatureSize // 168 bytes
)

// Transaction is a strictly fixed-width 168-byte canonical binary ledger operation
// with zero heap pointers and canonical low-S 64-byte signatures.
//
// Byte layout (Little-Endian, 168 bytes total):
//   [0]        Type      (uint8)
//   [1..2]     Network   (uint16)
//   [3..10]    Nonce     (uint64)
//   [11..30]   From      (20B Address)
//   [31..50]   To        (20B Address)
//   [51..58]   Value     (uint64)
//   [59..66]   Fee       (uint64)
//   [67..70]   Timestamp (uint32)
//   [71..103]  PubKey    (33B compressed P-256)
//   [104..167] Signature (64B fixed canonical low-S r||s)
type Transaction struct {
	Type      uint8            `json:"type"`
	Network   uint16           `json:"network"`
	Nonce     uint64           `json:"nonce"` // account nonce for transfer; block height for coinbase
	From      crypto.Address   `json:"from"`
	To        crypto.Address   `json:"to"`
	Value     uint64           `json:"value"`
	Fee       uint64           `json:"fee"`
	Timestamp uint32           `json:"timestamp"`
	PubKey    [33]byte         `json:"pub_key"`
	Signature crypto.Signature `json:"signature"`
}

func (tx Transaction) encodeBody() [txBodyFixedSize]byte {
	var b [txBodyFixedSize]byte
	b[0] = tx.Type
	binary.LittleEndian.PutUint16(b[1:3], tx.Network)
	binary.LittleEndian.PutUint64(b[3:11], tx.Nonce)
	copy(b[11:31], tx.From[:])
	copy(b[31:51], tx.To[:])
	binary.LittleEndian.PutUint64(b[51:59], tx.Value)
	binary.LittleEndian.PutUint64(b[59:67], tx.Fee)
	binary.LittleEndian.PutUint32(b[67:71], tx.Timestamp)
	copy(b[71:104], tx.PubKey[:])
	return b
}

func (tx Transaction) SigningDigest() crypto.Hash {
	body := tx.encodeBody()
	return crypto.SHA256(body[:])
}

// EncodeBytes writes the fixed 168-byte canonical representation on the stack (0 heap allocs).
func (tx Transaction) EncodeBytes() [TxSize]byte {
	var out [TxSize]byte
	body := tx.encodeBody()
	copy(out[:txBodyFixedSize], body[:])
	copy(out[txBodyFixedSize:], tx.Signature[:])
	return out
}

// EncodeInto writes the fixed 168-byte representation directly into dst[0:TxSize].
func (tx Transaction) EncodeInto(dst []byte) {
	dst[0] = tx.Type
	binary.LittleEndian.PutUint16(dst[1:3], tx.Network)
	binary.LittleEndian.PutUint64(dst[3:11], tx.Nonce)
	copy(dst[11:31], tx.From[:])
	copy(dst[31:51], tx.To[:])
	binary.LittleEndian.PutUint64(dst[51:59], tx.Value)
	binary.LittleEndian.PutUint64(dst[59:67], tx.Fee)
	binary.LittleEndian.PutUint32(dst[67:71], tx.Timestamp)
	copy(dst[71:104], tx.PubKey[:])
	copy(dst[104:TxSize], tx.Signature[:])
}

func (tx Transaction) MarshalBinary() []byte {
	raw := tx.EncodeBytes()
	out := make([]byte, TxSize)
	copy(out, raw[:])
	return out
}

// UnmarshalTransaction decodes a fixed 168-byte transaction with zero heap allocations.
func UnmarshalTransaction(b []byte) (Transaction, int, error) {
	if len(b) < TxSize {
		return Transaction{}, 0, errors.New("transaction buffer too short (expected 168 bytes)")
	}
	var tx Transaction
	tx.Type = b[0]
	tx.Network = binary.LittleEndian.Uint16(b[1:3])
	tx.Nonce = binary.LittleEndian.Uint64(b[3:11])
	copy(tx.From[:], b[11:31])
	copy(tx.To[:], b[31:51])
	tx.Value = binary.LittleEndian.Uint64(b[51:59])
	tx.Fee = binary.LittleEndian.Uint64(b[59:67])
	tx.Timestamp = binary.LittleEndian.Uint32(b[67:71])
	copy(tx.PubKey[:], b[71:104])
	copy(tx.Signature[:], b[104:TxSize])
	return tx, TxSize, nil
}

func (tx Transaction) Hash() crypto.Hash {
	raw := tx.EncodeBytes()
	return crypto.DoubleSHA256(raw[:])
}

func (tx Transaction) WireSize() int { return TxSize }

func (tx Transaction) FeeRate() float64 {
	return float64(tx.Fee) / float64(TxSize)
}

func NewCoinbase(to crypto.Address, height uint32, reward uint64, timestamp uint32) Transaction {
	return Transaction{
		Type:      TxCoinbase,
		Network:   NetworkMagic,
		Nonce:     uint64(height),
		To:        to,
		Value:     reward,
		Timestamp: timestamp,
	}
}

func NewTransfer(kp *crypto.KeyPair, to crypto.Address, value, fee, nonce uint64, timestamp uint32) (Transaction, error) {
	if value == 0 {
		return Transaction{}, errors.New("transfer value must be positive")
	}
	if to.IsZero() {
		return Transaction{}, errors.New("recipient address cannot be zero")
	}
	tx := Transaction{
		Type:      TxTransfer,
		Network:   NetworkMagic,
		Nonce:     nonce,
		From:      kp.Address(),
		To:        to,
		Value:     value,
		Fee:       fee,
		Timestamp: timestamp,
		PubKey:    kp.CompressedPubKey(),
	}
	sig, err := kp.Sign(tx.SigningDigest())
	if err != nil {
		return Transaction{}, err
	}
	tx.Signature = sig
	return tx, nil
}

// ValidateStateless checks structural invariants and verifies the canonical low-S ECDSA signature.
// It is completely stateless and safe to run concurrently across all CPU cores.
func (tx Transaction) ValidateStateless() error {
	if tx.Network != NetworkMagic {
		return errors.New("wrong transaction network")
	}
	if tx.Type != TxTransfer {
		return errors.New("expected transfer transaction")
	}
	if tx.Value == 0 || tx.From.IsZero() || tx.To.IsZero() {
		return errors.New("invalid transfer value or zero address")
	}
	if tx.Value+tx.Fee < tx.Value {
		return errors.New("transfer value+fee overflow")
	}
	if crypto.PubKeyToAddress(tx.PubKey) != tx.From {
		return errors.New("public key does not match sender address")
	}
	if !crypto.VerifySignature(tx.PubKey, tx.SigningDigest(), tx.Signature) {
		return errors.New("invalid or non-canonical ECDSA signature")
	}
	return nil
}
