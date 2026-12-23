package p2p

import (
	"encoding/binary"
	"errors"
	"io"
	"math/big"

	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

const (
	MaxFrameBytes = 16 * 1024 * 1024

	MsgVersion       byte = 1
	MsgVerAck        byte = 2
	MsgInv           byte = 3
	MsgGetData       byte = 4
	MsgBlock         byte = 5
	MsgTx            byte = 6
	MsgGetHeaders    byte = 7
	MsgHeaders       byte = 8
	MsgGetMempool    byte = 9
	MsgMempool       byte = 10
	MsgGetTxProof    byte = 11
	MsgTxProof       byte = 12
	MsgGetStateProof byte = 13
	MsgStateProof    byte = 14

	InvBlock byte = 1
	InvTx    byte = 2
)

// WriteFrame writes a length-prefixed binary TCP message: [4B payloadLen][1B msgType][payload].
func WriteFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > MaxFrameBytes {
		return errors.New("frame exceeds max size")
	}
	var hdr [5]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	hdr[4] = msgType
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

// ReadFrame reads one length-prefixed binary TCP frame.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	size := binary.LittleEndian.Uint32(hdr[0:4])
	if size > MaxFrameBytes {
		return 0, nil, errors.New("incoming frame exceeds max size")
	}
	var payload []byte
	if size > 0 {
		payload = make([]byte, size)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return hdr[4], payload, nil
}

type VersionMsg struct {
	Version    uint16
	Network    uint16
	Genesis    crypto.Hash
	Height     uint32
	TotalWork  *big.Int
	ListenAddr string
	Peers      []string
}

func (v VersionMsg) MarshalBinary() []byte {
	var workBytes []byte
	if v.TotalWork != nil {
		workBytes = v.TotalWork.Bytes()
	}
	size := 2 + 2 + 32 + 4 + 2 + len(workBytes) + 2 + len(v.ListenAddr) + 2
	for _, p := range v.Peers {
		size += 2 + len(p)
	}
	out := make([]byte, size)
	binary.LittleEndian.PutUint16(out[0:2], v.Version)
	binary.LittleEndian.PutUint16(out[2:4], v.Network)
	copy(out[4:36], v.Genesis[:])
	binary.LittleEndian.PutUint32(out[36:40], v.Height)
	off := 40
	binary.LittleEndian.PutUint16(out[off:off+2], uint16(len(workBytes)))
	off += 2
	copy(out[off:off+len(workBytes)], workBytes)
	off += len(workBytes)
	binary.LittleEndian.PutUint16(out[off:off+2], uint16(len(v.ListenAddr)))
	off += 2
	copy(out[off:off+len(v.ListenAddr)], v.ListenAddr)
	off += len(v.ListenAddr)
	binary.LittleEndian.PutUint16(out[off:off+2], uint16(len(v.Peers)))
	off += 2
	for _, p := range v.Peers {
		binary.LittleEndian.PutUint16(out[off:off+2], uint16(len(p)))
		off += 2
		copy(out[off:off+len(p)], p)
		off += len(p)
	}
	return out
}

func UnmarshalVersion(b []byte) (VersionMsg, error) {
	if len(b) < 46 {
		return VersionMsg{}, errors.New("version message too short")
	}
	var v VersionMsg
	v.Version = binary.LittleEndian.Uint16(b[0:2])
	v.Network = binary.LittleEndian.Uint16(b[2:4])
	copy(v.Genesis[:], b[4:36])
	v.Height = binary.LittleEndian.Uint32(b[36:40])
	off := 40
	wLen := int(binary.LittleEndian.Uint16(b[off : off+2]))
	off += 2
	if off+wLen+4 > len(b) {
		return VersionMsg{}, errors.New("invalid version work bytes")
	}
	v.TotalWork = new(big.Int).SetBytes(b[off : off+wLen])
	off += wLen
	aLen := int(binary.LittleEndian.Uint16(b[off : off+2]))
	off += 2
	if off+aLen+2 > len(b) {
		return VersionMsg{}, errors.New("invalid version listen addr")
	}
	v.ListenAddr = string(b[off : off+aLen])
	off += aLen
	pCount := int(binary.LittleEndian.Uint16(b[off : off+2]))
	off += 2
	if pCount > 128 {
		return VersionMsg{}, errors.New("too many peers in version")
	}
	v.Peers = make([]string, 0, pCount)
	for i := 0; i < pCount; i++ {
		if off+2 > len(b) {
			return VersionMsg{}, errors.New("truncated peer list")
		}
		l := int(binary.LittleEndian.Uint16(b[off : off+2]))
		off += 2
		if off+l > len(b) {
			return VersionMsg{}, errors.New("truncated peer addr")
		}
		v.Peers = append(v.Peers, string(b[off:off+l]))
		off += l
	}
	return v, nil
}

type InvItem struct {
	Type byte
	Hash crypto.Hash
}

func EncodeInv(items []InvItem) []byte {
	out := make([]byte, 4+len(items)*33)
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(items)))
	off := 4
	for _, it := range items {
		out[off] = it.Type
		copy(out[off+1:off+33], it.Hash[:])
		off += 33
	}
	return out
}

