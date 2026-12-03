package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type demoProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	log  *os.File
}

func (p *demoProcess) stop() {
	if p == nil {
		return
	}
	select {
	case <-p.done:
	default:
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	_ = p.log.Close()
}
func await(description string, check func() bool) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("timed out: " + description)
}

func expectRejected(address string, value any) error {
	var result map[string]any
	err := requestPeer(address, value, &result)
	var response PeerHTTPError
	if !errors.As(err, &response) || response.Status != 400 {
		return fmt.Errorf("expected validation HTTP 400, got %v", err)
	}
	return nil
}
func runDemo(args []string) error {
	flags := flag.NewFlagSet("demo", flag.ContinueOnError)
	output := flags.String("output", "", "new artifact directory (must not exist)")
	soak := flags.Duration("soak", 0, "additional three-process soak duration, e.g. 30s")
	interval := flags.Duration("soak-interval", 0, "minimum delay between soak mining cycles")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *soak < 0 || *interval < 0 {
		return errors.New("soak duration and interval cannot be negative")
	}
	var directory string
	var err error
	if *output == "" {
		if err = os.MkdirAll("data/course-v2/demos", 0700); err != nil {
			return err
		}
		directory, err = os.MkdirTemp("data/course-v2/demos", "run-")
	} else {
		directory, err = filepath.Abs(*output)
		if err == nil {
			err = os.Mkdir(directory, 0700)
		}
	}
	if err != nil {
		return err
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	listeners := []net.Listener{}
	urls := []string{}
	ports := []string{}
	for i := 0; i < 3; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			for _, l := range listeners {
				l.Close()
			}
			return err
		}
		listeners = append(listeners, listener)
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		ports = append(ports, port)
		urls = append(urls, "http://"+listener.Addr().String())
	}
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	processes := make([]*demoProcess, 3)
	defer func() {
		for _, process := range processes {
			process.stop()
		}
	}()
	start := func(index int) error {
		_ = listeners[index].Close()
		log, err := os.OpenFile(filepath.Join(directory, fmt.Sprintf("node-%d.log", index)), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		arguments := []string{"node", "--port", ports[index], "--data", filepath.Join(directory, fmt.Sprintf("node-%d.json", index)), "--sync-interval", "100ms"}
		// One seed is enough: handshake exchanges the remaining peers.
		peer := 0
		if index == 0 {
			peer = 1
		}
		arguments = append(arguments, "--peer", urls[peer])
		cmd := exec.Command(executable, arguments...)
		cmd.Stdout = log
		cmd.Stderr = log
		if err = cmd.Start(); err != nil {
			log.Close()
			return err
		}
		process := &demoProcess{cmd: cmd, done: make(chan struct{}), log: log}
		processes[index] = process
		go func() { process.err = cmd.Wait(); close(process.done) }()
		return await("node startup", func() bool {
			select {
			case <-process.done:
				return false
			default:
			}
			var status map[string]any
			return requestPeer(urls[index]+"/status", nil, &status) == nil
		})
	}
	steps := []map[string]any{}
	record := func(name string, details any) {
		step := map[string]any{"step": name, "details": details}
		steps = append(steps, step)
		fmt.Println(string(encode(step)))
	}
	if err = start(0); err != nil {
		return err
	}
	if err = start(1); err != nil {
		return err
	}
	alice, err := newWallet()
	if err != nil {
		return err
	}
	bob, err := newWallet()
	if err != nil {
		return err
	}
	var block Block
	if err = requestPeer(urls[0]+"/mine", map[string]string{"miner": alice.Address}, &block); err != nil {
		return err
	}
	if len(block.Transactions) != 1 || block.Transactions[0].Type != "coinbase" || block.Header.MerkleRoot != CalculateMerkleRoot(block.Transactions) {
		return errors.New("coinbase or Merkle demonstration failed")
	}
	record("explicit_coinbase_and_merkle", block.Header)
	tx, err := newTransfer(alice, bob.Address, 12, 0)
	if err != nil {
		return err
	}
	var result map[string]any
	if err = requestPeer(urls[0]+"/transactions", tx, &result); err != nil {
		return err
	}
	// Node 2 did not exist when the transfer was broadcast.
	if err = start(2); err != nil {
		return err
	}
	if err = await("late join transaction sync", func() bool {
		var pending []Transaction
		return requestPeer(urls[2]+"/transactions", nil, &pending) == nil && len(pending) == 1 && pending[0].Hash == tx.Hash
	}); err != nil {
		return err
	}
	record("late_join_pending_sync", map[string]any{"hash": tx.Hash, "node": 2})
	processes[1].stop()
	saved, exists, err := loadState(filepath.Join(directory, "node-1.json"))
	if err != nil || !exists || len(saved.Pending) != 1 {
		return errors.New("pending transaction was not persisted")
	}
	if err = start(1); err != nil {
		return err
	}
	record("restart_restores_pool", len(saved.Pending))
	if err = requestPeer(urls[1]+"/mine", map[string]string{"miner": alice.Address}, &block); err != nil {
		return err
	}
	if err = await("all nodes confirm transfer", func() bool {
		for _, url := range urls {
			var a, b Account
			if requestPeer(url+"/accounts/"+alice.Address, nil, &a) != nil || requestPeer(url+"/accounts/"+bob.Address, nil, &b) != nil || a.Balance != 88 || b.Balance != 12 {
				return false
			}
		}
		return true
	}); err != nil {
		return err
	}
	record("confirmed_transfer", map[string]int64{"alice": 88, "bob": 12})
	if err = expectRejected(urls[0]+"/transactions", tx); err != nil {
		return err
	}
	forged, err := newTransfer(alice, bob.Address, 1, 1)
	if err != nil {
		return err
	}
	forged.Value = 2
	forged.Hash = forged.CalculateHash()
	if err = expectRejected(urls[0]+"/transactions", forged); err != nil {
		return err
	}
	bad := NewBlock(block, alice.Address, nil, time.Now().Unix())
	bad.Header.MerkleRoot = hashBytes([]byte("wrong root"))
	if err = mineBlock(&bad); err != nil {
		return err
	}
	if err = expectRejected(urls[0]+"/receive-block", bad); err != nil {
		return err
	}
	bad = NewBlock(block, alice.Address, nil, time.Now().Unix())
	bad.Transactions[0].Value++
	bad.Transactions[0].Hash = bad.Transactions[0].CalculateHash()
	bad.Header.MerkleRoot = CalculateMerkleRoot(bad.Transactions)
	if err = mineBlock(&bad); err != nil {
		return err
	}
	if err = expectRejected(urls[0]+"/receive-block", bad); err != nil {
		return err
	}
	record("invalid_data_rejected", []string{"replay", "forged signature", "wrong Merkle root", "excess coinbase"})
	processes[2].stop()
	if err = requestPeer(urls[0]+"/mine", map[string]string{"miner": alice.Address}, &block); err != nil {
		return err
	}
	if err = start(2); err != nil {
		return err
	}
	if err = await("offline recovery", func() bool {
		for _, url := range urls {
			var latest Block
			if requestPeer(url+"/latest", nil, &latest) != nil || latest.Header.Hash != block.Header.Hash {
				return false
			}
		}
		return true
	}); err != nil {
		return err
	}
	record("three_node_recovery", map[string]any{"height": block.Header.Height, "tip": block.Header.Hash})
	for _, url := range urls {
		var a, b Account
		if err = requestPeer(url+"/accounts/"+alice.Address, nil, &a); err != nil {
			return err
		}
		if err = requestPeer(url+"/accounts/"+bob.Address, nil, &b); err != nil {
			return err
		}
		if a.Balance != 138 || b.Balance != 12 {
			return errors.New("final balances differ")
		}
	}
	cycles := 0
	if *soak > 0 {
		started := time.Now()
		progress, openErr := os.OpenFile(filepath.Join(directory, "soak-progress.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if openErr != nil {
			return openErr
		}
		block, cycles, err = soakNodes(urls, alice.Address, bob.Address, tx.Hash, *soak, *interval, func(cycles int, block Block) error {
			_, writeErr := fmt.Fprintln(progress, string(encode(map[string]any{"time": time.Now().UTC(), "elapsed_seconds": time.Since(started).Seconds(), "mined_blocks": cycles, "height": block.Header.Height, "tip": block.Header.Hash, "checks": "convergence_and_balances_passed"})))
			if writeErr != nil {
				return writeErr
			}
			return progress.Sync()
		})
		closeErr := progress.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		record("bounded_soak", map[string]any{"duration": time.Since(started).String(), "mined_blocks": cycles, "query_workers": 4, "height": block.Header.Height})
	}
	summary := map[string]any{"result": "PASS", "version": ProtocolVersion, "network": NetworkID, "steps": steps, "final_height": block.Header.Height, "tip": block.Header.Hash, "final_balances": map[string]int64{"alice": 138 + int64(cycles)*BlockReward, "bob": 12}}
	if err = os.WriteFile(filepath.Join(directory, "result.json"), encode(summary), 0600); err != nil {
		return err
	}
	fmt.Println(string(encode(map[string]string{"result": "PASS", "artifacts": directory})))
	return nil
}
