//go:build !windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

var currentEUID = os.Geteuid

func validateFallbackDir(path string, allowMissing bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		if allowMissing && os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("insecure fallback config directory %s: must not be a symlink", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("insecure fallback config directory %s: not a directory", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("insecure fallback config directory %s: permissions %o allow group/other access", path, perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if euid := currentEUID(); euid >= 0 && st.Uid != uint32(euid) {
			return fmt.Errorf("insecure fallback config directory %s: owned by uid %d, expected %d", path, st.Uid, euid)
		}
	}
	return nil
}

func ensureFallbackParent(parent string) error {
	err := os.Mkdir(parent, 0o700)
	if err == nil {
		if chmodErr := os.Chmod(parent, 0o700); chmodErr != nil {
			return chmodErr
		}
		return validateFallbackDir(parent, false)
	}
	if os.IsNotExist(err) {
		if mkErr := os.MkdirAll(filepath.Dir(parent), 0o755); mkErr != nil {
			return mkErr
		}
		err = os.Mkdir(parent, 0o700)
		if err == nil {
			if chmodErr := os.Chmod(parent, 0o700); chmodErr != nil {
				return chmodErr
			}
			return validateFallbackDir(parent, false)
		}
	}
	if os.IsExist(err) {
		return validateFallbackDir(parent, false)
	}
	return err
}
