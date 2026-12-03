package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// A v2 snapshot is followed by durable, checksummed events; old snapshots remain readable.
type journalRecord struct {
	Kind        string        `json:"kind"`
	Previous    string        `json:"previous"`
	Block       *Block        `json:"block,omitempty"`
	Transaction *Transaction  `json:"transaction,omitempty"`
	Pending     []Transaction `json:"pending,omitempty"`
	Snapshot    *diskState    `json:"snapshot,omitempty"`
	Checksum    string        `json:"checksum"`
}

func (r journalRecord) checksum() string { r.Checksum = ""; return hashValue(r) }

type stateJournal struct {
	path               string
	head               string
	poisoned           bool
	records            int64
	bytesSinceSnapshot int64
}

func replayPool(confirmed State, pending []Transaction) (State, error) {
	if len(pending) > MaxPending {
		return State{}, errors.New("stored transaction pool too large")
	}
	projected := cloneState(confirmed)
	for _, tx := range pending {
		if err := projected.apply(tx); err != nil {
			return State{}, err
		}
	}
	return projected, nil
}
func readJournal(path string) (diskState, *stateJournal, bool, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if os.IsNotExist(err) {
		return diskState{}, nil, false, nil
	}
	if err != nil {
		return diskState{}, nil, false, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	var raw json.RawMessage
	if err = decoder.Decode(&raw); err != nil {
		return diskState{}, nil, false, err
	}
	var saved diskState
	if err = required(raw, "version", "network", "blocks", "pending"); err != nil {
		return saved, nil, false, err
	}
	if err = decode(raw, &saved); err != nil {
		return saved, nil, false, err
	}
	if saved.Version != ProtocolVersion || saved.Network != NetworkID {
		return saved, nil, false, errors.New("incompatible state file")
	}
	confirmed, err := validateChain(saved.Blocks)
	if err != nil {
		return saved, nil, false, err
	}
	projected, err := replayPool(confirmed, saved.Pending)
	if err != nil {
		return saved, nil, false, err
	}
	journal := &stateJournal{path: path, head: hashBytes(raw)}
	lastGood := decoder.InputOffset()
	for {
		raw = nil
		err = decoder.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "unexpected EOF") {
				if e := file.Truncate(lastGood); e != nil {
					return saved, nil, false, e
				}
				if e := file.Sync(); e != nil {
					return saved, nil, false, e
				}
				break
			}
			return saved, nil, false, err
		}
		var record journalRecord
		if err = decode(raw, &record); err != nil {
			return saved, nil, false, err
		}
		if record.Previous != journal.head || record.Checksum != record.checksum() {
			return saved, nil, false, errors.New("journal checksum or sequence mismatch")
		}
		switch record.Kind {
		case "transaction":
			if record.Transaction == nil || len(saved.Pending) >= MaxPending {
				return saved, nil, false, errors.New("invalid transaction journal record")
			}
			if err = projected.apply(*record.Transaction); err != nil {
				return saved, nil, false, err
			}
			saved.Pending = append(saved.Pending, *record.Transaction)
		case "block":
			if record.Block == nil {
				return saved, nil, false, errors.New("missing journal block")
			}
			next := cloneState(confirmed)
			if err = validateNext(saved.Blocks[len(saved.Blocks)-1], *record.Block, next); err != nil {
				return saved, nil, false, err
			}
			confirmed = next
			saved.Blocks = append(saved.Blocks, *record.Block)
			projected = cloneState(confirmed)
			saved.Pending = validPool(projected, saved.Pending)
		case "pool":
			saved.Pending = append([]Transaction{}, record.Pending...)
			projected, err = replayPool(confirmed, saved.Pending)
			if err != nil {
				return saved, nil, false, err
			}
		case "checkpoint":
			if record.Snapshot == nil || record.Snapshot.Version != ProtocolVersion || record.Snapshot.Network != NetworkID {
				return saved, nil, false, errors.New("invalid checkpoint")
			}
			saved = *record.Snapshot
			confirmed, err = validateChain(saved.Blocks)
			if err != nil {
				return saved, nil, false, err
			}
			projected, err = replayPool(confirmed, saved.Pending)
			if err != nil {
				return saved, nil, false, err
			}
		default:
			return saved, nil, false, errors.New("unknown journal record")
		}
		journal.head = record.Checksum
		journal.records++
		journal.bytesSinceSnapshot += decoder.InputOffset() - lastGood
		lastGood = decoder.InputOffset()
	}
	return saved, journal, true, nil
}
func (j *stateJournal) append(record journalRecord) error {
	if j.poisoned {
		return StorageError{errors.New("journal needs restart after failed rollback")}
	}
	record.Previous = j.head
	record.Checksum = record.checksum()
	data := encode(record)
	if len(data) > 64*1024*1024 {
		return StorageError{errors.New("journal record exceeds 64 MiB limit")}
	}
	file, err := os.OpenFile(j.path, os.O_RDWR, 0600)
	if err != nil {
		return storageFailure("open journal for append", j.path, err)
	}
	defer file.Close()
	offset, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return storageFailure("seek journal end", j.path, err)
	}
	prefix := ""
	if offset > 0 {
		var last [1]byte
		if _, err = file.ReadAt(last[:], offset-1); err != nil {
			return storageFailure("read journal tail", j.path, err)
		}
		if last[0] != '\n' {
			prefix = "\n"
		}
	}
	data = append(append([]byte(prefix), data...), '\n')
	written, err := file.Write(data)
	operation := "write journal"
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		operation = "sync journal"
		err = file.Sync()
	}
	if err != nil {
		if rollback := file.Truncate(offset); rollback != nil {
			j.poisoned = true
			err = errors.Join(err, fmt.Errorf("rollback journal truncate: %w", rollback))
		} else if rollback = file.Sync(); rollback != nil {
			j.poisoned = true
			err = errors.Join(err, fmt.Errorf("rollback journal sync: %w", rollback))
		}
		return storageFailure(operation, j.path, err)
	}
	j.head = record.Checksum
	j.records++
	j.bytesSinceSnapshot += int64(len(data))
	return nil
}
