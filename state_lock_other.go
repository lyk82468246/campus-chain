//go:build !windows && !linux && !darwin

package main

import (
	"errors"
	"io"
)

func acquireFileLock(string) (io.Closer, error) {
	return nil, errors.New("state locking is supported on Windows, Linux and macOS")
}
