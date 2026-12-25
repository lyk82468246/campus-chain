package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"campus-chain/internal/chain"
	"campus-chain/internal/consensus"
	"campus-chain/internal/core"
	"campus-chain/internal/crypto"
	"campus-chain/internal/demo"
	"campus-chain/internal/p2p"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	var err error
	switch os.Args[1] {
	case "node":
		err = cmdNode(os.Args[2:])
	case "wallet":
		err = cmdWallet(os.Args[2:])
	case "send":
		err = cmdSend(os.Args[2:])
	case "mine":
		err = cmdMine(os.Args[2:])
	case "status":
		err = cmdSimpleGET(os.Args[2:], "/status")
	case "peers":
		err = cmdSimpleGET(os.Args[2:], "/peers")
	case "pending":
		err = cmdSimpleGET(os.Args[2:], "/pending")
	case "blocks":
		err = cmdBlocks(os.Args[2:])
	case "balance":
		err = cmdBalance(os.Args[2:])
	case "tx":
		err = cmdTx(os.Args[2:])
	case "add-peer":
		err = cmdAddPeer(os.Args[2:])
	case "sync":
		err = cmdSimplePOST(os.Args[2:], "/sync", nil)
	case "light":
		err = cmdLight(os.Args[2:])
	case "demo":
		err = cmdDemo(os.Args[2:])
	case "bench":
		err = cmdBench(os.Args[2:])
	default:
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`campus-chain (v3 - Hardware-Friendly & Architecture-Inspired Blockchain)

Commands:
  node      Start a full node (--p2p, --rpc, --data, --peer, --workers, --fixed-diff)
  wallet    Create a new ECDSA P-256 + Base58Check wallet (--file, --passphrase)
  send      Sign and submit a transfer transaction (--rpc, --file, --to, --amount, --fee)
  mine      Trigger Midstate SPMD Proof-of-Work mining (--rpc, --address)
  status    Query node status (--rpc)
  balance   Query account balance & nonce (--rpc, --address)
  blocks    List confirmed blocks (--rpc, --from, --limit)
  pending   List mempool transactions (--rpc)
  tx        Query transaction status (--rpc, --hash)
  peers     List connected TCP P2P peers (--rpc)
  add-peer  Connect to a TCP P2P peer (--rpc, --peer)
  sync      Trigger Headers-First & mempool sync (--rpc)
  light     Run trustless SPV Light Client (--peer, --address, --tx, --fixed-diff)
  demo      Run isolated 3-node TCP + SPV malicious-node showcase (--output)
  bench     Run reproducible microarchitectural ablation benchmarks`)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cmdNode(args []string) error {
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	p2pAddr := fs.String("p2p", "127.0.0.1:19001", "TCP P2P listen address")
	rpcAddr := fs.String("rpc", "127.0.0.1:18001", "Local HTTP JSON RPC address")
	dataDir := fs.String("data", "data/node-1", "Isolated node storage directory")
	workers := fs.Int("workers", 0, "Worker threads for PoW & Block-STM (0 = all CPU cores)")
	fixedDiff := fs.Bool("fixed-diff", false, "Use fixed genesis difficulty instead of LWMA")
	var peers multiFlag
	fs.Var(&peers, "peer", "Seed TCP P2P peer address (repeatable)")
	_ = fs.Parse(args)

	params := consensus.DefaultParams()
	params.FixedDifficulty = *fixedDiff

	bc, err := chain.New(chain.Config{DataDir: *dataDir, Params: params, Workers: *workers})
	if err != nil {
		return err
	}
	node, err := p2p.NewNode(bc, p2p.NodeConfig{
		P2PAddr:     *p2pAddr,
		RPCAddr:     *rpcAddr,
		SeedPeers:   peers,
		MineWorkers: *workers,
	})
	if err != nil {
		return err
	}
	defer node.Close()

	fmt.Printf("node listening: p2p=%s rpc=http://%s data=%s height=%d\n",
		node.P2PAddr(), node.RPCAddr(), *dataDir, bc.Height())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	fmt.Println("shutting down node...")
	return nil
}

func cmdWallet(args []string) error {
	fs := flag.NewFlagSet("wallet", flag.ExitOnError)
	file := fs.String("file", "", "Output wallet JSON file path")
	pass := fs.String("passphrase", "", "Optional AES-256-GCM encryption passphrase")
	_ = fs.Parse(args)
	if *file == "" {
		return errors.New("--file is required")
	}
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := crypto.SaveWallet(*file, kp, *pass); err != nil {
		return err
	}
	return printJSON(map[string]any{
		"file":      *file,
		"address":   kp.Address(),
		"encrypted": *pass != "",
	})
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	file := fs.String("file", "", "Sender wallet file")
	pass := fs.String("passphrase", "", "Wallet passphrase (if encrypted)")
	toStr := fs.String("to", "", "Recipient Base58Check address")
	amount := fs.Uint64("amount", 0, "Transfer amount")
	fee := fs.Uint64("fee", 10, "Transaction fee")
	nonceFlag := fs.Int64("nonce", -1, "Explicit nonce (-1 = auto-query from node)")
	_ = fs.Parse(args)

	if *file == "" || *toStr == "" || *amount == 0 {
		return errors.New("--file, --to, and positive --amount are required")
	}
	kp, err := crypto.LoadWallet(*file, *pass)
	if err != nil {
		return err
	}
	to, err := crypto.ParseAddress(*toStr)
	if err != nil {
		return err
	}

	var nonce uint64
	if *nonceFlag >= 0 {
		nonce = uint64(*nonceFlag)
	} else {
		var acc struct {
			Nonce uint64 `json:"nonce"`
		}
		if err := httpGETJSON(strings.TrimRight(*rpc, "/")+"/accounts/"+kp.Address().String(), &acc); err != nil {
			return err
		}
		nonce = acc.Nonce
	}

	tx, err := core.NewTransfer(kp, to, *amount, *fee, nonce, uint32(time.Now().Unix()))
	if err != nil {
		return err
	}
	resp, err := rpcClient.Post(strings.TrimRight(*rpc, "/")+"/tx", "application/octet-stream", bytes.NewReader(tx.MarshalBinary()))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return nil
}

