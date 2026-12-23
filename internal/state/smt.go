package state

import (
	"encoding/binary"
	"sync"

	"campus-chain/internal/crypto"
)

const TreeDepth = 256

// AccountState stores an account's confirmed balance and transaction nonce.
type AccountState struct {
	Balance uint64 `json:"balance"`
	Nonce   uint64 `json:"nonce"`
}

func (a AccountState) IsEmpty() bool {
	return a.Balance == 0 && a.Nonce == 0
}

func (a AccountState) EncodeBytes() [16]byte {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[0:8], a.Balance)
	binary.LittleEndian.PutUint64(b[8:16], a.Nonce)
	return b
}

var defaultHashes [TreeDepth + 1]crypto.Hash

func init() {
	// defaultHashes[0] is the empty leaf (ZeroHash).
	// defaultHashes[h] is the root of an empty subtree of height h.
	for h := 1; h <= TreeDepth; h++ {
		defaultHashes[h] = crypto.HashDomain(
			crypto.DomainSMTNode,
			defaultHashes[h-1][:],
			defaultHashes[h-1][:],
		)
	}
}

// EmptyRoot returns the canonical 256-level SMT root for an empty world state.
func EmptyRoot() crypto.Hash {
	return defaultHashes[TreeDepth]
}

func accountKeyHash(addr crypto.Address) crypto.Hash {
	return crypto.SHA256(addr[:])
}

func hashLeaf(keyHash crypto.Hash, acc AccountState) crypto.Hash {
	if acc.IsEmpty() {
		return crypto.ZeroHash
	}
	val := acc.EncodeBytes()
	return crypto.HashDomain(crypto.DomainSMTLeaf, keyHash[:], val[:])
}

func getBit(h crypto.Hash, depth int) byte {
	return (h[depth/8] >> uint(7-(depth%8))) & 1
}

// hashUpSingle computes the canonical SMT subtree hash at fromDepth containing
// a single non-empty leaf (keyHash, leafHash), with all siblings equal to defaults.
func hashUpSingle(keyHash, leafHash crypto.Hash, fromDepth int) crypto.Hash {
	cur := leafHash
	for d := TreeDepth - 1; d >= fromDepth; d-- {
		sib := defaultHashes[TreeDepth-1-d]
		if getBit(keyHash, d) == 0 {
			cur = crypto.HashDomain(crypto.DomainSMTNode, cur[:], sib[:])
		} else {
			cur = crypto.HashDomain(crypto.DomainSMTNode, sib[:], cur[:])
		}
	}
	return cur
}

type smtNode struct {
	hash     crypto.Hash
	left     *smtNode
	right    *smtNode
	isLeaf   bool
	keyHash  crypto.Hash
	leafHash crypto.Hash
}

func (n *smtNode) clone() *smtNode {
	if n == nil {
		return nil
	}
	cp := *n
	if !n.isLeaf {
		cp.left = n.left.clone()
		cp.right = n.right.clone()
	}
	return &cp
}

// SMT is a canonical 256-level Sparse Merkle Tree with shortcut leaf nodes.
// Memory is O(number of active accounts) while preserving exact 256-level roots
// and supporting both inclusion and non-inclusion cryptographic proofs.
type SMT struct {
	root     *smtNode
	accounts map[crypto.Address]AccountState
}

func NewSMT() *SMT {
	return &SMT{
		accounts: make(map[crypto.Address]AccountState),
	}
}

func (t *SMT) Clone() *SMT {
	accounts := make(map[crypto.Address]AccountState, len(t.accounts))
	for k, v := range t.accounts {
		accounts[k] = v
	}
	return &SMT{
		root:     t.root.clone(),
		accounts: accounts,
	}
}

func (t *SMT) Root() crypto.Hash {
	if t.root == nil {
		return EmptyRoot()
	}
	return t.root.hash
}

func (t *SMT) Get(addr crypto.Address) AccountState {
	return t.accounts[addr]
}

func (t *SMT) AccountCount() int {
	return len(t.accounts)
}

func (t *SMT) SnapshotAccounts() map[crypto.Address]AccountState {
	out := make(map[crypto.Address]AccountState, len(t.accounts))
	for k, v := range t.accounts {
		out[k] = v
	}
	return out
}

func (t *SMT) Set(addr crypto.Address, acc AccountState) {
	if acc.IsEmpty() {
		delete(t.accounts, addr)
	} else {
		t.accounts[addr] = acc
	}
	kh := accountKeyHash(addr)
	lh := hashLeaf(kh, acc)
	t.root = updateNode(t.root, kh, lh, 0)
}

// ApplyBatch updates a set of dirty accounts sequentially and returns the resulting StateRoot.
func (t *SMT) ApplyBatch(dirty map[crypto.Address]AccountState) crypto.Hash {
	for addr, acc := range dirty {
		t.Set(addr, acc)
	}
	return t.Root()
}

