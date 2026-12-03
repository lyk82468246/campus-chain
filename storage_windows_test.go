//go:build windows

package main

import (
	"bytes"
	"errors"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestWindowsJournalSharingFailureIsLoggedAndRecoverable(t *testing.T) {
	c, miner, _ := persistentChain(t)
	node, err := NewNode(c, "http://127.0.0.1:19001", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	before, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquireFileLock(c.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()
	_, err = c.Mine(miner.Address)
	if !errors.Is(err, syscall.Errno(32)) {
		t.Fatal("expected Windows sharing violation", err)
	}
	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	defer log.SetOutput(previous)
	response := httptest.NewRecorder()
	node.ServeHTTP(response, httptest.NewRequest("POST", "/mine", strings.NewReader(string(encode(map[string]string{"miner": miner.Address})))))
	if response.Code != 503 || strings.Contains(response.Body.String(), c.path) {
		t.Fatal(response.Code, response.Body.String())
	}
	if !strings.Contains(captured.String(), "open journal for append") {
		t.Fatal("missing underlying sharing error:", captured.String())
	}
	t.Log(strings.TrimSpace(captured.String()))
	if c.Latest().Header.Height != 1 || c.journal.poisoned {
		t.Fatal("failed append changed state")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	lock = nil
	after, err := os.ReadFile(c.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed append changed disk", err)
	}
	if _, err = c.Mine(miner.Address); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewBlockchain(c.path)
	if err != nil || reloaded.Latest().Header.Height != 2 {
		t.Fatal("recovery failed", err)
	}
}

func TestWindowsSnapshotReplacementSharingFailureLeavesJournalUsable(t *testing.T) {
	c, miner, _ := persistentChain(t)
	name, err := syscall.UTF16PtrFromString(c.path)
	if err != nil {
		t.Fatal(err)
	}
	// A reader can allow reads/writes but deny deletion/replacement.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != syscall.InvalidHandle {
			_ = syscall.CloseHandle(handle)
		}
	}()
	_, err = c.Compact()
	var storage StorageError
	if !errors.As(err, &storage) || !strings.Contains(storage.Cause.Error(), "replace snapshot") {
		t.Fatal(err)
	}
	t.Log(storage.Cause)
	if _, err = c.Mine(miner.Address); err != nil {
		t.Fatal("ordinary append should still work", err)
	}
	if err = syscall.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	handle = syscall.InvalidHandle
	if _, err = c.Compact(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewBlockchain(c.path)
	if err != nil || reloaded.Latest().Header.Height != 2 {
		t.Fatal("recovery failed", err)
	}
}

func TestWindowsReadOnlyObserverSharingControlsJournalAppend(t *testing.T) {
	for _, allowWrites := range []bool{false, true} {
		name := "reader_denies_write_sharing"
		if allowWrites {
			name = "reader_allows_write_sharing"
		}
		t.Run(name, func(t *testing.T) {
			c, miner, _ := persistentChain(t)
			before, err := os.ReadFile(c.path)
			if err != nil {
				t.Fatal(err)
			}
			path, err := syscall.UTF16PtrFromString(c.path)
			if err != nil {
				t.Fatal(err)
			}
			share := uint32(syscall.FILE_SHARE_READ)
			if allowWrites {
				share |= syscall.FILE_SHARE_WRITE
			}
			handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if handle != syscall.InvalidHandle {
					_ = syscall.CloseHandle(handle)
				}
			}()
			_, err = c.Mine(miner.Address)
			if allowWrites {
				if err != nil {
					t.Fatal("compatible reader blocked append", err)
				}
			} else {
				if !errors.Is(err, syscall.Errno(32)) {
					t.Fatal("expected sharing violation", err)
				}
				var storage StorageError
				if !errors.As(err, &storage) {
					t.Fatal(err)
				}
				t.Log(storage.Cause)
				after, readErr := os.ReadFile(c.path)
				if readErr != nil || !bytes.Equal(before, after) || c.Latest().Header.Height != 1 {
					t.Fatal("failed append changed committed state", readErr)
				}
			}
			if err = syscall.CloseHandle(handle); err != nil {
				t.Fatal(err)
			}
			handle = syscall.InvalidHandle
			if !allowWrites {
				if _, err = c.Mine(miner.Address); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := NewBlockchain(c.path)
			if err != nil || reopened.Latest().Header.Height != 2 {
				t.Fatal("recovery failed", err)
			}
		})
	}
}
