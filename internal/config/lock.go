package config

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

var (
	configLockWait  = 30 * time.Second
	errLocked       = errors.New("config lock held")
	inProcessSaveMu sync.Mutex
)

// lockConfig serializes config writes across goroutines in this process and
// across separate olk processes sharing the same ConfigDir.
func lockConfig() (func(), error) {
	inProcessSaveMu.Lock()

	if err := EnsureConfigDir(); err != nil {
		inProcessSaveMu.Unlock()
		return nil, err
	}

	f, err := os.OpenFile(configLockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		inProcessSaveMu.Unlock()
		return nil, fmt.Errorf("opening config lock: %w", err)
	}

	deadline := time.Now().Add(configLockWait)
	for {
		err := tryLockFile(f)
		if err == nil {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
				inProcessSaveMu.Unlock()
			}, nil
		}
		if !errors.Is(err, errLocked) {
			_ = f.Close()
			inProcessSaveMu.Unlock()
			return nil, fmt.Errorf("locking config: %w", err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			inProcessSaveMu.Unlock()
			return nil, fmt.Errorf("timed out waiting for config lock")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
