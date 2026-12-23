package core

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

const (
	TxCoinbase uint8 = 0
	TxTransfer uint8 = 1

	BlockReward      uint64 = 50_000
	MaxBlockTxs             = 2000
	MaxSignatureSize        = 80
)

// Transaction is a compact binary-canonical ledger operation.
type Transaction struct {
	Type      uint8          `json:"type"`
	Network   uint16         `json:"network"`
	Nonce     uint64         `json:"nonce"` // account nonce for transfer; block height for coinbase
	From      crypto.Address `json:"from"`
	To        crypto.Address `json:"to"`
	Value     uint64         `json:"value"`
	Fee       uint64         `json:"fee"`
	Timestamp uint32         `json:"timestamp"`
	PubKey    [33]byte       `json:"pub_key"`
	Signature []byte         `json:"signature"`
}

const txBodyFixedSize = 1 + 2 + 8 + 20 + 20 + 8 + 8 + 4 + 33 // 104 bytes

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

func (tx Transaction) MarshalBinary() []byte {
	body := tx.encodeBody()
	out := make([]byte, txBodyFixedSize+2+len(tx.Signature))
	copy(out[:txBodyFixedSize], body[:])
	binary.LittleEndian.PutUint16(out[txBodyFixedSize:txBodyFixedSize+2], uint16(len(tx.Signature)))
	copy(out[txBodyFixedSize+2:], tx.Signature)
	return out
}

func UnmarshalTransaction(b []byte) (Transaction, int, error) {
	if len(b) < txBodyFixedSize+2 {
		return Transaction{}, 0, errors.New("transaction buffer too short")
	}
	sigLen := int(binary.LittleEndian.Uint16(b[txBodyFixedSize : txBodyFixedSize+2]))
	if sigLen > MaxSignatureSize || len(b) < txBodyFixedSize+2+sigLen {
		return Transaction{}, 0, errors.New("invalid transaction signature length")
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
	if sigLen > 0 {
		tx.Signature = make([]byte, sigLen)
		copy(tx.Signature, b[txBodyFixedSize+2:txBodyFixedSize+2+sigLen])
	}
	return tx, txBodyFixedSize + 2 + sigLen, nil
}

func (tx Transaction) Hash() crypto.Hash {
	return crypto.DoubleSHA256(tx.MarshalBinary())
}

func (tx Transaction) WireSize() int {
	return txBodyFixedSize + 2 + len(tx.Signature)
}

func (tx Transaction) FeeRate() float64 {
	return float64(tx.Fee) / float64(tx.WireSize())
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

// ValidateStateless checks structural invariants and verifies the ECDSA signature.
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
		return errors.New("invalid ECDSA signature")
	}
	return nil
}