func DecodeInv(b []byte) ([]InvItem, error) {
	if len(b) < 4 {
		return nil, errors.New("inv message too short")
	}
	n := int(binary.LittleEndian.Uint32(b[0:4]))
	if n > 4096 || len(b) != 4+n*33 {
		return nil, errors.New("invalid inv length")
	}
	items := make([]InvItem, n)
	off := 4
	for i := 0; i < n; i++ {
		items[i].Type = b[off]
		copy(items[i].Hash[:], b[off+1:off+33])
		off += 33
	}
	return items, nil
}

func EncodeHashes(hashes []crypto.Hash) []byte {
	out := make([]byte, 4+len(hashes)*32)
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(hashes)))
	off := 4
	for _, h := range hashes {
		copy(out[off:off+32], h[:])
		off += 32
	}
	return out
}

func DecodeHashes(b []byte) ([]crypto.Hash, error) {
	if len(b) < 4 {
		return nil, errors.New("hash list too short")
	}
	n := int(binary.LittleEndian.Uint32(b[0:4]))
	if n > 4096 || len(b) != 4+n*32 {
		return nil, errors.New("invalid hash list length")
	}
	out := make([]crypto.Hash, n)
	off := 4
	for i := 0; i < n; i++ {
		copy(out[i][:], b[off:off+32])
		off += 32
	}
	return out, nil
}

func EncodeHeaders(headers []core.BlockHeader) []byte {
	out := make([]byte, 4+len(headers)*core.HeaderSize)
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(headers)))
	off := 4
	for _, h := range headers {
		raw := h.EncodeBytes()
		copy(out[off:off+core.HeaderSize], raw[:])
		off += core.HeaderSize
	}
	return out
}

func DecodeHeaders(b []byte) ([]core.BlockHeader, error) {
	if len(b) < 4 {
		return nil, errors.New("headers message too short")
	}
	n := int(binary.LittleEndian.Uint32(b[0:4]))
	if n > 2048 || len(b) != 4+n*core.HeaderSize {
		return nil, errors.New("invalid headers message length")
	}
	out := make([]core.BlockHeader, n)
	off := 4
	for i := 0; i < n; i++ {
		h, err := core.DecodeHeader(b[off : off+core.HeaderSize])
		if err != nil {
			return nil, err
		}
		out[i] = h
		off += core.HeaderSize
	}
	return out, nil
}

type TxProofResp struct {
	Found  bool
	Header core.BlockHeader
	Tx     core.Transaction
	Proof  core.MerkleProof
}

