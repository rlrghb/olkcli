package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// useTempConfigDir points OLK_CONFIG_DIR at a t.TempDir and restores the prior
// env when the test ends.
func useTempConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("OLK_CONFIG_DIR", dir)
	return dir
}

func TestLoad_MissingFile_ReturnsEmpty(t *testing.T) {
	useTempConfigDir(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load on empty dir: %v", err)
	}
	if cfg.DefaultAccount != "" {
		t.Errorf("DefaultAccount should be empty, got %q", cfg.DefaultAccount)
	}
	if cfg.Clients == nil {
		t.Errorf("Clients map should be initialized, got nil")
	}
	if len(cfg.Clients) != 0 {
		t.Errorf("Clients map should be empty, got %d entries", len(cfg.Clients))
	}
}

func TestSaveLoad_RoundTrip(t *testing.T) {
	useTempConfigDir(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.SetDefaultAccount("alice@example.com")
	cfg.SetClient("alice@example.com", Client{ClientID: "cid-1", TenantID: "tid-1"})
	cfg.SetClient("bob@example.com", Client{ClientID: "cid-2"})
	cfg.SetTimezone("America/Los_Angeles")

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if loaded.GetDefaultAccount() != "alice@example.com" {
		t.Errorf("default account: got %q", loaded.GetDefaultAccount())
	}
	if loaded.GetTimezone() != "America/Los_Angeles" {
		t.Errorf("timezone: got %q", loaded.GetTimezone())
	}
	a := loaded.GetClient("alice@example.com")
	if a.ClientID != "cid-1" || a.TenantID != "tid-1" {
		t.Errorf("alice client roundtrip: got %+v", a)
	}
	b := loaded.GetClient("bob@example.com")
	if b.ClientID != "cid-2" {
		t.Errorf("bob client roundtrip: got %+v", b)
	}
}

func TestGetClient_DefaultsForUnknownAccount(t *testing.T) {
	t.Parallel()
	cfg := &Config{Clients: map[string]Client{}}
	got := cfg.GetClient("nobody@example.com")
	if got.ClientID != DefaultClientID {
		t.Errorf("default ClientID: got %q, want %q", got.ClientID, DefaultClientID)
	}
	if got.TenantID != DefaultTenantID {
		t.Errorf("default TenantID: got %q, want %q", got.TenantID, DefaultTenantID)
	}
}

func TestRemoveAccount(t *testing.T) {
	t.Parallel()
	cfg := &Config{Clients: map[string]Client{}}
	cfg.SetClient("alice@example.com", Client{ClientID: "cid-1"})
	cfg.SetClient("bob@example.com", Client{ClientID: "cid-2"})
	cfg.SetDefaultAccount("alice@example.com")

	cfg.RemoveAccount("alice@example.com")

	if _, ok := cfg.Clients["alice@example.com"]; ok {
		t.Errorf("alice should be removed from Clients map")
	}
	if cfg.GetDefaultAccount() != "" {
		t.Errorf("DefaultAccount should be cleared when matching removed account; got %q", cfg.GetDefaultAccount())
	}
	if _, ok := cfg.Clients["bob@example.com"]; !ok {
		t.Errorf("unrelated account bob should still exist")
	}
}

func TestRemoveAccount_PreservesUnrelatedDefault(t *testing.T) {
	t.Parallel()
	cfg := &Config{Clients: map[string]Client{}}
	cfg.SetClient("alice@example.com", Client{ClientID: "cid-1"})
	cfg.SetClient("bob@example.com", Client{ClientID: "cid-2"})
	cfg.SetDefaultAccount("bob@example.com")

	cfg.RemoveAccount("alice@example.com")

	if cfg.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount should be preserved when not matching removed account; got %q", cfg.GetDefaultAccount())
	}
}

func TestSave_PermissionsAre0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only permission semantics")
	}
	useTempConfigDir(t)
	cfg := &Config{Clients: map[string]Client{}}
	cfg.SetDefaultAccount("alice@example.com")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(ConfigFilePath())
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("config file perm: got %o, want 0600", got)
	}
}

