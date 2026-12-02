package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const difficulty = 3
const reward int64 = 50
const maxTransactions = 100

// Field order is alphabetical to match Python's canonical sort_keys encoding.
type Transaction struct {
	Amount    int64  `json:"amount"`
	Nonce     int64  `json:"nonce"`
	Recipient string `json:"recipient"`
	Sender    string `json:"sender"`
	Signature string `json:"signature"`
}
type Block struct {
	Height       int64         `json:"height"`
	Miner        string        `json:"miner"`
	Nonce        int64         `json:"nonce"`
	PreviousHash string        `json:"previous_hash"`
	Timestamp    int64         `json:"timestamp"`
	Transactions []Transaction `json:"transactions"`
}

func strictJSON(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}
func fields(data []byte, names ...string) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != len(names) {
		return errors.New("invalid fields")
	}
	for _, name := range names {
		if v, ok := raw[name]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return fmt.Errorf("missing or null field: %s", name)
		}
	}
	return nil
}
func (t *Transaction) UnmarshalJSON(data []byte) error {
	if err := fields(data, "amount", "nonce", "recipient", "sender", "signature"); err != nil {
		return err
	}
	type plain Transaction
	return strictJSON(data, (*plain)(t))
}
func (b *Block) UnmarshalJSON(data []byte) error {
	if err := fields(data, "height", "miner", "nonce", "previous_hash", "timestamp", "transactions"); err != nil {
		return err
	}
	type plain Block
	return strictJSON(data, (*plain)(b))
}
func canonical(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}
func hash(value any) string {
	sum := sha256.Sum256(canonical(value))
	return hex.EncodeToString(sum[:])
}
func genesis() Block {
	return Block{PreviousHash: strings.Repeat("0", 64), Transactions: []Transaction{}}
}
func addressValid(address string) bool {
	data, err := hex.DecodeString(address)
	return err == nil && len(data) == 32 && len(address) == 64
}

type Wallet struct {
	Address    string `json:"address"`
	PrivateKey string `json:"private_key"`
}

func newWallet() (Wallet, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Wallet{}, err
	}
	return Wallet{hex.EncodeToString(pub), hex.EncodeToString(key.Seed())}, nil
}
func unsigned(t Transaction) any {
	return struct {
		Amount    int64  `json:"amount"`
		Nonce     int64  `json:"nonce"`
		Recipient string `json:"recipient"`
		Sender    string `json:"sender"`
	}{t.Amount, t.Nonce, t.Recipient, t.Sender}
}
func sign(seed, recipient string, amount, nonce int64) (Transaction, error) {
	raw, err := hex.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return Transaction{}, errors.New("invalid private key")
	}
	key := ed25519.NewKeyFromSeed(raw)
	tx := Transaction{Amount: amount, Nonce: nonce, Recipient: strings.ToLower(recipient), Sender: hex.EncodeToString(key.Public().(ed25519.PublicKey))}
	tx.Signature = hex.EncodeToString(ed25519.Sign(key, canonical(unsigned(tx))))
	return tx, nil
}

type State struct {
	Balances map[string]int64
	Nonces   map[string]int64
}

func (s State) apply(tx Transaction) error {
	if !addressValid(tx.Sender) || !addressValid(tx.Recipient) {
		return errors.New("invalid address")
	}
	if tx.Amount <= 0 || tx.Nonce < 0 || tx.Nonce == math.MaxInt64 {
		return errors.New("invalid amount or nonce")
	}
	sender, recipient := strings.ToLower(tx.Sender), strings.ToLower(tx.Recipient)
	if tx.Nonce != s.Nonces[sender] {
		return errors.New("incorrect account nonce")
	}
	if s.Balances[sender] < tx.Amount {
		return errors.New("insufficient balance")
	}
	key, _ := hex.DecodeString(tx.Sender)
	signature, err := hex.DecodeString(tx.Signature)
	if err != nil || !ed25519.Verify(key, canonical(unsigned(tx)), signature) {
		return errors.New("invalid signature")
	}
	if sender != recipient && s.Balances[recipient] > math.MaxInt64-tx.Amount {
		return errors.New("balance overflow")
	}
	s.Balances[sender] -= tx.Amount
	s.Balances[recipient] += tx.Amount
	s.Nonces[sender]++
	return nil
}
func validate(blocks []Block) (State, error) {
	s := State{map[string]int64{}, map[string]int64{}}
	if len(blocks) == 0 || !bytes.Equal(canonical(blocks[0]), canonical(genesis())) {
		return s, errors.New("incorrect genesis block")
	}
	for i, b := range blocks[1:] {
		if b.Height != int64(i+1) || b.PreviousHash != hash(blocks[i]) {
			return s, errors.New("broken block link")
		}
		if b.Timestamp < blocks[i].Timestamp || b.Nonce < 0 || !strings.HasPrefix(hash(b), strings.Repeat("0", difficulty)) {
			return s, errors.New("invalid timestamp or proof of work")
		}
		if !addressValid(b.Miner) || b.Transactions == nil || len(b.Transactions) > maxTransactions {
			return s, errors.New("invalid block contents")
		}
		for _, tx := range b.Transactions {
			if err := s.apply(tx); err != nil {
				return s, err
			}
		}
		miner := strings.ToLower(b.Miner)
		if s.Balances[miner] > math.MaxInt64-reward {
			return s, errors.New("reward overflow")
		}
		s.Balances[miner] += reward
	}
	return s, nil
}

