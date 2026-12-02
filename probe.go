package main

import (
	"errors"
	"flag"
	"fmt"
	"time"
)

type ProbeStatus struct {
	Version int64    `json:"version"`
	Network string   `json:"network"`
	Height  int64    `json:"height"`
	Tip     string   `json:"tip"`
	Peers   []string `json:"peers"`
	Pending int      `json:"pending"`
}

func probeNodes(peers []string) ([]ProbeStatus, error) {
	result := []ProbeStatus{}
	tip := ""
	for _, peer := range peers {
		var status ProbeStatus
		if err := requestPeer(peer+"/status", nil, &status); err != nil {
			return nil, err
		}
		if status.Version != ProtocolVersion || status.Network != NetworkID {
			return nil, errors.New("node protocol mismatch")
		}
		var genesis blockPage
		if err := requestPeer(peer+"/blocks?from=0", nil, &genesis); err != nil {
			return nil, err
		}
		if len(genesis.Blocks) == 0 || genesis.Blocks[0].Header.Hash != NewGenesisBlock().Header.Hash {
			return nil, errors.New("node genesis mismatch")
		}
		if tip == "" {
			tip = status.Tip
		} else if tip != status.Tip {
			return nil, errors.New("node tips have not converged")
		}
		result = append(result, status)
	}
	return result, nil
}
func runProbe(args []string) error {
	flags := flag.NewFlagSet("probe", flag.ContinueOnError)
	var peers peerFlags
	flags.Var(&peers, "peer", "node origin; repeat for at least two nodes")
	timeout := flags.Duration("timeout", 20*time.Second, "time allowed for convergence")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("probe timeout must be positive")
	}
	unique := map[string]bool{}
	for _, peer := range peers {
		unique[peer] = true
	}
	if len(unique) < 2 || len(unique) != len(peers) {
		return errors.New("probe requires at least two distinct node origins")
	}
	deadline := time.Now().Add(*timeout)
	var last error
	for {
		statuses, err := probeNodes(peers)
		if err == nil {
			fmt.Println(string(encode(map[string]any{"result": "PASS", "nodes": peers, "statuses": statuses})))
			return nil
		}
		last = err
		if !time.Now().Before(deadline) {
			return last
		}
		time.Sleep(100 * time.Millisecond)
	}
}
