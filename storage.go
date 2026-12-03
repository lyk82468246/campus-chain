package main

import (
	"fmt"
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
func storageFailure(operation, path string, err error) error {
	return StorageError{fmt.Errorf("%s %q: %w", operation, path, err)}
}
func saveState(path string, blocks []Block, pending []Transaction) error {
	return writeAtomicJSON(path, diskState{ProtocolVersion, NetworkID, blocks, pending})
}

func writeAtomicJSON(path string, value any) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return storageFailure("create directory", filepath.Dir(path), err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".course-state-*.tmp")
	if err != nil {
		return storageFailure("create snapshot temporary file", path, err)
	}
	defer os.Remove(f.Name())
	data := encode(value)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return storageFailure("write snapshot", path, err)
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return storageFailure("sync snapshot", path, err)
	}
	if err = f.Close(); err != nil {
		return storageFailure("close snapshot", path, err)
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return storageFailure("replace snapshot", path, err)
	}
	return nil
}
func loadState(path string) (diskState, bool, error) {
	state, _, exists, err := readJournal(path)
	return state, exists, err
}
