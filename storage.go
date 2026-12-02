package main

import (
	"errors"
	"os"
	"path/filepath"
)

type diskState struct {
	Version int64         `json:"version"`
	Network string        `json:"network"`
	Blocks  []Block       `json:"blocks"`
	Pending []Transaction `json:"pending"`
}
type StorageError struct{ Cause error }

func (e StorageError) Error() string { return "storage unavailable; state was not updated" }
func (e StorageError) Unwrap() error { return e.Cause }
func saveState(path string, blocks []Block, pending []Transaction) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return StorageError{err}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".course-state-*.tmp")
	if err != nil {
		return StorageError{err}
	}
	defer os.Remove(f.Name())
	data := encode(diskState{ProtocolVersion, NetworkID, blocks, pending})
	if _, err = f.Write(data); err != nil {
		f.Close()
		return StorageError{err}
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return StorageError{err}
	}
	if err = f.Close(); err != nil {
		return StorageError{err}
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return StorageError{err}
	}
	return nil
}
func loadState(path string) (diskState, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return diskState{}, false, nil
	}
	if err != nil {
		return diskState{}, false, err
	}
	var state diskState
	if err = required(data, "version", "network", "blocks", "pending"); err != nil {
		return state, false, err
	}
	if err = decode(data, &state); err != nil {
		return state, false, err
	}
	if state.Version != ProtocolVersion || state.Network != NetworkID {
		return state, false, errors.New("incompatible data file; use a new v2 data directory")
	}
	return state, true, nil
}
