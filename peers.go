package main

import (
	"errors"
	"log"
	"time"
)

type PeerHealth struct {
	Address     string     `json:"address"`
	Status      string     `json:"status"`
	Failures    int        `json:"failures"`
	LastSuccess *time.Time `json:"last_success,omitempty"`
	NextRetry   *time.Time `json:"next_retry,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

func retryDelay(failures int) time.Duration {
	delay := time.Second
	for i := 1; i < failures && delay < time.Minute; i++ {
		delay *= 2
	}
	if delay > time.Minute {
		delay = time.Minute
	}
	return delay
}
func (n *Node) peerResult(address string, err error) {
	n.peerMu.Lock()
	defer n.peerMu.Unlock()
	if !n.peers[address] {
		return
	}
	health := n.health[address]
	previousStatus := health.Status
	health.Address = address
	now := time.Now()
	if err == nil {
		health.Status = "online"
		health.Failures = 0
		health.LastError = ""
		health.NextRetry = nil
		health.LastSuccess = &now
	} else {
		health.Status = "error"
		health.Failures++
		health.LastError = err.Error()
		if len(health.LastError) > 1024 {
			health.LastError = health.LastError[:1024]
		}
		next := now.Add(retryDelay(health.Failures))
		health.NextRetry = &next
	}
	n.health[address] = health
	n.peerDirty = true
	if err := n.savePeersLocked(err != nil || previousStatus != health.Status); err != nil {
		log.Printf("peer health persistence failed: %v", err)
	}
}
func (n *Node) canTry(address string, now time.Time) bool {
	n.peerMu.RLock()
	defer n.peerMu.RUnlock()
	health := n.health[address]
	return n.peers[address] && (health.NextRetry == nil || !now.Before(*health.NextRetry))
}
func (n *Node) PeerHealth() []PeerHealth {
	peers := n.Peers()
	n.peerMu.RLock()
	defer n.peerMu.RUnlock()
	result := []PeerHealth{}
	for _, peer := range peers {
		if !n.peers[peer] {
			continue
		}
		health := n.health[peer]
		health.Address = peer
		if health.Status == "" {
			health.Status = "unknown"
		}
		result = append(result, health)
	}
	return result
}
func (n *Node) RemovePeer(address string) error {
	address, err := peerAddress(address)
	if err != nil {
		return err
	}
	n.peerMu.Lock()
	defer n.peerMu.Unlock()
	if !n.peers[address] {
		return errors.New("peer not registered")
	}
	if len(n.removed) >= 100000 && !n.removed[address] {
		return errors.New("removed peer history limit reached")
	}
	peers := copyPeerSet(n.peers)
	removed := copyPeerSet(n.removed)
	delete(peers, address)
	removed[address] = true
	if err = n.commitPeersLocked(peers, removed); err != nil {
		return err
	}
	delete(n.health, address)
	return nil
}