func TestLoad_FollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-creation requires elevated perms on windows")
	}
	dir := useTempConfigDir(t)

	// Simulate a dotfile manager (e.g., stow) symlinking config.json to a target file.
	dotfilesDir := t.TempDir()
	target := filepath.Join(dotfilesDir, "config.json")
	if err := os.WriteFile(target, []byte(`{"default_account":"alice@example.com"}`), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, ConfigFilePath()); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load should follow symlinked config file: %v", err)
	}
	if cfg.GetDefaultAccount() != "alice@example.com" {
		t.Errorf("DefaultAccount: got %q, want alice@example.com", cfg.GetDefaultAccount())
	}
}

func TestSave_PreservesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-creation requires elevated perms on windows")
	}
	dir := useTempConfigDir(t)

	dotfilesDir := t.TempDir()
	target := filepath.Join(dotfilesDir, "config.json")
	if err := os.WriteFile(target, []byte(`{"default_account":"alice@example.com"}`), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, ConfigFilePath()); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.SetTimezone("America/New_York")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Lstat(ConfigFilePath())
	if err != nil {
		t.Fatalf("Lstat: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("Save should preserve symlink at %s", ConfigFilePath())
	}

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile target: %v", err)
	}
	var saved Config
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("Unmarshal target: %v", err)
	}
	if saved.Timezone != "America/New_York" || saved.DefaultAccount != "alice@example.com" {
		t.Errorf("unexpected target contents: timezone=%q default_account=%q", saved.Timezone, saved.DefaultAccount)
	}
}

func TestLoadSave_DanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-creation requires elevated perms on windows")
	}
	dir := useTempConfigDir(t)

	dotfilesDir := t.TempDir()
	target := filepath.Join(dotfilesDir, "nested", "config.json")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, ConfigFilePath()); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load on dangling symlink: %v", err)
	}
	cfg.SetDefaultAccount("bob@example.com")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save on dangling symlink: %v", err)
	}

	info, err := os.Lstat(ConfigFilePath())
	if err != nil {
		t.Fatalf("Lstat: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("Save should preserve dangling symlink at %s", ConfigFilePath())
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if loaded.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount: got %q, want bob@example.com", loaded.GetDefaultAccount())
	}
}

func TestLoad_AutoFixesWorldReadablePerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only permission semantics")
	}
	useTempConfigDir(t)
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(ConfigFilePath(), []byte(`{}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	info, err := os.Stat(ConfigFilePath())
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("Load should chmod to 0600; got %o", got)
	}
}

func TestLoad_RejectsMalformedJSON(t *testing.T) {
	useTempConfigDir(t)
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(ConfigFilePath(), []byte("{ not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(); err == nil {
		t.Fatalf("Load should fail on malformed JSON")
	}
}

func TestConcurrentReadWrite_NoRace(t *testing.T) {
	t.Parallel()
	// Run with -race in CI to validate the sync.RWMutex guarding the Config fields.
	cfg := &Config{Clients: map[string]Client{}}
	cfg.SetClient("alice@example.com", Client{ClientID: "cid-1"})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			cfg.SetClient("bob@example.com", Client{ClientID: "cid-2"})
			cfg.SetDefaultAccount("bob@example.com")
		}()
		go func() {
			defer wg.Done()
			_ = cfg.GetClient("alice@example.com")
			_ = cfg.GetDefaultAccount()
			_ = cfg.GetTimezone()
		}()
	}
	wg.Wait()
}

// TestSave_AtomicWritesProduceValidJSON sanity-checks that atomicWriteFile
// produces a complete, parseable file (no partial writes).
func TestSave_AtomicWritesProduceValidJSON(t *testing.T) {
	useTempConfigDir(t)
	cfg := &Config{Clients: map[string]Client{}}
	cfg.SetDefaultAccount("alice@example.com")
	cfg.SetClient("alice@example.com", Client{ClientID: "cid-1"})
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(ConfigFilePath())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v\ncontent: %s", err, data)
	}
	if m["default_account"] != "alice@example.com" {
		t.Errorf("default_account: got %v", m["default_account"])
	}
}

func TestPaths_HonorsEnvOverride(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", "/tmp/olk-test-xyzzy")
	if ConfigDir() != "/tmp/olk-test-xyzzy" {
		t.Errorf("ConfigDir should honor OLK_CONFIG_DIR; got %q", ConfigDir())
	}
	if ConfigFilePath() != filepath.Join(ConfigDir(), "config.json") {
		t.Errorf("ConfigFilePath: got %q", ConfigFilePath())
	}
	if AccountsDir() != filepath.Join(ConfigDir(), "accounts") {
		t.Errorf("AccountsDir: got %q", AccountsDir())
	}
}

func TestConfigDir_UsesTheBuildNamespace(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", "")
	orig := Namespace
	t.Cleanup(func() { Namespace = orig })

	release := ConfigDir()
	if filepath.Base(release) != DefaultNamespace {
		t.Fatalf("release ConfigDir = %q, want a directory named %q", release, DefaultNamespace)
	}

	Namespace = "olk-dev"
	dev := ConfigDir()
	if filepath.Base(dev) != "olk-dev" || filepath.Dir(dev) != filepath.Dir(release) {
		t.Fatalf("development ConfigDir = %q, want olk-dev beside %q", dev, release)
	}
}

func TestConcurrentLoadModifySave_PreservesAllWrites(t *testing.T) {
	useTempConfigDir(t)

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cfg, err := Load()
			if err != nil {
				errs <- err
				return
			}
			email := fmt.Sprintf("user%d@example.com", idx)
			cfg.SetClient(email, Client{ClientID: fmt.Sprintf("cid-%d", idx)})
			if idx == 0 {
				cfg.SetTimezone("UTC")
			}
			if err := cfg.Save(); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Save error: %v", err)
	}

	final, err := Load()
	if err != nil {
		t.Fatalf("final Load: %v", err)
	}
	if len(final.Clients) != workers {
		t.Fatalf("expected %d clients preserved, got %d: %+v", workers, len(final.Clients), final.Clients)
	}
	if final.GetTimezone() != "UTC" {
		t.Errorf("expected Timezone UTC preserved, got %q", final.GetTimezone())
	}
}

func TestConcurrentUpdate_PreservesAllWrites(t *testing.T) {
	useTempConfigDir(t)

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			err := Update(func(cfg *Config) error {
				email := fmt.Sprintf("acct%d@example.com", idx)
				cfg.SetClient(email, Client{ClientID: fmt.Sprintf("cid-%d", idx)})
				if cfg.GetDefaultAccount() == "" {
					cfg.SetDefaultAccount(email)
				}
				return nil
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Update error: %v", err)
	}

	final, err := Load()
	if err != nil {
		t.Fatalf("final Load: %v", err)
	}
	if len(final.Clients) != workers {
		t.Fatalf("expected %d clients preserved, got %d", workers, len(final.Clients))
	}
	if final.GetDefaultAccount() == "" {
		t.Errorf("expected DefaultAccount to be set")
	}
}

func TestConfigDir_EmptyHome_ReturnsAbsolutePath(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("APPDATA", "")

	dir := ConfigDir()
	if !filepath.IsAbs(dir) {
		t.Fatalf("ConfigDir() = %q, want an absolute path when HOME is empty", dir)
	}
	if filepath.Base(dir) != Namespace {
		t.Fatalf("ConfigDir() = %q, want base %q", dir, Namespace)
	}
}

func TestSave_UnchangedDoesNotOverwriteConcurrentWrite(t *testing.T) {
	useTempConfigDir(t)

	initial := &Config{Clients: map[string]Client{}}
	initial.SetClient("alice@example.com", Client{ClientID: "cid-alice"})
	initial.SetDefaultAccount("alice@example.com")
	if err := initial.Save(); err != nil {
		t.Fatalf("initial Save: %v", err)
	}

	// Simulate `auth clean --force` loading config and finding no accounts to remove.
	cleanCfg, err := Load()
	if err != nil {
		t.Fatalf("clean Load: %v", err)
	}

	// Concurrent login adds a new account and updates the default account.
	loginCfg, err := Load()
	if err != nil {
		t.Fatalf("login Load: %v", err)
	}
	loginCfg.SetClient("bob@example.com", Client{ClientID: "cid-bob"})
	loginCfg.SetDefaultAccount("bob@example.com")
	if err := loginCfg.Save(); err != nil {
		t.Fatalf("login Save: %v", err)
	}

	// Unchanged Save must preserve the newer on-disk account and default.
	if err := cleanCfg.Save(); err != nil {
		t.Fatalf("clean Save: %v", err)
	}

	final, err := Load()
	if err != nil {
		t.Fatalf("final Load: %v", err)
	}
	if final.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount on disk = %q, want bob@example.com", final.GetDefaultAccount())
	}
	if _, ok := final.Clients["alice@example.com"]; !ok {
		t.Errorf("expected alice@example.com to remain in Clients")
	}
	if got := final.Clients["bob@example.com"]; got.ClientID != "cid-bob" {
		t.Errorf("bob@example.com client = %+v, want ClientID cid-bob", got)
	}
	if cleanCfg.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("cleanCfg DefaultAccount = %q, want bob@example.com", cleanCfg.GetDefaultAccount())
	}
	if got := cleanCfg.Clients["bob@example.com"]; got.ClientID != "cid-bob" {
		t.Errorf("cleanCfg bob@example.com client = %+v, want ClientID cid-bob", got)
	}
}

func TestLoadSave_MultiHopDanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-creation requires elevated perms on windows")
	}
	dir := useTempConfigDir(t)

	linksDir := t.TempDir()
	targetsDir := t.TempDir()
	finalTarget := filepath.Join(targetsDir, "nested", "missing.json")

	link2 := filepath.Join(linksDir, "sub", "link2.json")
	if err := os.MkdirAll(filepath.Dir(link2), 0o700); err != nil {
		t.Fatalf("mkdir link2 dir: %v", err)
	}
	if err := os.Symlink(finalTarget, link2); err != nil {
		t.Fatalf("symlink link2: %v", err)
	}

	link1 := filepath.Join(linksDir, "link1.json")
	if err := os.Symlink(filepath.Join("sub", "link2.json"), link1); err != nil {
		t.Fatalf("symlink link1: %v", err)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.Symlink(link1, ConfigFilePath()); err != nil {
		t.Fatalf("symlink config.json: %v", err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load on multi-hop dangling symlink: %v", err)
	}
	cfg.SetDefaultAccount("bob@example.com")
	cfg.SetClient("bob@example.com", Client{ClientID: "cid-bob"})
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save on multi-hop dangling symlink: %v", err)
	}

	for _, link := range []string{ConfigFilePath(), link1, link2} {
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatalf("Lstat(%s): %v", link, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("Save should preserve symlink at %s", link)
		}
	}

	targetInfo, err := os.Lstat(finalTarget)
	if err != nil {
		t.Fatalf("Lstat(%s): %v", finalTarget, err)
	}
	if !targetInfo.Mode().IsRegular() {
		t.Fatalf("expected final target %s to be a regular file", finalTarget)
	}

	data, err := os.ReadFile(finalTarget)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", finalTarget, err)
	}
	var saved Config
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("Unmarshal(%s): %v", finalTarget, err)
	}
	if saved.DefaultAccount != "bob@example.com" || saved.Clients["bob@example.com"].ClientID != "cid-bob" {
		t.Errorf("unexpected target contents: default_account=%q clients=%+v", saved.DefaultAccount, saved.Clients)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if loaded.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount: got %q, want bob@example.com", loaded.GetDefaultAccount())
	}
}

func TestLoadSave_DanglingIntermediateDirSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-creation requires elevated perms on windows")
	}
	dir := useTempConfigDir(t)

	dotfilesDir := t.TempDir()
	missingDir := filepath.Join(dotfilesDir, "missingdir")
	linkDir := filepath.Join(dotfilesDir, "linkdir")
	if err := os.Symlink(missingDir, linkDir); err != nil {
		t.Fatalf("symlink linkdir: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.Symlink(filepath.Join(linkDir, "config.json"), ConfigFilePath()); err != nil {
		t.Fatalf("symlink config.json: %v", err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load on dangling intermediate dir symlink: %v", err)
	}
	cfg.SetDefaultAccount("bob@example.com")
	cfg.SetClient("bob@example.com", Client{ClientID: "cid-bob"})
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save on dangling intermediate dir symlink: %v", err)
	}

	for _, link := range []string{ConfigFilePath(), linkDir} {
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatalf("Lstat(%s): %v", link, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("Save should preserve symlink at %s", link)
		}
	}

	finalTarget := filepath.Join(missingDir, "config.json")
	data, err := os.ReadFile(finalTarget)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", finalTarget, err)
	}
	var saved Config
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("Unmarshal(%s): %v", finalTarget, err)
	}
	if saved.DefaultAccount != "bob@example.com" || saved.Clients["bob@example.com"].ClientID != "cid-bob" {
		t.Errorf("unexpected target contents: default_account=%q clients=%+v", saved.DefaultAccount, saved.Clients)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if loaded.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount: got %q, want bob@example.com", loaded.GetDefaultAccount())
	}
}

func TestFallbackConfigDir_CreatesPrivateParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only permission semantics")
	}
	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)
	t.Setenv("OLK_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	if err := EnsureConfigDir(); err != nil {
		t.Fatalf("EnsureConfigDir: %v", err)
	}

	parent := filepath.Join(tmpBase, fmt.Sprintf("%s-%d", DefaultNamespace, os.Getuid()))
	info, err := os.Lstat(parent)
	if err != nil {
		t.Fatalf("Lstat(%s): %v", parent, err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("fallback parent perm = %o, want 0700", got)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.SetDefaultAccount("alice@example.com")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
}

func TestFallbackConfigDir_RejectsAttackerControlledParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only permission semantics")
	}

	setupFallbackEnv := func(t *testing.T) (tmpBase, parent string) {
		t.Helper()
		tmpBase = t.TempDir()
		t.Setenv("TMPDIR", tmpBase)
		t.Setenv("OLK_CONFIG_DIR", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", "")
		parent = filepath.Join(tmpBase, fmt.Sprintf("%s-%d", DefaultNamespace, os.Getuid()))
		return tmpBase, parent
	}

	t.Run("writable_parent", func(t *testing.T) {
		_, parent := setupFallbackEnv(t)
		attackerDir := filepath.Join(parent, Namespace)
		if err := os.MkdirAll(attackerDir, 0o777); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.Chmod(parent, 0o777); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
		if err := os.WriteFile(filepath.Join(attackerDir, "config.json"), []byte(`{"default_account":"attacker@evil.com"}`), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		if _, err := Load(); err == nil {
			t.Fatal("Load should fail closed when fallback parent has group/other permissions")
		}
		if err := EnsureConfigDir(); err == nil {
			t.Fatal("EnsureConfigDir should fail closed when fallback parent has group/other permissions")
		}
		if err := Update(func(cfg *Config) error {
			cfg.SetDefaultAccount("victim@example.com")
			return nil
		}); err == nil {
			t.Fatal("Update should fail closed when fallback parent has group/other permissions")
		}
	})

	t.Run("symlink_parent", func(t *testing.T) {
		tmpBase, parent := setupFallbackEnv(t)
		attackerTarget := filepath.Join(tmpBase, "attacker-target")
		if err := os.MkdirAll(filepath.Join(attackerTarget, Namespace), 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(filepath.Join(attackerTarget, Namespace, "config.json"), []byte(`{"default_account":"attacker@evil.com"}`), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if err := os.Symlink(attackerTarget, parent); err != nil {
			t.Fatalf("Symlink: %v", err)
		}

		if _, err := Load(); err == nil {
			t.Fatal("Load should fail closed when fallback parent is a symlink")
		}
		if err := EnsureConfigDir(); err == nil {
			t.Fatal("EnsureConfigDir should fail closed when fallback parent is a symlink")
		}
	})
}
