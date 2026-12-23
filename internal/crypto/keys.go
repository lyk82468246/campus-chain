package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

const (
	AddressVersion byte = 0x1E // Base58Check prefix (produces readable 'C'/'D' addresses)
	SignatureSize       = 64   // Fixed-width (r[32] || s[32]), canonical low-S (BIP-62 / EIP-2)
)

var (
	p256N     = elliptic.P256().Params().N
	p256HalfN = new(big.Int).Rsh(new(big.Int).Set(p256N), 1)
)

// Signature is a fixed 64-byte canonical low-S ECDSA P-256 signature (r || s).
// Eliminates ASN.1 DER TLV parsing overhead and prevents signature malleability.
type Signature [SignatureSize]byte

var ZeroSignature Signature

func (s Signature) IsZero() bool { return s == ZeroSignature }

func (s Signature) String() string { return hex.EncodeToString(s[:]) }

func (s Signature) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

func (s *Signature) UnmarshalText(text []byte) error {
	raw, err := hex.DecodeString(string(text))
	if err != nil || len(raw) != SignatureSize {
		return errors.New("invalid 64-byte hex signature")
	}
	copy(s[:], raw)
	return nil
}

// FlipSignatureMalleable flips s -> N - s to construct the high-S malleable twin of a valid signature.
// Used by security tests to verify strict BIP-62/EIP-2 low-S enforcement.
func FlipSignatureMalleable(sig Signature) Signature {
	s := new(big.Int).SetBytes(sig[32:64])
	flipped := new(big.Int).Sub(p256N, s)
	out := sig
	flipped.FillBytes(out[32:64])
	return out
}

// Address is a 20-byte account identifier derived from a compressed P-256 public key.
type Address [20]byte

var ZeroAddress Address

func (a Address) IsZero() bool { return a == ZeroAddress }

func (a Address) String() string {
	return EncodeBase58Check(AddressVersion, a[:])
}

func (a Address) MarshalText() ([]byte, error) { return []byte(a.String()), nil }

func (a *Address) UnmarshalText(text []byte) error {
	parsed, err := ParseAddress(string(text))
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}

func PubKeyToAddress(compressed [33]byte) Address {
	sum := sha256.Sum256(compressed[:])
	var addr Address
	copy(addr[:], sum[:20])
	return addr
}

func ParseAddress(s string) (Address, error) {
	s = strings.TrimSpace(s)
	ver, payload, err := DecodeBase58Check(s)
	if err != nil {
		return ZeroAddress, err
	}
	if ver != AddressVersion || len(payload) != 20 {
		return ZeroAddress, errors.New("invalid address version or length")
	}
	var addr Address
	copy(addr[:], payload)
	return addr, nil
}

// KeyPair wraps an ECDSA P-256 keypair.
type KeyPair struct {
	Priv *ecdsa.PrivateKey
}

func GenerateKeyPair() (*KeyPair, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &KeyPair{Priv: priv}, nil
}

func KeyPairFromBytes(raw []byte) (*KeyPair, error) {
	if len(raw) != 32 {
		return nil, errors.New("private key must be 32 bytes")
	}
	curve := elliptic.P256()
	d := new(big.Int).SetBytes(raw)
	if d.Sign() <= 0 || d.Cmp(curve.Params().N) >= 0 {
		return nil, errors.New("private key scalar out of range")
	}
	x, y := curve.ScalarBaseMult(raw)
	return &KeyPair{Priv: &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
		D:         d,
	}}, nil
}

func (kp *KeyPair) PrivateBytes() [32]byte {
	var out [32]byte
	kp.Priv.D.FillBytes(out[:])
	return out
}

func (kp *KeyPair) CompressedPubKey() [33]byte {
	var out [33]byte
	raw := elliptic.MarshalCompressed(kp.Priv.Curve, kp.Priv.X, kp.Priv.Y)
	copy(out[:], raw)
	return out
}

func (kp *KeyPair) Address() Address {
	return PubKeyToAddress(kp.CompressedPubKey())
}

func (kp *KeyPair) Sign(digest Hash) (Signature, error) {
	r, s, err := ecdsa.Sign(rand.Reader, kp.Priv, digest[:])
	if err != nil {
		return ZeroSignature, err
	}
	// Canonical low-S normalization (s <= N/2) eliminates ECDSA signature malleability.
	if s.Cmp(p256HalfN) > 0 {
		s = new(big.Int).Sub(p256N, s)
	}
	var out Signature
	r.FillBytes(out[0:32])
	s.FillBytes(out[32:64])
	return out, nil
}

func VerifySignature(compressedPub [33]byte, digest Hash, sig Signature) bool {
	r := new(big.Int).SetBytes(sig[0:32])
	s := new(big.Int).SetBytes(sig[32:64])
	if r.Sign() <= 0 || r.Cmp(p256N) >= 0 || s.Sign() <= 0 || s.Cmp(p256HalfN) > 0 {
		return false
	}
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), compressedPub[:])
	if x == nil {
		return false
	}
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
	return ecdsa.Verify(pub, digest[:], r, s)
}

// Base58Check encoding/decoding (Bitcoin alphabet, 4-byte DoubleSHA256 checksum).
const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var b58DecodeMap [256]int8

