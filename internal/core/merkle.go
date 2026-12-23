package core

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

// MerkleProof proves that a specific transaction hash is committed in a block's MerkleRoot.
// Uses RFC 6962-style domain separation (0x00 leaves, 0x01 internal nodes) and promotes
// unpaired odd nodes rather than duplicating them, preventing both second-preimage attacks
// and Bitcoin's CVE-2012-2459 tail-duplication malleability.
type MerkleProof struct {
	Index    uint32
	Total    uint32
	Siblings []crypto.Hash
	IsLeft   []bool // true if Siblings[i] is the left child of the parent
}

func ComputeMerkleRoot(txHashes []crypto.Hash) crypto.Hash {
	if len(txHashes) == 0 {
		return crypto.ZeroHash
	}
	level := make([]crypto.Hash, len(txHashes))
	for i, h := range txHashes {
		level[i] = crypto.HashDomain(crypto.DomainTxLeaf, h[:])
	}
	for len(level) > 1 {
		next := make([]crypto.Hash, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			if i+1 < len(level) {
				next = append(next, crypto.HashDomain(crypto.DomainMerkleNode, level[i][:], level[i+1][:]))
			} else {
				// Promote unpaired odd node without duplicating it.
				next = append(next, level[i])
			}
		}
		level = next
	}
	return level[0]
}

func BuildMerkleProof(txHashes []crypto.Hash, index int) (MerkleProof, error) {
	if len(txHashes) == 0 || index < 0 || index >= len(txHashes) {
		return MerkleProof{}, errors.New("merkle proof index out of range")
	}
	level := make([]crypto.Hash, len(txHashes))
	for i, h := range txHashes {
		level[i] = crypto.HashDomain(crypto.DomainTxLeaf, h[:])
	}
	proof := MerkleProof{
		Index: uint32(index),
		Total: uint32(len(txHashes)),
	}
	idx := index
	for len(level) > 1 {
		next := make([]crypto.Hash, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			if i+1 < len(level) {
				if i == idx {
					proof.Siblings = append(proof.Siblings, level[i+1])
					proof.IsLeft = append(proof.IsLeft, false)
				} else if i+1 == idx {
					proof.Siblings = append(proof.Siblings, level[i])
					proof.IsLeft = append(proof.IsLeft, true)
				}
				next = append(next, crypto.HashDomain(crypto.DomainMerkleNode, level[i][:], level[i+1][:]))
			} else {
				next = append(next, level[i])
			}
		}
		idx /= 2
		level = next
	}
	return proof, nil
}

func VerifyMerkleProof(txHash crypto.Hash, proof MerkleProof, expectedRoot crypto.Hash) bool {
	if proof.Total == 0 || proof.Index >= proof.Total || len(proof.Siblings) != len(proof.IsLeft) {
		return false
	}
	cur := crypto.HashDomain(crypto.DomainTxLeaf, txHash[:])
	for i, sib := range proof.Siblings {
		if proof.IsLeft[i] {
			cur = crypto.HashDomain(crypto.DomainMerkleNode, sib[:], cur[:])
		} else {
			cur = crypto.HashDomain(crypto.DomainMerkleNode, cur[:], sib[:])
		}
	}
	return cur == expectedRoot
}

func (p MerkleProof) MarshalBinary() []byte {
	n := len(p.Siblings)
	out := make([]byte, 12+n*33)
	binary.LittleEndian.PutUint32(out[0:4], p.Index)
	binary.LittleEndian.PutUint32(out[4:8], p.Total)
	binary.LittleEndian.PutUint32(out[8:12], uint32(n))
	off := 12
	for i := 0; i < n; i++ {
		if p.IsLeft[i] {
			out[off] = 1
		}
		copy(out[off+1:off+33], p.Siblings[i][:])
		off += 33
	}
	return out
}

func UnmarshalMerkleProof(b []byte) (MerkleProof, error) {
	if len(b) < 12 {
		return MerkleProof{}, errors.New("merkle proof too short")
	}
	idx := binary.LittleEndian.Uint32(b[0:4])
	total := binary.LittleEndian.Uint32(b[4:8])
	n := int(binary.LittleEndian.Uint32(b[8:12]))
	if n > 64 || len(b) != 12+n*33 {
		return MerkleProof{}, errors.New("invalid merkle proof length")
	}
	p := MerkleProof{
		Index:    idx,
		Total:    total,
		Siblings: make([]crypto.Hash, n),
		IsLeft:   make([]bool, n),
	}
	off := 12
	for i := 0; i < n; i++ {
		p.IsLeft[i] = b[off] == 1
		copy(p.Siblings[i][:], b[off+1:off+33])
		off += 33
	}
	return p, nil
}
