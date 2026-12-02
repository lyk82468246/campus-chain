package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed explorer.html
var explorer []byte

var client = &http.Client{Timeout: 5 * time.Second}

func request(url string, value any, target any) error {
	method := "GET"
	var body io.Reader
	if value != nil {
		method = "POST"
		body = bytes.NewReader(canonical(value))
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024+1))
	if err != nil {
		return err
	}
	if len(data) > 8*1024*1024 {
		return errors.New("response too large")
	}
	if response.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", response.StatusCode, data)
	}
	return strictJSON(data, target)
}

type peersFlag []string

func (p *peersFlag) String() string     { return strings.Join(*p, ",") }
func (p *peersFlag) Set(v string) error { *p = append(*p, strings.TrimRight(v, "/")); return nil }

type Node struct {
	chain    *Chain
	peers    []string
	interval float64
	syncMu   sync.Mutex
}

func (n *Node) synchronize() (bool, error) {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	adopted := false
	for _, peer := range n.peers {
		var blocks []Block
		if request(peer+"/chain", nil, &blocks) == nil {
			ok, err := n.chain.adopt(blocks)
			if err != nil {
				var storage StorageError
				if errors.As(err, &storage) {
					return adopted, err
				}
				log.Print(err)
			}
			adopted = adopted || ok
		}
	}
	return adopted, nil
}
func (n *Node) broadcast(path string, value any) {
	for _, peer := range n.peers {
		var result map[string]any
		_ = request(peer+path, value, &result)
	}
}
func reply(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
func (n *Node) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if r.Method == "GET" {
		switch {
		case path == "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(explorer)
		case path == "/status":
			blocks := n.chain.snapshot()
			reply(w, 200, map[string]any{"height": len(blocks) - 1, "tip": hash(blocks[len(blocks)-1]), "difficulty": difficulty, "reward": reward, "peers": n.peers})
		case path == "/chain":
			reply(w, 200, n.chain.snapshot())
		case path == "/pending":
			n.chain.mu.Lock()
			pending := append([]Transaction{}, n.chain.Pending...)
			n.chain.mu.Unlock()
			reply(w, 200, pending)
		case path == "/explorer":
			n.chain.mu.Lock()
			blocks := clone(n.chain.Blocks)
			pending := append([]Transaction{}, n.chain.Pending...)
			n.chain.mu.Unlock()
			decorated := []map[string]any{}
			for _, b := range blocks {
				var obj map[string]any
				_ = strictJSON(canonical(b), &obj)
				obj["hash"] = hash(b)
				decorated = append(decorated, obj)
			}
			reply(w, 200, map[string]any{"blocks": decorated, "pending": pending, "peers": n.peers, "difficulty": difficulty, "reward": reward, "sync_interval": n.interval})
		case strings.HasPrefix(path, "/accounts/"):
			reply(w, 200, n.chain.account(strings.TrimPrefix(path, "/accounts/")))
		default:
			reply(w, 404, map[string]string{"error": "not found"})
		}
		return
	}
	if r.Method != "POST" {
		reply(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*1024*1024))
	if err != nil {
		reply(w, 400, map[string]string{"error": "request too large"})
		return
	}
	var result any
	code := 200
	switch path {
	case "/transactions", "/receive-transaction":
		var tx Transaction
		err = strictJSON(data, &tx)
		if err == nil {
			var id string
			id, err = n.chain.submit(tx)
			result = map[string]string{"transaction_id": id}
			code = 201
			if err == nil && path == "/transactions" {
				n.broadcast("/receive-transaction", tx)
			}
		}
	case "/mine":
		var value struct {
			Miner string `json:"miner"`
		}
		err = strictJSON(data, &value)
		if err == nil {
			result, err = n.chain.mine(value.Miner)
			code = 201
			if err == nil {
				n.broadcast("/receive-chain", n.chain.snapshot())
			}
		}
	case "/receive-chain":
		var blocks []Block
		err = strictJSON(data, &blocks)
		if err == nil {
			var ok bool
			ok, err = n.chain.adopt(blocks)
			result = map[string]bool{"adopted": ok}
		}
	case "/sync":
		var value map[string]any
		err = strictJSON(data, &value)
		if err == nil {
			var ok bool
			ok, err = n.synchronize()
			result = map[string]any{"adopted": ok, "height": len(n.chain.snapshot()) - 1}
		}
	default:
		reply(w, 404, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		code = 400
		var storage StorageError
		if errors.As(err, &storage) {
			code = 503
		}
		reply(w, code, map[string]string{"error": err.Error()})
		return
	}
	reply(w, code, result)
}
func run(args []string) error {
	command := "node"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	if command == "node" {
		port := flags.Int("port", 9001, "local node port")
		data := flags.String("data", "data/go-node.json", "JSON chain file")
		interval := flags.Float64("sync-interval", 3, "automatic sync seconds; 0 disables")
		var peers peersFlag
		flags.Var(&peers, "peer", "neighbor URL; repeatable")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if !(*interval >= 0 && *interval <= 3600) {
			return errors.New("invalid sync interval")
		}
		chain, err := newChain(*data)
		if err != nil {
			return err
		}
		n := &Node{chain: chain, peers: append([]string{}, peers...), interval: *interval}
		done := make(chan struct{})
		defer close(done)
		if *interval > 0 {
			go func() {
				timer := time.NewTicker(time.Duration(*interval * float64(time.Second)))
				defer timer.Stop()
				for {
					select {
					case <-done:
						return
					case <-timer.C:
						if _, err := n.synchronize(); err != nil {
							log.Print(err)
						}
					}
				}
			}()
		}
		server := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", *port), Handler: n, ReadHeaderTimeout: 5 * time.Second}
		log.Printf("Go Campus Chain on http://%s", server.Addr)
		return server.ListenAndServe()
	}
	node := flags.String("node", "http://127.0.0.1:9001", "node URL")
	file := flags.String("file", "wallets/go-wallet.json", "wallet file")
	address := flags.String("address", "", "account or mining reward address")
	to := flags.String("to", "", "recipient")
	amount := flags.Int64("amount", 0, "transfer amount")
	if err := flags.Parse(args); err != nil {
		return err
	}
	var result any
	switch command {
	case "wallet":
		wallet, err := newWallet()
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(*file), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(*file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		err = json.NewEncoder(f).Encode(wallet)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		result = map[string]string{"address": wallet.Address, "saved_to": *file}
	case "send":
		raw, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		var wallet Wallet
		if err = strictJSON(raw, &wallet); err != nil {
			return err
		}
		var account Account
		if err = request(*node+"/accounts/"+wallet.Address, nil, &account); err != nil {
			return err
		}
		tx, err := sign(wallet.PrivateKey, *to, *amount, account.NextNonce)
		if err != nil {
			return err
		}
		if tx.Sender != wallet.Address {
			return errors.New("wallet address does not match private key")
		}
		if err = request(*node+"/transactions", tx, &result); err != nil {
			return err
		}
	case "mine":
		if err := request(*node+"/mine", map[string]string{"miner": *address}, &result); err != nil {
			return err
		}
	case "balance":
		if err := request(*node+"/accounts/"+*address, nil, &result); err != nil {
			return err
		}
	case "status", "sync":
		var body any
		if command == "sync" {
			body = map[string]any{}
		}
		if err := request(*node+"/"+command, body, &result); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown command: %s", command)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
