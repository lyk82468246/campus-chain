package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type peerFlags []string

func (p *peerFlags) String() string { return strings.Join(*p, ",") }
func (p *peerFlags) Set(value string) error {
	address, err := peerAddress(value)
	if err == nil {
		*p = append(*p, address)
	}
	return err
}

func runNode(args []string) error {
	flags := flag.NewFlagSet("node", flag.ContinueOnError)
	host := flags.String("host", "127.0.0.1", "listening interface")
	port := flags.Int("port", 9001, "listening port")
	advertise := flags.String("advertise", "", "reachable http://host:port for handshake")
	data := flags.String("data", "", "state file; default data/course-v2/node-<port>.json")
	interval := flags.Duration("sync-interval", 3*time.Second, "automatic sync interval; 0 disables")
	compactRecords := flags.Int64("compact-records", DefaultCompactRecords, "compact before next append after this many events; 0 disables")
	compactBytes := flags.Int64("compact-bytes", DefaultCompactBytes, "compact after this many journal bytes; 0 disables")
	var peers peerFlags
	flags.Var(&peers, "peer", "initial peer; repeatable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *interval < 0 || (*interval > 0 && *interval < time.Millisecond) {
		return errors.New("sync interval must be zero or at least 1ms")
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(*host, strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	self := *advertise
	if self == "" {
		self = "http://" + listener.Addr().String()
	}
	self, err = peerAddress(self)
	if err != nil {
		return err
	}
	if *data == "" {
		*data = filepath.Join("data", "course-v2", fmt.Sprintf("node-%d.json", listener.Addr().(*net.TCPAddr).Port))
	}
	lease, err := acquireStateLease(*data)
	if err != nil {
		return err
	}
	defer lease.Close()
	*data = lease.Path
	chain, err := NewBlockchain(*data)
	if err != nil {
		return err
	}
	if err = chain.SetCompaction(*compactRecords, *compactBytes); err != nil {
		return err
	}
	node, err := NewNode(chain, self, peers)
	if err != nil {
		return err
	}
	defer node.mining.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	syncDone := make(chan struct{})
	go func() { defer close(syncDone); node.autoSync(ctx, *interval) }()
	server := &http.Server{Handler: node, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		node.mining.Close()
		// Ownership must outlive every handler that can save state.
		_ = server.Shutdown(context.Background())
	}()
	log.Printf("Course chain v%d: %s; state=%s", ProtocolVersion, self, *data)
	err = server.Serve(listener)
	cancel()
	<-shutdownDone
	<-syncDone
	if closeErr := node.Close(); closeErr != nil {
		return closeErr
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func run(args []string) error {
	if len(args) == 0 {
		return errors.New("commands: node, wallet, send, mine, mine-start, mine-status, mine-cancel, mining-jobs, compact, balance, status, blocks, pending, peers, peer-health, add-peer, remove-peer, tx, history, sync, probe, demo")
	}
	command := args[0]
	args = args[1:]
	if command == "node" {
		return runNode(args)
	}
	if command == "demo" {
		return runDemo(args)
	}
	if command == "probe" {
		return runProbe(args)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	node := flags.String("node", "http://127.0.0.1:9001", "node origin")
	file := flags.String("file", "wallets/course-wallet.json", "wallet file")
	address := flags.String("address", "", "account or reward address")
	to := flags.String("to", "", "recipient")
	amount := flags.Int64("amount", 0, "integer transfer amount")
	peer := flags.String("peer", "", "peer origin")
	offset := flags.Int("from", 0, "block page start")
	hash := flags.String("hash", "", "transaction hash")
	historyOffset := flags.Int("offset", 0, "history page offset")
	limit := flags.Int("limit", 50, "history page limit, maximum 100")
	jobID := flags.String("job", "", "mining job id")
	timeout := flags.Duration("timeout", 30*time.Second, "mine/compact request timeout")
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
		_, err = f.Write(encode(wallet))
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		result = map[string]string{"address": wallet.Address, "saved_to": *file}
	case "send":
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		var wallet Wallet
		if err = decode(data, &wallet); err != nil {
			return err
		}
		var account Account
		if err = requestPeer(*node+"/accounts/"+wallet.Address, nil, &account); err != nil {
			return err
		}
		tx, err := newTransfer(wallet, *to, *amount, account.NextNonce)
		if err != nil {
			return err
		}
		if err = requestPeer(*node+"/transactions", tx, &result); err != nil {
			return err
		}
	case "mine":
		if *timeout <= 0 {
			return errors.New("timeout must be positive")
		}
		root, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(root, *timeout)
		defer cancel()
		if err := requestJSON(ctx, &http.Client{Timeout: *timeout}, *node+"/mine", map[string]string{"miner": *address}, &result); err != nil {
			return err
		}
	case "mine-start":
		if err := requestPeer(*node+"/mining", map[string]string{"miner": *address}, &result); err != nil {
			return err
		}
	case "mine-status":
		if err := requestPeer(*node+"/mining/"+*jobID, nil, &result); err != nil {
			return err
		}
	case "mine-cancel":
		if err := requestPeer(*node+"/mining/"+*jobID+"/cancel", struct{}{}, &result); err != nil {
			return err
		}
	case "mining-jobs":
		if err := requestPeer(*node+"/mining", nil, &result); err != nil {
			return err
		}
	case "compact":
		if *timeout <= 0 {
			return errors.New("timeout must be positive")
		}
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		defer cancel()
		if err := requestJSON(ctx, &http.Client{Timeout: *timeout}, *node+"/compact", struct{}{}, &result); err != nil {
			return err
		}
	case "balance":
		if err := requestPeer(*node+"/accounts/"+*address, nil, &result); err != nil {
			return err
		}
	case "blocks":
		if err := requestPeer(fmt.Sprintf("%s/blocks?from=%d", *node, *offset), nil, &result); err != nil {
			return err
		}
	case "tx":
		if err := requestPeer(*node+"/transactions/"+*hash, nil, &result); err != nil {
			return err
		}
	case "history":
		if err := requestPeer(fmt.Sprintf("%s/history/%s?offset=%d&limit=%d", *node, *address, *historyOffset, *limit), nil, &result); err != nil {
			return err
		}
	case "status", "pending", "peers", "peer-health":
		path := command
		if path == "peer-health" {
			path = "peers/health"
		}
		if path == "pending" {
			path = "transactions"
		}
		if err := requestPeer(*node+"/"+path, nil, &result); err != nil {
			return err
		}
	case "add-peer", "remove-peer":
		path := "/peers"
		if command == "remove-peer" {
			path = "/peers/remove"
		}
		if err := requestPeer(*node+path, map[string]string{"address": *peer}, &result); err != nil {
			return err
		}
	case "sync":
		if err := requestPeer(*node+"/sync", struct{}{}, &result); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown command: %s", command)
	}
	fmt.Println(string(encode(result)))
	return nil
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
