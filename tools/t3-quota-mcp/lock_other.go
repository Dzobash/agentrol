//go:build !unix

package main

import "sync"

// On non-Unix platforms (e.g. Windows) there is no flock; fall back to an
// in-process mutex. Concurrent separate processes may then race on the cache
// file, but writes are still atomic (temp file + rename).
var processLock sync.Mutex

const crossProcessLock = false

func lockFile(string) (func(), error) {
	processLock.Lock()
	return processLock.Unlock, nil
}
