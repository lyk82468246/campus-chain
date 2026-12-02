//go:build windows

package main

import (
	"io"
	"syscall"
)

type windowsFileLock struct{ handle syscall.Handle }

func (l windowsFileLock) Close() error { return syscall.CloseHandle(l.handle) }
func acquireFileLock(path string) (io.Closer, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// No sharing: another process cannot open or replace this companion file.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return windowsFileLock{handle}, nil
}
