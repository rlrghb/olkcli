package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// DefaultNamespace is the storage namespace of released and installed builds.
const DefaultNamespace = "olk"

// Namespace names the configuration directory and the credential-store
// entries this binary uses. Released builds keep DefaultNamespace. `make
// build` sets it at link time to "olk-dev", so a development binary keeps its
// own accounts and tokens and never reads or rewrites an installed binary's
// keychain items, which on macOS would otherwise raise Keychain prompts for
// whichever of the two builds did not create the item.
var Namespace = DefaultNamespace

func resolveConfigDir() (dir, fallbackParent string) {
	if envDir := os.Getenv("OLK_CONFIG_DIR"); envDir != "" {
		return envDir, ""
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && filepath.IsAbs(cfgDir) {
		return filepath.Join(cfgDir, Namespace), ""
	}
	if home := os.Getenv("HOME"); home != "" && filepath.IsAbs(home) {
		return filepath.Join(home, ".config", Namespace), ""
	}
	base := os.TempDir()
	if !filepath.IsAbs(base) {
		if abs, err := filepath.Abs(base); err == nil {
			base = abs
		}
	}
	if uid := os.Getuid(); uid >= 0 {
		parent := filepath.Join(base, fmt.Sprintf("%s-%d", DefaultNamespace, uid))
		return filepath.Join(parent, Namespace), parent
	}
	return filepath.Join(base, Namespace), ""
}

func ConfigDir() string {
	dir, _ := resolveConfigDir()
	return dir
}

func AccountsDir() string {
	return filepath.Join(ConfigDir(), "accounts")
}

func ConfigFilePath() string {
	return filepath.Join(ConfigDir(), "config.json")
}

func configLockPath() string {
	return filepath.Join(ConfigDir(), "config.lock")
}

func EnsureConfigDir() error {
	dir, fallbackParent := resolveConfigDir()
	if fallbackParent != "" {
		if err := ensureFallbackParent(fallbackParent); err != nil {
			return err
		}
		if err := validateFallbackDir(dir, true); err != nil {
			return err
		}
	}
	dirs := []string{dir, filepath.Join(dir, "accounts")}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		// Enforce restrictive permissions even if directory already existed
		// with weaker permissions (e.g. created by another tool or umask).
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}
