package state

import (
	"encoding/binary"
	"errors"

	"campus-chain/internal/crypto"
)

// StateProof is a bitmap-compressed 256-level Sparse Merkle Tree proof.
// Bit d (0..255) in Bitmask indicates that the sibling at depth d is non-default
// and stored in order inside Siblings. This shrinks a full 8 KiB proof to ~300-500 bytes
// while proving BOTH inclusion (existing account) and non-inclusion (empty account).
type StateProof struct {
	Bitmask  [32]byte      `json:"bitmask"`
	Siblings []crypto.Hash `json:"siblings"`
}

func setBit(mask *[32]byte, depth int) {
	mask[depth/8] |= 1 << uint(7-(depth%8))
}

func hasBit(mask [32]byte, depth int) bool {
	return (mask[depth/8]>>uint(7-(depth%8)))&1 == 1
}

// Prove constructs a cryptographic inclusion or non-inclusion proof for addr.
func (t *SMT) Prove(addr crypto.Address) (AccountState, StateProof) {
	acc := t.Get(addr)
	kh := accountKeyHash(addr)
	var proof StateProof

	cur := t.root
	for d := 0; d < TreeDepth && cur != nil; d++ {
		if cur.isLeaf {
			if cur.keyHash == kh {
				// All siblings below depth d are default empty subtrees.
				break
			}
			// Non-inclusion against an existing leaf sharing prefix [0..k-1].
			for k := d; k < TreeDepth; k++ {
				if getBit(kh, k) != getBit(cur.keyHash, k) {
					setBit(&proof.Bitmask, k)
					proof.Siblings = append(proof.Siblings, hashUpSingle(cur.keyHash, cur.leafHash, k+1))
					break
				}
			}
			break
		}
		if getBit(kh, d) == 0 {
			if cur.right != nil {
				setBit(&proof.Bitmask, d)
				proof.Siblings = append(proof.Siblings, cur.right.hash)
			}
			cur = cur.left
		} else {
			if cur.left != nil {
				setBit(&proof.Bitmask, d)
				proof.Siblings = append(proof.Siblings, cur.left.hash)
			}
			cur = cur.right
		}
	}
	return acc, proof
}

// VerifyStateProof mathematically verifies an account's exact balance and nonce
// (including zero/non-existence) against a trusted BlockHeader.StateRoot.
func VerifyStateProof(addr crypto.Address, acc AccountState, proof StateProof, expectedRoot crypto.Hash) bool {
	var sibByDepth [TreeDepth]crypto.Hash
	var hasSib [TreeDepth]bool
	idx := 0
	for d := 0; d < TreeDepth; d++ {
		if hasBit(proof.Bitmask, d) {
			if idx >= len(proof.Siblings) {
				return false
			}
			sibByDepth[d] = proof.Siblings[idx]
			hasSib[d] = true
			idx++
		}
	}
	if idx != len(proof.Siblings) {
		return false
	}

	kh := accountKeyHash(addr)
	cur := hashLeaf(kh, acc)
	for d := TreeDepth - 1; d >= 0; d-- {
		sib := defaultHashes[TreeDepth-1-d]
		if hasSib[d] {
			sib = sibByDepth[d]
		}
		if getBit(kh, d) == 0 {
			cur = crypto.HashDomain(crypto.DomainSMTNode, cur[:], sib[:])
		} else {
			cur = crypto.HashDomain(crypto.DomainSMTNode, sib[:], cur[:])
		}
	}
	return cur == expectedRoot
}

func (p StateProof) MarshalBinary() []byte {
	out := make([]byte, 32+2+len(p.Siblings)*32)
	copy(out[:32], p.Bitmask[:])
	binary.LittleEndian.PutUint16(out[32:34], uint16(len(p.Siblings)))
	off := 34
	for _, s := range p.Siblings {
		copy(out[off:off+32], s[:])
		off += 32
	}
	return out
}

func UnmarshalStateProof(b []byte) (StateProof, error) {
	if len(b) < 34 {
		return StateProof{}, errors.New("state proof too short")
	}
	var p StateProof
	copy(p.Bitmask[:], b[:32])
	n := int(binary.LittleEndian.Uint16(b[32:34]))
	if n > TreeDepth || len(b) != 34+n*32 {
		return StateProof{}, errors.New("invalid state proof length")
	}
	p.Siblings = make([]crypto.Hash, n)
	off := 34
	for i := 0; i < n; i++ {
		copy(p.Siblings[i][:], b[off:off+32])
		off += 32
	}
	return p, nil
}
