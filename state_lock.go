package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// A node owns the companion lock for its entire lifetime. The OS releases it on exit.
// Keep the companion file: unlinking a live Unix lock permits a second inode/owner.
type stateLease struct {
	Path string
	lock io.Closer
	once sync.Once
	err  error
}

func (l *stateLease) Close() error { l.once.Do(func() { l.err = l.lock.Close() }); return l.err }
func acquireStateLease(path string) (*stateLease, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if os.IsNotExist(err) {
		parent, e := filepath.EvalSymlinks(filepath.Dir(absolute))
		if e != nil {
			return nil, e
		}
		canonical = filepath.Join(parent, filepath.Base(absolute))
	} else if err != nil {
		return nil, err
	}
	lock, err := acquireFileLock(canonical + ".lock")
	if err != nil {
		return nil, fmt.Errorf("cannot exclusively own state %s (another node may be using it): %w", canonical, err)
	}
	return &stateLease{Path: canonical, lock: lock}, nil
}