type Chain struct {
	mu      sync.Mutex
	Blocks  []Block
	Pending []Transaction
	path    string
}

func newChain(path string) (*Chain, error) {
	c := &Chain{Blocks: []Block{genesis()}, Pending: []Transaction{}, path: path}
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			if err = strictJSON(data, &c.Blocks); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if _, err := validate(c.Blocks); err != nil {
		return nil, err
	}
	return c, nil
}
func clone(blocks []Block) []Block {
	result := make([]Block, len(blocks))
	copy(result, blocks)
	for i := range result {
		result[i].Transactions = append([]Transaction{}, blocks[i].Transactions...)
	}
	return result
}
func (c *Chain) snapshot() []Block { c.mu.Lock(); defer c.mu.Unlock(); return clone(c.Blocks) }
func (c *Chain) persist(blocks []Block) error {
	if c.path == "" {
		return nil
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".chain-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(canonical(blocks)); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), c.path)
}
func (c *Chain) submit(tx Transaction) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := validate(c.Blocks)
	if err != nil {
		return "", err
	}
	for _, p := range c.Pending {
		if err = s.apply(p); err != nil {
			return "", err
		}
	}
	if err = s.apply(tx); err != nil {
		return "", err
	}
	c.Pending = append(c.Pending, tx)
	return hash(tx), nil
}

type StorageError struct{ Err error }

func (e StorageError) Error() string { return "storage unavailable; chain was not updated" }
func (c *Chain) adopt(blocks []Block) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := validate(blocks)
	if err != nil {
		return false, err
	}
	if len(blocks) <= len(c.Blocks) {
		return false, nil
	}
	candidates := []Transaction{}
	for _, b := range c.Blocks[1:] {
		candidates = append(candidates, b.Transactions...)
	}
	candidates = append(candidates, c.Pending...)
	pending := []Transaction{}
	for _, tx := range candidates {
		if s.apply(tx) == nil {
			pending = append(pending, tx)
		}
	}
	if err = c.persist(blocks); err != nil {
		return false, StorageError{err}
	}
	c.Blocks = clone(blocks)
	c.Pending = pending
	return true, nil
}
func (c *Chain) mine(miner string) (Block, error) {
	if !addressValid(miner) {
		return Block{}, errors.New("invalid miner address")
	}
	miner = strings.ToLower(miner)
	c.mu.Lock()
	base := clone(c.Blocks)
	txs := append([]Transaction{}, c.Pending...)
	c.mu.Unlock()
	if len(txs) > maxTransactions {
		txs = txs[:maxTransactions]
	}
	stamp := time.Now().Unix()
	if stamp < base[len(base)-1].Timestamp {
		stamp = base[len(base)-1].Timestamp
	}
	block := Block{Height: int64(len(base)), PreviousHash: hash(base[len(base)-1]), Timestamp: stamp, Miner: miner, Transactions: txs}
	for !strings.HasPrefix(hash(block), strings.Repeat("0", difficulty)) {
		if block.Nonce == math.MaxInt64 {
			return Block{}, errors.New("mining nonce exhausted")
		}
		block.Nonce++
	}
	ok, err := c.adopt(append(base, block))
	if err != nil {
		return Block{}, err
	}
	if !ok {
		return Block{}, errors.New("chain advanced during mining; retry")
	}
	return block, nil
}

type Account struct {
	Address          string `json:"address"`
	Balance          int64  `json:"balance"`
	Nonce            int64  `json:"nonce"`
	AvailableBalance int64  `json:"available_balance"`
	NextNonce        int64  `json:"next_nonce"`
}

func (c *Chain) account(address string) Account {
	address = strings.ToLower(address)
	c.mu.Lock()
	defer c.mu.Unlock()
	s, _ := validate(c.Blocks)
	a := Account{Address: address, Balance: s.Balances[address], Nonce: s.Nonces[address]}
	for _, tx := range c.Pending {
		_ = s.apply(tx)
	}
	a.AvailableBalance = s.Balances[address]
	a.NextNonce = s.Nonces[address]
	return a
}