// ApplyBatchParallel eliminates the Stage-3 Amdahl bottleneck on low-contention blocks
// by partitioning the 256-level SMT across the top 3 key-hash prefix bits (8 independent
// subtrees), updating all active subtrees concurrently without locks, and canonically
// reducing the top 3 levels back into the root. Bit-for-bit identical to ApplyBatch.
func (t *SMT) ApplyBatchParallel(dirty map[crypto.Address]AccountState, workers int) crypto.Hash {
	if workers <= 1 || len(dirty) < 16 {
		return t.ApplyBatch(dirty)
	}

	const (
		splitDepth = 3
		numBuckets = 1 << splitDepth // 8 independent prefix subtrees
	)

	type kv struct {
		kh crypto.Hash
		lh crypto.Hash
	}
	var buckets [numBuckets][]kv
	for addr, acc := range dirty {
		if acc.IsEmpty() {
			delete(t.accounts, addr)
		} else {
			t.accounts[addr] = acc
		}
		kh := accountKeyHash(addr)
		lh := hashLeaf(kh, acc)
		b := kh[0] >> (8 - splitDepth)
		buckets[b] = append(buckets[b], kv{kh: kh, lh: lh})
	}

	var subs [numBuckets]*smtNode
	splitSubtrees(t.root, 0, 0, splitDepth, &subs)

	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for b := 0; b < numBuckets; b++ {
		if len(buckets[b]) == 0 {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer func() {
				<-sem
				wg.Done()
			}()
			node := subs[idx]
			for _, item := range buckets[idx] {
				node = updateNode(node, item.kh, item.lh, splitDepth)
			}
			subs[idx] = node
		}(b)
	}
	wg.Wait()

	// Canonically reduce the 8 depth-3 subtrees through depths 2 -> 1 -> 0.
	t.root = mergeSubtrees(subs[:], 0)
	return t.Root()
}

func splitSubtrees(n *smtNode, prefix, depth, targetDepth int, out *[8]*smtNode) {
	if n == nil {
		return
	}
	if depth == targetDepth {
		out[prefix] = n
		return
	}
	if n.isLeaf {
		b := int(n.keyHash[0] >> uint(8-targetDepth))
		out[b] = &smtNode{
			hash:     hashUpSingle(n.keyHash, n.leafHash, targetDepth),
			isLeaf:   true,
			keyHash:  n.keyHash,
			leafHash: n.leafHash,
		}
		return
	}
	splitSubtrees(n.left, prefix<<1, depth+1, targetDepth, out)
	splitSubtrees(n.right, (prefix<<1)|1, depth+1, targetDepth, out)
}

func mergeSubtrees(nodes []*smtNode, depth int) *smtNode {
	if len(nodes) == 1 {
		return nodes[0]
	}
	mid := len(nodes) / 2
	left := mergeSubtrees(nodes[:mid], depth+1)
	right := mergeSubtrees(nodes[mid:], depth+1)
	return combineCanonical(left, right, depth)
}

func combineCanonical(left, right *smtNode, depth int) *smtNode {
	if left == nil && right == nil {
		return nil
	}
	if left == nil && right.isLeaf {
		return &smtNode{
			hash:     hashUpSingle(right.keyHash, right.leafHash, depth),
			isLeaf:   true,
			keyHash:  right.keyHash,
			leafHash: right.leafHash,
		}
	}
	if right == nil && left.isLeaf {
		return &smtNode{
			hash:     hashUpSingle(left.keyHash, left.leafHash, depth),
			isLeaf:   true,
			keyHash:  left.keyHash,
			leafHash: left.leafHash,
		}
	}
	lh := nodeHash(left, depth+1)
	rh := nodeHash(right, depth+1)
	return &smtNode{
		hash:  crypto.HashDomain(crypto.DomainSMTNode, lh[:], rh[:]),
		left:  left,
		right: right,
	}
}

func nodeHash(n *smtNode, depth int) crypto.Hash {
	if n == nil {
		return defaultHashes[TreeDepth-depth]
	}
	return n.hash
}

func updateNode(n *smtNode, keyHash, leafHash crypto.Hash, depth int) *smtNode {
	if depth == TreeDepth {
		if leafHash.IsZero() {
			return nil
		}
		return &smtNode{
			hash:     leafHash,
			isLeaf:   true,
			keyHash:  keyHash,
			leafHash: leafHash,
		}
	}

	if n == nil {
		if leafHash.IsZero() {
			return nil
		}
		return &smtNode{
			hash:     hashUpSingle(keyHash, leafHash, depth),
			isLeaf:   true,
			keyHash:  keyHash,
			leafHash: leafHash,
		}
	}

	if n.isLeaf {
		if n.keyHash == keyHash {
			if leafHash.IsZero() {
				return nil
			}
			return &smtNode{
				hash:     hashUpSingle(keyHash, leafHash, depth),
				isLeaf:   true,
				keyHash:  keyHash,
				leafHash: leafHash,
			}
		}
		if leafHash.IsZero() {
			return n // deleting a non-existent key is a no-op
		}
		// Split shortcut leaf into a branch and re-insert both keys.
		branch := &smtNode{}
		if getBit(n.keyHash, depth) == 0 {
			branch.left = updateNode(nil, n.keyHash, n.leafHash, depth+1)
		} else {
			branch.right = updateNode(nil, n.keyHash, n.leafHash, depth+1)
		}
		return updateNode(branch, keyHash, leafHash, depth)
	}

	if getBit(keyHash, depth) == 0 {
		n.left = updateNode(n.left, keyHash, leafHash, depth+1)
	} else {
		n.right = updateNode(n.right, keyHash, leafHash, depth+1)
	}

	// Collapse back to canonical shortcut form when <= 1 leaf remains.
	if n.left == nil && n.right == nil {
		return nil
	}
	if n.left == nil && n.right.isLeaf {
		return &smtNode{
			hash:     hashUpSingle(n.right.keyHash, n.right.leafHash, depth),
			isLeaf:   true,
			keyHash:  n.right.keyHash,
			leafHash: n.right.leafHash,
		}
	}
	if n.right == nil && n.left.isLeaf {
		return &smtNode{
			hash:     hashUpSingle(n.left.keyHash, n.left.leafHash, depth),
			isLeaf:   true,
			keyHash:  n.left.keyHash,
			leafHash: n.left.leafHash,
		}
	}

	lh := nodeHash(n.left, depth+1)
	rh := nodeHash(n.right, depth+1)
	n.hash = crypto.HashDomain(crypto.DomainSMTNode, lh[:], rh[:])
	return n
}
