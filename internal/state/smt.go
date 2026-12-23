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

// smtNode is strictly immutable once constructed, enabling lock-free structural sharing
// (Copy-on-Write path copying) across every historical block state in the DAG.
type smtNode struct {
	hash     crypto.Hash
	left     *smtNode
	right    *smtNode
	isLeaf   bool
	keyHash  crypto.Hash
	leafHash crypto.Hash
	account  AccountState
}

func (n *smtNode) cloneDeep() *smtNode {
	if n == nil {
		return nil
	}
	cp := *n
	if !n.isLeaf {
		cp.left = n.left.cloneDeep()
		cp.right = n.right.cloneDeep()
	}
	return &cp
}

// SMT is a persistent, immutable 256-level Sparse Merkle Tree with shortcut leaf nodes
// and Copy-on-Write (Path-Copying) structural sharing.
//
// Updating k accounts out of N allocates only O(k log N) new nodes while sharing all
// unmodified subtrees immutably with the parent block state (zero full-tree clone).
type SMT struct {
	root  *smtNode
	count int
}

func NewSMT() *SMT {
	return &SMT{}
}

// CloneDeep performs a legacy full-tree recursive copy (kept strictly as the ablation
// baseline to quantify CoW path-copying memory and latency savings).
func (t *SMT) CloneDeep() *SMT {
	return &SMT{root: t.root.cloneDeep(), count: t.count}
}

func (t *SMT) Root() crypto.Hash {
	if t.root == nil {
		return EmptyRoot()
	}
	return t.root.hash
}

func (t *SMT) AccountCount() int {
	return t.count
}

// Get looks up an account directly in the immutable shortcut tree in O(log K) hops
// with zero locks and zero map-cloning overhead.
func (t *SMT) Get(addr crypto.Address) AccountState {
	kh := accountKeyHash(addr)
	cur := t.root
	for d := 0; d < TreeDepth && cur != nil; d++ {
		if cur.isLeaf {
			if cur.keyHash == kh {
				return cur.account
			}
			return AccountState{}
		}
		if getBit(kh, d) == 0 {
			cur = cur.left
		} else {
			cur = cur.right
		}
	}
	return AccountState{}
}

// Set updates a single account in place on this SMT handle via path copying
// (safe when the caller exclusively owns t; does not mutate any shared parent nodes).
func (t *SMT) Set(addr crypto.Address, acc AccountState) {
	kh := accountKeyHash(addr)
	lh := hashLeaf(kh, acc)
	newRoot, delta := updateNodeCoW(t.root, kh, lh, acc, 0)
	t.root = newRoot
	t.count += delta
}

// ApplyBatch updates a set of dirty accounts via immutable path copying and returns
// a new *SMT sharing all untouched subtrees with t (t is never mutated).
func (t *SMT) ApplyBatch(dirty map[crypto.Address]AccountState) *SMT {
	root := t.root
	count := t.count
	for addr, acc := range dirty {
		kh := accountKeyHash(addr)
		lh := hashLeaf(kh, acc)
		var delta int
		root, delta = updateNodeCoW(root, kh, lh, acc, 0)
		count += delta
	}
	return &SMT{root: root, count: count}
}