func init() {
	for i := range b58DecodeMap {
		b58DecodeMap[i] = -1
	}
	for i := 0; i < len(b58Alphabet); i++ {
		b58DecodeMap[b58Alphabet[i]] = int8(i)
	}
}

func EncodeBase58(input []byte) string {
	x := new(big.Int).SetBytes(input)
	base := big.NewInt(58)
	mod := new(big.Int)
	var out []byte
	for x.Sign() > 0 {
		x.QuoRem(x, base, mod)
		out = append(out, b58Alphabet[mod.Int64()])
	}
	for _, b := range input {
		if b != 0 {
			break
		}
		out = append(out, b58Alphabet[0])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

func DecodeBase58(s string) ([]byte, error) {
	if len(s) == 0 {
		return nil, errors.New("empty base58 string")
	}
	x := big.NewInt(0)
	base := big.NewInt(58)
	for i := 0; i < len(s); i++ {
		v := b58DecodeMap[s[i]]
		if v < 0 {
			return nil, errors.New("invalid base58 character")
		}
		x.Mul(x, base)
		x.Add(x, big.NewInt(int64(v)))
	}
	decoded := x.Bytes()
	zeros := 0
	for zeros < len(s) && s[zeros] == b58Alphabet[0] {
		zeros++
	}
	out := make([]byte, zeros+len(decoded))
	copy(out[zeros:], decoded)
	return out, nil
}

func EncodeBase58Check(version byte, payload []byte) string {
	buf := make([]byte, 1+len(payload)+4)
	buf[0] = version
	copy(buf[1:], payload)
	sum := DoubleSHA256(buf[:1+len(payload)])
	copy(buf[1+len(payload):], sum[:4])
	return EncodeBase58(buf)
}

func DecodeBase58Check(s string) (byte, []byte, error) {
	raw, err := DecodeBase58(s)
	if err != nil {
		return 0, nil, err
	}
	if len(raw) < 5 {
		return 0, nil, errors.New("base58check too short")
	}
	body := raw[:len(raw)-4]
	check := raw[len(raw)-4:]
	sum := DoubleSHA256(body)
	if !bytes.Equal(check, sum[:4]) {
		return 0, nil, errors.New("base58check checksum mismatch")
	}
	return body[0], body[1:], nil
}

// WalletFile supports both plaintext teaching wallets and AES-256-GCM encrypted keystores.
type WalletFile struct {
	Address    string `json:"address"`
	PublicKey  string `json:"public_key"`
	Encrypted  bool   `json:"encrypted"`
	PrivateKey string `json:"private_key,omitempty"`
	Salt       string `json:"salt,omitempty"`
	Nonce      string `json:"nonce,omitempty"`
	Ciphertext string `json:"ciphertext,omitempty"`
}

func deriveKey(passphrase string, salt []byte) [32]byte {
	buf := append([]byte(passphrase), salt...)
	h := sha256.Sum256(buf)
	for i := 0; i < 65536; i++ {
		h = sha256.Sum256(append(h[:], salt...))
	}
	return h
}

func SaveWallet(path string, kp *KeyPair, passphrase string) error {
	if _, err := os.Stat(path); err == nil {
		return errors.New("wallet file already exists")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	priv := kp.PrivateBytes()
	pub := kp.CompressedPubKey()
	wf := WalletFile{
		Address:   kp.Address().String(),
		PublicKey: hex.EncodeToString(pub[:]),
	}
	if passphrase == "" {
		wf.PrivateKey = hex.EncodeToString(priv[:])
	} else {
		wf.Encrypted = true
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		key := deriveKey(passphrase, salt)
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		ct := gcm.Seal(nil, nonce, priv[:], []byte(wf.Address))
		wf.Salt = hex.EncodeToString(salt)
		wf.Nonce = hex.EncodeToString(nonce)
		wf.Ciphertext = hex.EncodeToString(ct)
	}
	data, err := json.MarshalIndent(wf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func LoadWallet(path string, passphrase string) (*KeyPair, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var wf WalletFile
	if err := json.Unmarshal(data, &wf); err != nil {
		return nil, err
	}
	var raw []byte
	if !wf.Encrypted {
		raw, err = hex.DecodeString(wf.PrivateKey)
		if err != nil {
			return nil, err
		}
	} else {
		if passphrase == "" {
			return nil, errors.New("wallet is encrypted; passphrase required")
		}
		salt, err := hex.DecodeString(wf.Salt)
		if err != nil {
			return nil, err
		}
		nonce, err := hex.DecodeString(wf.Nonce)
		if err != nil {
			return nil, err
		}
		ct, err := hex.DecodeString(wf.Ciphertext)
		if err != nil {
			return nil, err
		}
		key := deriveKey(passphrase, salt)
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		raw, err = gcm.Open(nil, nonce, ct, []byte(wf.Address))
		if err != nil {
			return nil, errors.New("invalid passphrase or corrupted keystore")
		}
	}
	kp, err := KeyPairFromBytes(raw)
	if err != nil {
		return nil, err
	}
	if kp.Address().String() != wf.Address {
		return nil, errors.New("wallet address mismatch")
	}
	return kp, nil
}
