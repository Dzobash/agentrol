//go:build unix

package main

import (
	"os"
	"syscall"
	"time"
)

const crossProcessLock = true

// lockFile takes an exclusive flock on path (blocking), like the Python
// version's fcntl.flock(LOCK_EX). The returned func releases it.
func lockFile(path string) (func(), error) {
	return lockFileWithin(path, 0)
}

// A positive wait returns a nil unlock on timeout. Readers can use the
// atomically replaced snapshot without repairing or writing it.
func lockFileWithin(path string, wait time.Duration) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	deadline := time.Now().Add(wait)
	if wait > 0 {
		mode |= syscall.LOCK_NB
	}
	for {
		err = syscall.Flock(int(f.Fd()), mode)
		if wait > 0 && (err == syscall.EWOULDBLOCK || err == syscall.EINTR) {
			if time.Now().After(deadline) {
				f.Close()
				return nil, nil
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