func (r TxProofResp) MarshalBinary() []byte {
	if !r.Found {
		return []byte{0}
	}
	hdr := r.Header.EncodeBytes()
	txBytes := r.Tx.MarshalBinary()
	proofBytes := r.Proof.MarshalBinary()
	out := make([]byte, 1+core.HeaderSize+4+len(txBytes)+4+len(proofBytes))
	out[0] = 1
	copy(out[1:1+core.HeaderSize], hdr[:])
	off := 1 + core.HeaderSize
	binary.LittleEndian.PutUint32(out[off:off+4], uint32(len(txBytes)))
	off += 4
	copy(out[off:off+len(txBytes)], txBytes)
	off += len(txBytes)
	binary.LittleEndian.PutUint32(out[off:off+4], uint32(len(proofBytes)))
	off += 4
	copy(out[off:], proofBytes)
	return out
}

func UnmarshalTxProofResp(b []byte) (TxProofResp, error) {
	if len(b) < 1 {
		return TxProofResp{}, errors.New("empty tx proof response")
	}
	if b[0] == 0 {
		return TxProofResp{Found: false}, nil
	}
	if len(b) < 1+core.HeaderSize+8 {
		return TxProofResp{}, errors.New("tx proof response too short")
	}
	hdr, err := core.DecodeHeader(b[1 : 1+core.HeaderSize])
	if err != nil {
		return TxProofResp{}, err
	}
	off := 1 + core.HeaderSize
	txLen := int(binary.LittleEndian.Uint32(b[off : off+4]))
	off += 4
	if off+txLen+4 > len(b) {
		return TxProofResp{}, errors.New("tx proof tx truncated")
	}
	tx, n, err := core.UnmarshalTransaction(b[off : off+txLen])
	if err != nil || n != txLen {
		return TxProofResp{}, errors.New("tx proof tx invalid")
	}
	off += txLen
	pLen := int(binary.LittleEndian.Uint32(b[off : off+4]))
	off += 4
	if off+pLen != len(b) {
		return TxProofResp{}, errors.New("tx proof body truncated")
	}
	proof, err := core.UnmarshalMerkleProof(b[off:])
	if err != nil {
		return TxProofResp{}, err
	}
	return TxProofResp{Found: true, Header: hdr, Tx: tx, Proof: proof}, nil
}

type StateProofResp struct {
	Header  core.BlockHeader
	Address crypto.Address
	Account state.AccountState
	Proof   state.StateProof
}

func (r StateProofResp) MarshalBinary() []byte {
	hdr := r.Header.EncodeBytes()
	acc := r.Account.EncodeBytes()
	pBytes := r.Proof.MarshalBinary()
	out := make([]byte, core.HeaderSize+20+16+4+len(pBytes))
	off := 0
	copy(out[off:off+core.HeaderSize], hdr[:])
	off += core.HeaderSize
	copy(out[off:off+20], r.Address[:])
	off += 20
	copy(out[off:off+16], acc[:])
	off += 16
	binary.LittleEndian.PutUint32(out[off:off+4], uint32(len(pBytes)))
	off += 4
	copy(out[off:], pBytes)
	return out
}

func UnmarshalStateProofResp(b []byte) (StateProofResp, error) {
	if len(b) < core.HeaderSize+20+16+4 {
		return StateProofResp{}, errors.New("state proof response too short")
	}
	off := 0
	hdr, err := core.DecodeHeader(b[off : off+core.HeaderSize])
	if err != nil {
		return StateProofResp{}, err
	}
	off += core.HeaderSize
	var addr crypto.Address
	copy(addr[:], b[off:off+20])
	off += 20
	acc := state.AccountState{
		Balance: binary.LittleEndian.Uint64(b[off : off+8]),
		Nonce:   binary.LittleEndian.Uint64(b[off+8 : off+16]),
	}
	off += 16
	pLen := int(binary.LittleEndian.Uint32(b[off : off+4]))
	off += 4
	if off+pLen != len(b) {
		return StateProofResp{}, errors.New("state proof length mismatch")
	}
	proof, err := state.UnmarshalStateProof(b[off:])
	if err != nil {
		return StateProofResp{}, err
	}
	return StateProofResp{Header: hdr, Address: addr, Account: acc, Proof: proof}, nil
}
