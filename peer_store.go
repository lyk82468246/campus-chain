package main

import (
	"errors"
	"os"
	"sort"
	"time"
)

type peerSettings struct {
	Version int          `json:"version"`
	Network string       `json:"network"`
	Peers   []string     `json:"peers"`
	Removed []string     `json:"removed"`
	Health  []PeerHealth `json:"health"`
}

func copyPeerSet(source map[string]bool) map[string]bool {
	result := map[string]bool{}
	for key, value := range source {
		result[key] = value
	}
	return result
}
func (n *Node) settingsLocked(peers, removed map[string]bool, health map[string]PeerHealth) peerSettings {
	settings := peerSettings{Version: 1, Network: NetworkID, Peers: []string{}, Removed: []string{}, Health: []PeerHealth{}}
	for peer := range peers {
		settings.Peers = append(settings.Peers, peer)
	}
	for peer := range removed {
		settings.Removed = append(settings.Removed, peer)
	}
	sort.Strings(settings.Peers)
	sort.Strings(settings.Removed)
	for _, peer := range settings.Peers {
		if entry, ok := health[peer]; ok {
			settings.Health = append(settings.Health, entry)
		}
	}
	return settings
}
func (n *Node) savePeersLocked(force bool) error {
	if n.peerPath == "" {
		return nil
	}
	if !force && (!n.peerDirty || time.Since(n.lastPeerSave) < 5*time.Second) {
		return nil
	}
	if err := writeAtomicJSON(n.peerPath, n.settingsLocked(n.peers, n.removed, n.health)); err != nil {
		return err
	}
	n.lastPeerSave = time.Now()
	n.peerDirty = false
	return nil
}
func (n *Node) commitPeersLocked(peers, removed map[string]bool) error {
	if n.peerPath != "" {
		if err := writeAtomicJSON(n.peerPath, n.settingsLocked(peers, removed, n.health)); err != nil {
			return err
		}
		n.lastPeerSave = time.Now()
		n.peerDirty = false
	}
	n.peers = peers
	n.removed = removed
	return nil
}
func (n *Node) loadPeers() error {
	if n.peerPath == "" {
		return nil
	}
	data, err := os.ReadFile(n.peerPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var settings peerSettings
	if err = required(data, "version", "network", "peers", "removed", "health"); err != nil {
		return err
	}
	if err = decode(data, &settings); err != nil {
		return err
	}
	if settings.Version != 1 || settings.Network != NetworkID || len(settings.Peers) > maxPeers || len(settings.Removed) > 100000 {
		return errors.New("invalid persisted peer configuration")
	}
	for _, address := range settings.Removed {
		canonical, e := peerAddress(address)
		if e != nil || canonical != address {
			return errors.New("invalid persisted removed peer")
		}
		n.removed[address] = true
	}
	for _, address := range settings.Peers {
		canonical, e := peerAddress(address)
		if e != nil || canonical != address || n.removed[address] {
			return errors.New("invalid persisted active peer")
		}
		if address != n.self {
			n.peers[address] = true
		}
	}
	for _, health := range settings.Health {
		if health.Address == n.self {
			continue
		}
		if !n.peers[health.Address] || health.Failures < 0 {
			return errors.New("invalid persisted peer health")
		}
		health.Status = "unknown"
		if health.NextRetry != nil && health.NextRetry.After(time.Now().Add(time.Minute)) {
			next := time.Now().Add(time.Minute)
			health.NextRetry = &next
		}
		n.health[health.Address] = health
	}
	return nil
}
func (n *Node) FlushPeers() error {
	n.peerMu.Lock()
	defer n.peerMu.Unlock()
	return n.savePeersLocked(true)
}
