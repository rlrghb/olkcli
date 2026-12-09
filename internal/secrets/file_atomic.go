package secrets

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/99designs/keyring"
)

const (
	tmpDirPrefix    = ".keyring-tmp-"
	stagingLockName = ".lock"
)

var (
	errStagingLocked = errors.New("staging directory is locked by another process")
	staleStagingAge  = 5 * time.Minute
)

// openKeyring opens a keyring for cfg, wrapping the file backend so that Set
// writes to a staging directory and atomically renames into FileDir.
//
// In 99designs/keyring v1.2.2, fileKeyring.Set writes with os.WriteFile, which
// truncates the target file before writing. A crash or kill during a token
// refresh leaves an empty or partial file and forces re-authentication.
func openKeyring(cfg *keyring.Config) (keyring.Keyring, error) {
	backends := cfg.AllowedBackends
	if len(backends) == 0 {
		backends = keyring.AvailableBackends()
	}

	allowFile := false
	nonFile := make([]keyring.BackendType, 0, len(backends))
	for _, b := range backends {
		if b == keyring.FileBackend {
			allowFile = true
			continue
		}
		nonFile = append(nonFile, b)
	}

	var openErr error
	if len(nonFile) > 0 {
		sub := *cfg
		sub.AllowedBackends = nonFile
		ring, err := keyring.Open(sub)
		if err == nil {
			return ring, nil
		}
		openErr = err
	}

	if allowFile {
		return newAtomicFileKeyring(cfg)
	}
	if openErr != nil {
		return nil, openErr
	}
	return nil, keyring.ErrNoAvailImpl
}

// atomicFileKeyring wraps 99designs/keyring's FileBackend so that Set stages the
// encrypted item in a temporary directory inside FileDir, fsyncs it, and
// atomically renames it over the target file.
type atomicFileKeyring struct {
	mu              sync.Mutex
	dir             string
	passwordFunc    keyring.PromptFunc
	passwordSet     bool
	password        string
	readRing        keyring.Keyring
	beforeStageLock func(tmpDir string) error
	beforeCommit    func(dst string) error
}

func newAtomicFileKeyring(cfg *keyring.Config) (*atomicFileKeyring, error) {
	if cfg.FileDir == "" {
		return nil, fmt.Errorf("no directory provided for file keyring")
	}
	k := &atomicFileKeyring{
		dir:          cfg.FileDir,
		passwordFunc: cfg.FilePasswordFunc,
	}
	ring, err := keyring.Open(keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          cfg.FileDir,
		FilePasswordFunc: k.cachedPasswordFunc,
	})
	if err != nil {
		return nil, err
	}
	k.readRing = ring
	k.cleanupAbandonedStaging()
	return k, nil
}

func (k *atomicFileKeyring) cachedPasswordFunc(_ string) (string, error) {
	if k.passwordSet {
		return k.password, nil
	}
	if k.passwordFunc == nil {
		return "", fmt.Errorf("no file password function configured")
	}
	pwd, err := k.passwordFunc(fmt.Sprintf("Enter passphrase to unlock %q", k.dir))
	if err != nil {
		return "", err
	}
	k.password = pwd
	k.passwordSet = true
	return pwd, nil
}

// Get retrieves an item from the file keyring.
func (k *atomicFileKeyring) Get(key string) (keyring.Item, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.readRing.Get(key)
}

// GetMetadata retrieves item metadata from the file keyring.
func (k *atomicFileKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.readRing.GetMetadata(key)
}

