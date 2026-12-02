package main

import (
	"errors"
	"os"
)

const DefaultCompactRecords int64 = 1024
const DefaultCompactBytes int64 = 16 * 1024 * 1024

type CompactionResult struct {
	BeforeBytes    int64 `json:"before_bytes"`
	AfterBytes     int64 `json:"after_bytes"`
	RecordsRemoved int64 `json:"records_removed"`
	Height         int64 `json:"height"`
	Pending        int   `json:"pending"`
}

func (c *Blockchain) SetCompaction(records, bytes int64) error {
	if records < 0 || bytes < 0 {
		return errors.New("compaction thresholds must be nonnegative")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.compactRecords = records
	c.compactBytes = bytes
	return nil
}
func (c *Blockchain) shouldCompactLocked() bool {
	return c.journal != nil && ((c.compactRecords > 0 && c.journal.records >= c.compactRecords) || (c.compactBytes > 0 && c.journal.bytesSinceSnapshot >= c.compactBytes))
}
func (c *Blockchain) compactLocked() (CompactionResult, error) {
	if c.path == "" {
		return CompactionResult{}, errors.New("in-memory chain has no journal to compact")
	}
	if c.journal != nil && c.journal.poisoned {
		return CompactionResult{}, StorageError{errors.New("restart required before compacting a damaged journal")}
	}
	info, err := os.Stat(c.path)
	if err != nil {
		return CompactionResult{}, StorageError{err}
	}
	removed := int64(0)
	if c.journal != nil {
		removed = c.journal.records
	}
	snapshot := diskState{ProtocolVersion, NetworkID, c.blocks, c.pending}
	data := encode(snapshot)
	// The old journal remains authoritative until the temporary snapshot is fully
	// synced and renamed. No append can interleave while c.mu is held.
	if err = writeAtomicJSON(c.path, snapshot); err != nil {
		return CompactionResult{}, err
	}
	c.journal = &stateJournal{path: c.path, head: hashBytes(data)}
	return CompactionResult{info.Size(), int64(len(data)), removed, c.blocks[len(c.blocks)-1].Header.Height, len(c.pending)}, nil
}
func (c *Blockchain) Compact() (CompactionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.compactLocked()
}
