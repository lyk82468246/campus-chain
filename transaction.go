package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"time"
)

const NetworkID = "fdu-course-chain-v2"
const ProtocolVersion int64 = 2
const BlockReward int64 = 50
const MaxTransfers = 100
const MaxPending = 4096

// Coinbase and transfers share a visible wire schema, but have different validation rules.
type Transaction struct {
	Network   string `json:"network"`
	Type      string `json:"type"`
	From      string `json:"from"`
	To        string `json:"to"`
	Value     int64  `json:"value"`
	Nonce     int64  `json:"nonce"`
	Height    int64  `json:"height"`
	Timestamp int64  `json:"timestamp"`
	Signature string `json:"signature"`
	Hash      string `json:"hash"`
}

func (tx *Transaction) UnmarshalJSON(data []byte) error {
	if err := required(data, "network", "type", "from", "to", "value", "nonce", "height", "timestamp", "signature", "hash"); err != nil {
		return err
	}
	type plain Transaction
	return decode(data, (*plain)(tx))
}

type transactionPayload struct {
	Network   string `json:"network"`
	Type      string `json:"type"`
	From      string `json:"from"`
	To        string `json:"to"`
	Value     int64  `json:"value"`
	Nonce     int64  `json:"nonce"`
	Height    int64  `json:"height"`
	Timestamp int64  `json:"timestamp"`
}

func (tx Transaction) payload() transactionPayload {
	return transactionPayload{tx.Network, tx.Type, tx.From, tx.To, tx.Value, tx.Nonce, tx.Height, tx.Timestamp}
}
func (tx Transaction) CalculateHash() string {
	return hashValue(struct {
		Payload   transactionPayload `json:"payload"`
		Signature string             `json:"signature"`
	}{tx.payload(), tx.Signature})
}

func newTransfer(wallet Wallet, to string, value, nonce int64) (Transaction, error) {
	to, err := normalizeAddress(to)
	if err != nil {
		return Transaction{}, err
	}
	key, err := privateKey(wallet.PrivateKey)
	if err != nil {
		return Transaction{}, err
	}
	from := hex.EncodeToString(elliptic.MarshalCompressed(key.Curve, key.X, key.Y))
	if from != wallet.Address {
		return Transaction{}, errors.New("wallet address does not match private key")
	}
	if value <= 0 || nonce < 0 || nonce == math.MaxInt64 {
		return Transaction{}, errors.New("invalid value or nonce")
	}
	tx := Transaction{Network: NetworkID, Type: "transfer", From: from, To: to, Value: value, Nonce: nonce, Timestamp: time.Now().Unix()}
	sum := sha256.Sum256(encode(tx.payload()))
	signature, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		return Transaction{}, err
	}
	tx.Signature = hex.EncodeToString(signature)
	tx.Hash = tx.CalculateHash()
	return tx, nil
}
func coinbase(to string, height, timestamp int64) Transaction {
	tx := Transaction{Network: NetworkID, Type: "coinbase", To: to, Value: BlockReward, Height: height, Timestamp: timestamp}
	tx.Hash = tx.CalculateHash()
	return tx
}
func (tx Transaction) validateTransfer() error {
	if tx.Network != NetworkID || tx.Type != "transfer" || tx.Height != 0 || tx.Value <= 0 || tx.Nonce < 0 || tx.Nonce == math.MaxInt64 || tx.Timestamp < 0 {
		return errors.New("invalid transfer fields")
	}
	key, err := publicKey(tx.From)
	if err != nil {
		return err
	}
	if _, err = publicKey(tx.To); err != nil {
		return err
	}
	if tx.Hash != tx.CalculateHash() {
		return errors.New("transaction hash mismatch")
	}
	signature, err := hex.DecodeString(tx.Signature)
	sum := sha256.Sum256(encode(tx.payload()))
	if err != nil || !ecdsa.VerifyASN1(key, sum[:], signature) {
		return errors.New("invalid signature")
	}
	return nil
}

type State struct {
	Balances map[string]int64
	Nonces   map[string]int64
}

func emptyState() State { return State{map[string]int64{}, map[string]int64{}} }
func (s State) apply(tx Transaction) error {
	if err := tx.validateTransfer(); err != nil {
		return err
	}
	if tx.Nonce != s.Nonces[tx.From] {
		return errors.New("incorrect account nonce")
	}
	if s.Balances[tx.From] < tx.Value {
		return errors.New("insufficient balance")
	}
	if tx.From != tx.To && s.Balances[tx.To] > math.MaxInt64-tx.Value {
		return errors.New("balance overflow")
	}
	s.Balances[tx.From] -= tx.Value
	s.Balances[tx.To] += tx.Value
	s.Nonces[tx.From]++
	return nil
}