func cmdMine(args []string) error {
	fs := flag.NewFlagSet("mine", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	addr := fs.String("address", "", "Miner Base58Check address")
	_ = fs.Parse(args)
	if *addr == "" {
		return errors.New("--address is required")
	}
	return postAndPrint(strings.TrimRight(*rpc, "/")+"/mine", map[string]string{"miner": *addr})
}

func cmdBalance(args []string) error {
	fs := flag.NewFlagSet("balance", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	addr := fs.String("address", "", "Account Base58Check address")
	_ = fs.Parse(args)
	if *addr == "" {
		return errors.New("--address is required")
	}
	return getAndPrint(strings.TrimRight(*rpc, "/") + "/accounts/" + *addr)
}

func cmdTx(args []string) error {
	fs := flag.NewFlagSet("tx", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	hash := fs.String("hash", "", "Transaction hash hex")
	_ = fs.Parse(args)
	if *hash == "" {
		return errors.New("--hash is required")
	}
	return getAndPrint(strings.TrimRight(*rpc, "/") + "/tx/" + *hash)
}

func cmdBlocks(args []string) error {
	fs := flag.NewFlagSet("blocks", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	from := fs.Int("from", 0, "Start height")
	limit := fs.Int("limit", 20, "Max blocks")
	_ = fs.Parse(args)
	return getAndPrint(fmt.Sprintf("%s/blocks?from=%d&limit=%d", strings.TrimRight(*rpc, "/"), *from, *limit))
}

func cmdAddPeer(args []string) error {
	fs := flag.NewFlagSet("add-peer", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	peer := fs.String("peer", "", "Target TCP P2P address (host:port)")
	_ = fs.Parse(args)
	if *peer == "" {
		return errors.New("--peer is required")
	}
	return postAndPrint(strings.TrimRight(*rpc, "/")+"/peers", map[string]string{"addr": *peer})
}

func cmdSimpleGET(args []string, path string) error {
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	_ = fs.Parse(args)
	return getAndPrint(strings.TrimRight(*rpc, "/") + path)
}

func cmdSimplePOST(args []string, path string, payload any) error {
	fs := flag.NewFlagSet("post", flag.ExitOnError)
	rpc := fs.String("rpc", "http://127.0.0.1:18001", "Node HTTP RPC URL")
	_ = fs.Parse(args)
	return postAndPrint(strings.TrimRight(*rpc, "/")+path, payload)
}

func cmdLight(args []string) error {
	fs := flag.NewFlagSet("light", flag.ExitOnError)
	peer := fs.String("peer", "127.0.0.1:19001", "Full node TCP P2P address")
	addrStr := fs.String("address", "", "Verify account balance via SMT StateProof")
	txStr := fs.String("tx", "", "Verify transaction inclusion via MerkleProof")
	fixedDiff := fs.Bool("fixed-diff", false, "Match fixed difficulty network")
	_ = fs.Parse(args)

	params := consensus.DefaultParams()
	params.FixedDifficulty = *fixedDiff
	lc := p2p.NewLightClient(params)
	added, err := lc.SyncHeaders(*peer)
	if err != nil {
		return err
	}
	out := map[string]any{
		"synced_headers": added,
		"height":         lc.Height(),
		"tip":            lc.TipHeader().Hash(),
		"state_root":     lc.TipHeader().StateRoot,
		"header_bytes":   lc.HeaderBytes,
	}
	if *addrStr != "" {
		addr, err := crypto.ParseAddress(*addrStr)
		if err != nil {
			return err
		}
		res, err := lc.VerifyAccount(*peer, addr)
		if err != nil {
			return err
		}
		out["verified_account"] = map[string]any{
			"address":     addr,
			"balance":     res.Account.Balance,
			"nonce":       res.Account.Nonce,
			"proof_bytes": res.ProofBytes,
		}
	}
	if *txStr != "" {
		h, err := crypto.HashFromHex(*txStr)
		if err != nil {
			return err
		}
		res, err := lc.VerifyTx(*peer, h)
		if err != nil {
			return err
		}
		out["verified_tx"] = map[string]any{
			"hash":          h,
			"block_height":  res.BlockHeight,
			"confirmations": res.Confirmations,
			"proof_bytes":   res.ProofBytes,
		}
	}
	return printJSON(out)
}

func cmdDemo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ExitOnError)
	output := fs.String("output", "", "Optional directory to preserve node WAL artifacts")
	_ = fs.Parse(args)
	return demo.RunShowcase(*output)
}

func cmdBench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	jsonOut := fs.String("json", "", "Optional path to save structured benchmark JSON")
	_ = fs.Parse(args)
	return demo.RunAblationBenchmarks(*jsonOut)
}

var rpcClient = &http.Client{Timeout: 60 * time.Second}

func httpGETJSON(url string, target any) error {
	resp, err := rpcClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, target)
}

func getAndPrint(url string) error {
	resp, err := rpcClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return nil
}

func postAndPrint(url string, payload any) error {
	var bodyReader io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		bodyReader = bytes.NewReader(b)
	}
	resp, err := rpcClient.Post(url, "application/json", bodyReader)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return nil
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
