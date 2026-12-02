package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestStateLeaseRejectsSecondOwnerAndReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	first, err := acquireStateLease(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := acquireStateLease(filepath.Join(filepath.Dir(path), ".", filepath.Base(path))); err == nil {
		second.Close()
		t.Fatal("second owner acquired lock")
	}
	// The node must acquire ownership before it reads or rewrites the state file.
	if err = runNode([]string{"--port", "0", "--data", path}); err == nil {
		t.Fatal("node bypassed ownership")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := acquireStateLease(path)
	if err != nil {
		t.Fatal("lock not released", err)
	}
	second.Close()
}

func TestStateLeaseProcessHelper(t *testing.T) {
	path := os.Getenv("COURSE_LOCK_TEST_PATH")
	if path == "" {
		t.Skip("subprocess helper")
	}
	lease, err := acquireStateLease(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	fmt.Println("STATE_LOCK_READY")
	var input [1]byte
	_, _ = os.Stdin.Read(input[:])
}

func TestStateLeaseReleasedAfterProcessKilled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestStateLeaseProcessHelper$")
	command.Env = append(os.Environ(), "COURSE_LOCK_TEST_PATH="+path)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			command.Process.Kill()
			command.Wait()
		}
	}()
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			if scanner.Text() == "STATE_LOCK_READY" {
				ready <- scanner.Text()
				return
			}
		}
		ready <- ""
	}()
	select {
	case message := <-ready:
		if message == "" {
			t.Fatal("helper did not acquire lock")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("helper startup timed out")
	}
	if duplicate, err := acquireStateLease(path); err == nil {
		duplicate.Close()
		t.Fatal("cross-process lock ineffective")
	}
	if err = command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	stopped = true
	lease, err := acquireStateLease(path)
	if err != nil {
		t.Fatal("crashed owner left stale lock", err)
	}
	lease.Close()
}
