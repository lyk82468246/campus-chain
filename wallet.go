package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// Address is a lowercase compressed P-256 public key. This is not a Bitcoin address.
type Wallet struct {
	Address    string `json:"address"`
	PrivateKey string `json:"private_key"`
}

func newWallet() (Wallet, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Wallet{}, err
	}
	return Wallet{hex.EncodeToString(elliptic.MarshalCompressed(key.Curve, key.X, key.Y)), hex.EncodeToString(key.D.FillBytes(make([]byte, 32)))}, nil
}

func privateKey(raw string) (*ecdsa.PrivateKey, error) {
	data, err := hex.DecodeString(raw)
	if err != nil || len(data) != 32 {
		return nil, errors.New("invalid private key")
	}
	curve := elliptic.P256()
	d := new(big.Int).SetBytes(data)
	if d.Sign() <= 0 || d.Cmp(curve.Params().N) >= 0 {
		return nil, errors.New("invalid private key scalar")
	}
	x, y := curve.ScalarBaseMult(data)
	return &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y}, D: d}, nil
}

func publicKey(address string) (*ecdsa.PublicKey, error) {
	if address != strings.ToLower(address) || len(address) != 66 {
		return nil, errors.New("address must be a lowercase compressed P-256 public key")
	}
	data, err := hex.DecodeString(address)
	if err != nil {
		return nil, err
	}
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), data)
	if x == nil {
		return nil, errors.New("invalid public key")
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, nil
}
func normalizeAddress(address string) (string, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	_, err := publicKey(address)
	return address, err
}
