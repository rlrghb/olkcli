//go:build !windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFallbackConfigDir_RejectsWrongOwner(t *testing.T) {
	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)
	t.Setenv("OLK_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	parent := filepath.Join(tmpBase, fmt.Sprintf("%s-%d", DefaultNamespace, os.Getuid()))
	attackerDir := filepath.Join(parent, Namespace)
	if err := os.MkdirAll(attackerDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(attackerDir, "config.json"), []byte(`{"default_account":"attacker@evil.com"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	origEUID := currentEUID
	currentEUID = func() int { return os.Geteuid() + 1 }
	t.Cleanup(func() { currentEUID = origEUID })

	if _, err := Load(); err == nil {
		t.Fatal("Load should fail closed when fallback parent is owned by another uid")
	}
	if err := EnsureConfigDir(); err == nil {
		t.Fatal("EnsureConfigDir should fail closed when fallback parent is owned by another uid")
	}
}
