package p2p

import (
	"errors"
	"math/big"
	"net"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/state"
)

var (
	ErrUntrustedHeader  = errors.New("proof references a block header not on trusted header chain")
	ErrForgedTxProof    = errors.New("forged or invalid Merkle transaction proof")
	ErrForgedStateProof = errors.New("forged or invalid SMT state proof (malicious full node detected)")
)

type lightHeaderNode struct {
	header    core.BlockHeader
	hash      crypto.Hash
	parent    *lightHeaderNode
	totalWork *big.Int
}

// LightClient is a trustless SPV light client that downloads ONLY 116-byte BlockHeaders,
// validates PoW + LWMA difficulty + Cumulative Chainwork, and cryptographically verifies
// transactions (MerkleProof) and account balances (SMT StateProof) from untrusted full nodes.
type LightClient struct {
	params     consensus.Params
	genesis    *lightHeaderNode
	tip        *lightHeaderNode
	byHash     map[crypto.Hash]*lightHeaderNode
	mainChain  []*lightHeaderNode
	HeaderBytes int64 // cumulative wire bytes of headers downloaded
}

func NewLightClient(params consensus.Params) *LightClient {
	if params.GenesisBits == 0 {
		params = consensus.DefaultParams()
	}
	gen := core.GenesisBlock(params.GenesisBits, state.EmptyRoot())
	gNode := &lightHeaderNode{
		header:    gen.Header,
		hash:      gen.Hash(),
		totalWork: big.NewInt(0),
	}
	return &LightClient{
		params:    params,
		genesis:   gNode,
		tip:       gNode,
		byHash:    map[crypto.Hash]*lightHeaderNode{gNode.hash: gNode},
		mainChain: []*lightHeaderNode{gNode},
	}
}

func (lc *LightClient) TipHeader() core.BlockHeader { return lc.tip.header }
func (lc *LightClient) Height() uint32              { return lc.tip.header.Height }
func (lc *LightClient) TotalWork() *big.Int         { return new(big.Int).Set(lc.tip.totalWork) }