// ApplyBatchCoW returns a new immutable *SMT using Copy-on-Write path copying.
// When workers > 1 and len(dirty) >= 16, it partitions dirty accounts across the top 3
// key-hash prefix bits (8 independent subtrees) for lock-free parallel commitment while
// preserving 100% structural sharing with unmodified subtrees of t.
func (t *SMT) ApplyBatchCoW(dirty map[crypto.Address]AccountState, workers int) *SMT {
	if len(dirty) == 0 {
		return &SMT{root: t.root, count: t.count}
	}
	if workers <= 1 || len(dirty) < 16 {
		return t.ApplyBatch(dirty)
	}

	const (
		splitDepth = 3
		numBuckets = 1 << splitDepth // 8 independent prefix subtrees
	)

	type kv struct {
		kh  crypto.Hash
		lh  crypto.Hash
		acc AccountState
	}
	var buckets [numBuckets][]kv
	for addr, acc := range dirty {
		kh := accountKeyHash(addr)
		lh := hashLeaf(kh, acc)
		b := kh[0] >> (8 - splitDepth)
		buckets[b] = append(buckets[b], kv{kh: kh, lh: lh, acc: acc})
	}

	var subs [numBuckets]*smtNode
	splitSubtrees(t.root, 0, 0, splitDepth, &subs)

	var (
		deltas [numBuckets]int
		wg     sync.WaitGroup
		sem    = make(chan struct{}, workers)
	)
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
			var dSum int
			for _, item := range buckets[idx] {
				var d int
				node, d = updateNodeCoW(node, item.kh, item.lh, item.acc, splitDepth)
				dSum += d
			}
			subs[idx] = node
			deltas[idx] = dSum
		}(b)
	}
	wg.Wait()

	totalDelta := 0
	for _, d := range deltas {
		totalDelta += d
	}
	return &SMT{
		root:  mergeSubtrees(subs[:], 0),
		count: t.count + totalDelta,
	}
}

func nodeHash(n *smtNode, depth int) crypto.Hash {
	if n == nil {
		return defaultHashes[TreeDepth-depth]
	}
	return n.hash
}

// updateNodeCoW returns a new immutable subtree root and the active-account count delta (-1, 0, +1).
// Existing nodes are NEVER mutated in place.
func updateNodeCoW(n *smtNode, keyHash, leafHash crypto.Hash, acc AccountState, depth int) (*smtNode, int) {
	if depth == TreeDepth {
		if leafHash.IsZero() {
			if n == nil {
				return nil, 0
			}
			return nil, -1
		}
		delta := 0
		if n == nil {
			delta = 1
		}
		return &smtNode{
			hash:     leafHash,
			isLeaf:   true,
			keyHash:  keyHash,
			leafHash: leafHash,
			account:  acc,
		}, delta
	}

	if n == nil {
		if leafHash.IsZero() {
			return nil, 0
		}
		return &smtNode{
			hash:     hashUpSingle(keyHash, leafHash, depth),
			isLeaf:   true,
			keyHash:  keyHash,
			leafHash: leafHash,
			account:  acc,
		}, 1
	}

	if n.isLeaf {
		if n.keyHash == keyHash {
			if leafHash.IsZero() {
				return nil, -1
			}
			return &smtNode{
				hash:     hashUpSingle(keyHash, leafHash, depth),
				isLeaf:   true,
				keyHash:  keyHash,
				leafHash: leafHash,
				account:  acc,
			}, 0
		}
		if leafHash.IsZero() {
			return n, 0 // deleting a non-existent key is a zero-alloc no-op
		}
		// Split shortcut leaf into a new immutable branch and insert both keys.
		var left, right *smtNode
		if getBit(n.keyHash, depth) == 0 {
			left, _ = updateNodeCoW(nil, n.keyHash, n.leafHash, n.account, depth+1)
		} else {
			right, _ = updateNodeCoW(nil, n.keyHash, n.leafHash, n.account, depth+1)
		}
		branch := &smtNode{left: left, right: right}
		return updateNodeCoW(branch, keyHash, leafHash, acc, depth)
	}

	left, right := n.left, n.right
	var delta int
	if getBit(keyHash, depth) == 0 {
		left, delta = updateNodeCoW(left, keyHash, leafHash, acc, depth+1)
	} else {
		right, delta = updateNodeCoW(right, keyHash, leafHash, acc, depth+1)
	}
	return combineCanonical(left, right, depth), delta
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
			account:  n.account,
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
			account:  right.account,
		}
	}
	if right == nil && left.isLeaf {
		return &smtNode{
			hash:     hashUpSingle(left.keyHash, left.leafHash, depth),
			isLeaf:   true,
			keyHash:  left.keyHash,
			leafHash: left.leafHash,
			account:  left.account,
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