// Set encrypts item into a temporary directory inside FileDir, fsyncs the
// resulting file, and atomically renames it into place.
func (k *atomicFileKeyring) Set(item keyring.Item) error { //nolint:gocritic // signature fixed by keyring.Keyring
	k.mu.Lock()
	defer k.mu.Unlock()

	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return fmt.Errorf("creating keyring directory: %w", err)
	}

	coordLock, err := lockStagingCoordinator(k.dir)
	if err != nil {
		return fmt.Errorf("coordinating staging directory: %w", err)
	}
	defer func() {
		_ = coordLock.Close()
	}()
	k.cleanupAbandonedStagingLocked()

	tmpDir, err := os.MkdirTemp(k.dir, tmpDirPrefix)
	if err != nil {
		return fmt.Errorf("creating staging directory: %w", err)
	}
	if k.beforeStageLock != nil {
		if err := k.beforeStageLock(tmpDir); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
	}
	lockFile, err := lockStagingDir(tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return fmt.Errorf("locking staging directory: %w", err)
	}
	defer func() {
		_ = lockFile.Close()
		_ = os.RemoveAll(tmpDir)
	}()

	staging, err := keyring.Open(keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          tmpDir,
		FilePasswordFunc: k.cachedPasswordFunc,
	})
	if err != nil {
		return fmt.Errorf("opening staging keyring: %w", err)
	}
	if err := staging.Set(item); err != nil {
		return err
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return fmt.Errorf("reading staging directory: %w", err)
	}
	var name string
	var itemCount int
	for _, e := range entries {
		if e.Name() == stagingLockName {
			continue
		}
		name = e.Name()
		itemCount++
	}
	if itemCount != 1 {
		return fmt.Errorf("unexpected staging file count: %d", itemCount)
	}

	src := filepath.Join(tmpDir, name)
	dst := filepath.Join(k.dir, name)

	if err := syncFile(src); err != nil {
		return fmt.Errorf("syncing staged keyring item: %w", err)
	}
	if k.beforeCommit != nil {
		if err := k.beforeCommit(dst); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("committing keyring item: %w", err)
	}
	syncDir(k.dir)
	return nil
}

// Remove deletes an item from the file keyring and cleans up any abandoned
// staging directories, serializing against in-flight writes.
func (k *atomicFileKeyring) Remove(key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if _, err := os.Stat(k.dir); err == nil {
		coordLock, err := lockStagingCoordinator(k.dir)
		if err != nil {
			return fmt.Errorf("coordinating keyring removal: %w", err)
		}
		defer func() {
			_ = coordLock.Close()
		}()
	}

	err := k.readRing.Remove(key)
	if _, statErr := os.Stat(k.dir); statErr == nil {
		k.cleanupAbandonedStagingLocked()
	}
	return err
}

// Keys lists all keys in the file keyring, excluding staging directories.
func (k *atomicFileKeyring) Keys() ([]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	keys, err := k.readRing.Keys()
	if err != nil {
		return nil, err
	}
	filtered := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(key, tmpDirPrefix) {
			continue
		}
		filtered = append(filtered, key)
	}
	return filtered, nil
}

func stagingCoordinatorLockPath(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	dir = filepath.Clean(dir)
	sum := sha256.Sum256([]byte(dir))
	name := fmt.Sprintf(".olk-keyring-%x.lock", sum[:8])
	return filepath.Join(filepath.Dir(dir), name)
}

func lockStagingCoordinator(dir string) (*os.File, error) {
	f, err := os.OpenFile(stagingCoordinatorLockPath(dir), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flockExclusiveBlocking(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func lockStagingDir(tmpDir string) (*os.File, error) {
	lockPath := filepath.Join(tmpDir, stagingLockName)
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryFlockExclusive(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (k *atomicFileKeyring) cleanupAbandonedStaging() {
	if _, err := os.Stat(k.dir); err != nil {
		return
	}
	coordLock, err := lockStagingCoordinator(k.dir)
	if err != nil {
		return
	}
	defer func() {
		_ = coordLock.Close()
	}()
	k.cleanupAbandonedStagingLocked()
}

func (k *atomicFileKeyring) cleanupAbandonedStagingLocked() {
	entries, err := os.ReadDir(k.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), tmpDirPrefix) {
			continue
		}
		cleanupStagingDir(filepath.Join(k.dir, entry.Name()), entry)
	}
}

func cleanupStagingDir(tmpDir string, entry os.DirEntry) {
	lockPath := filepath.Join(tmpDir, stagingLockName)
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err == nil {
		lockErr := tryFlockExclusive(f)
		_ = f.Close()
		if lockErr == nil {
			_ = os.RemoveAll(tmpDir)
			return
		}
		if errors.Is(lockErr, errStagingLocked) {
			return
		}
		// If locking is unsupported on this filesystem, fall through to age check.
	} else if !errors.Is(err, os.ErrNotExist) {
		return
	}

	info, err := entry.Info()
	if err != nil {
		return
	}
	if time.Since(info.ModTime()) >= staleStagingAge {
		_ = os.RemoveAll(tmpDir)
	}
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func syncDir(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