func (lc *LightClient) dialPeer(peerAddr string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", peerAddr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	ver := VersionMsg{
		Version:   core.ProtocolVersion,
		Network:   core.NetworkMagic,
		Genesis:   lc.genesis.hash,
		Height:    lc.tip.header.Height,
		TotalWork: lc.tip.totalWork,
	}
	if err := WriteFrame(conn, MsgVersion, ver.MarshalBinary()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	mType, payload, err := ReadFrame(conn)
	if err != nil || mType != MsgVersion {
		_ = conn.Close()
		return nil, errors.New("light handshake failed")
	}
	remote, err := UnmarshalVersion(payload)
	if err != nil || remote.Genesis != lc.genesis.hash || remote.Network != core.NetworkMagic {
		_ = conn.Close()
		return nil, errors.New("incompatible full node")
	}
	if err := WriteFrame(conn, MsgVerAck, nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	mType, _, err = ReadFrame(conn)
	if err != nil || mType != MsgVerAck {
		_ = conn.Close()
		return nil, errors.New("light handshake failed: expected VerAck")
	}
	return conn, nil
}

func (lc *LightClient) mainHeaders() []core.BlockHeader {
	out := make([]core.BlockHeader, len(lc.mainChain))
	for i, n := range lc.mainChain {
		out[i] = n.header
	}
	return out
}

func (lc *LightClient) addHeader(h core.BlockHeader) error {
	hash := h.Hash()
	if _, exists := lc.byHash[hash]; exists {
		return nil
	}
	if h.Version != core.ProtocolVersion || h.Network != core.NetworkMagic {
		return errors.New("incompatible header version/network")
	}
	parent, ok := lc.byHash[h.PrevHash]
	if !ok {
		return errors.New("orphan header: missing parent")
	}
	if h.Height != parent.header.Height+1 || h.Timestamp < parent.header.Timestamp {
		return errors.New("invalid header height or timestamp")
	}
	if uint64(h.Timestamp) > uint64(time.Now().Unix())+uint64(chain.MaxFutureBlockDrift) {
		return chain.ErrFutureTimestamp
	}
	branchHeaders := make([]core.BlockHeader, parent.header.Height+1)
	for cur := parent; cur != nil; cur = cur.parent {
		branchHeaders[cur.header.Height] = cur.header
	}
	if h.Bits != consensus.NextRequiredBits(branchHeaders, lc.params) {
		return errors.New("header bits do not match LWMA difficulty")
	}
	if !consensus.CheckProofOfWork(hash, h.Bits) {
		return errors.New("header failed PoW verification")
	}

	work := new(big.Int).Add(parent.totalWork, consensus.BlockWork(h.Bits))
	node := &lightHeaderNode{
		header:    h,
		hash:      hash,
		parent:    parent,
		totalWork: work,
	}
	lc.byHash[hash] = node

	if work.Cmp(lc.tip.totalWork) > 0 {
		lc.tip = node
		chain := make([]*lightHeaderNode, node.header.Height+1)
		for cur := node; cur != nil; cur = cur.parent {
			chain[cur.header.Height] = cur
		}
		lc.mainChain = chain
	}
	return nil
}

// SyncHeaders downloads only 116-byte headers via BlockLocator and verifies full PoW + LWMA.
func (lc *LightClient) SyncHeaders(peerAddr string) (int, error) {
	conn, err := lc.dialPeer(peerAddr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()

	added := 0
	for {
		locator := chain.BuildBlockLocator(lc.mainHeaders())
		if err := WriteFrame(conn, MsgGetHeaders, EncodeHashes(locator)); err != nil {
			return added, err
		}
		mType, payload, err := ReadFrame(conn)
		if err != nil || mType != MsgHeaders {
			return added, errors.New("expected MsgHeaders response")
		}
		headers, err := DecodeHeaders(payload)
		if err != nil {
			return added, err
		}
		if len(headers) == 0 {
			break
		}
		lc.HeaderBytes += int64(len(headers) * core.HeaderSize)
		for _, h := range headers {
			if err := lc.addHeader(h); err != nil {
				return added, err
			}
			added++
		}
		if len(headers) < 256 {
			break
		}
	}
	return added, nil
}

type TxProofResult struct {
	BlockHash     crypto.Hash
	BlockHeight   uint32
	Confirmations uint32
	Tx            core.Transaction
	ProofBytes    int
}

// VerifyTx requests a Merkle inclusion proof from an untrusted full node and verifies it
// cryptographically against the locally synced, PoW-verified block header chain.
func (lc *LightClient) VerifyTx(peerAddr string, txHash crypto.Hash) (TxProofResult, error) {
	conn, err := lc.dialPeer(peerAddr)
	if err != nil {
		return TxProofResult{}, err
	}
	defer conn.Close()

	if err := WriteFrame(conn, MsgGetTxProof, txHash[:]); err != nil {
		return TxProofResult{}, err
	}
	mType, payload, err := ReadFrame(conn)
	if err != nil || mType != MsgTxProof {
		return TxProofResult{}, errors.New("expected MsgTxProof")
	}
	resp, err := UnmarshalTxProofResp(payload)
	if err != nil {
		return TxProofResult{}, err
	}
	if !resp.Found {
		return TxProofResult{}, chain.ErrTxNotFound
	}
	hdrHash := resp.Header.Hash()
	node, ok := lc.byHash[hdrHash]
	if !ok || int(node.header.Height) >= len(lc.mainChain) || lc.mainChain[node.header.Height] != node {
		return TxProofResult{}, ErrUntrustedHeader
	}
	if resp.Tx.Hash() != txHash {
		return TxProofResult{}, ErrForgedTxProof
	}
	if !core.VerifyMerkleProof(txHash, resp.Proof, node.header.MerkleRoot) {
		return TxProofResult{}, ErrForgedTxProof
	}
	return TxProofResult{
		BlockHash:     hdrHash,
		BlockHeight:   node.header.Height,
		Confirmations: lc.tip.header.Height - node.header.Height + 1,
		Tx:            resp.Tx,
		ProofBytes:    len(resp.Proof.MarshalBinary()),
	}, nil
}

type AccountProofResult struct {
	BlockHash   crypto.Hash
	BlockHeight uint32
	Account     state.AccountState
	ProofBytes  int
}

// VerifyAccount requests a bitmap-compressed SMT StateProof from an untrusted full node
// and verifies it against the locally trusted tip header's StateRoot.
// Any discrepancy (even +1 unit balance tampering) triggers ErrForgedStateProof.
func (lc *LightClient) VerifyAccount(peerAddr string, addr crypto.Address) (AccountProofResult, error) {
	conn, err := lc.dialPeer(peerAddr)
	if err != nil {
		return AccountProofResult{}, err
	}
	defer conn.Close()

	if err := WriteFrame(conn, MsgGetStateProof, addr[:]); err != nil {
		return AccountProofResult{}, err
	}
	mType, payload, err := ReadFrame(conn)
	if err != nil || mType != MsgStateProof {
		return AccountProofResult{}, errors.New("expected MsgStateProof")
	}
	resp, err := UnmarshalStateProofResp(payload)
	if err != nil {
		return AccountProofResult{}, err
	}
	hdrHash := resp.Header.Hash()
	node, ok := lc.byHash[hdrHash]
	if !ok || int(node.header.Height) >= len(lc.mainChain) || lc.mainChain[node.header.Height] != node {
		return AccountProofResult{}, ErrUntrustedHeader
	}
	if resp.Address != addr {
		return AccountProofResult{}, ErrForgedStateProof
	}
	if !state.VerifyStateProof(addr, resp.Account, resp.Proof, node.header.StateRoot) {
		return AccountProofResult{}, ErrForgedStateProof
	}
	return AccountProofResult{
		BlockHash:   hdrHash,
		BlockHeight: node.header.Height,
		Account:     resp.Account,
		ProofBytes:  len(resp.Proof.MarshalBinary()),
	}, nil
}
