package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rlrghb/olkcli/internal/config"
	"github.com/rlrghb/olkcli/internal/msauth"
)

type memSecretsStore struct {
	data map[string]string
}

func (m *memSecretsStore) Set(k, v string) error {
	m.data[k] = v
	return nil
}

func (m *memSecretsStore) Get(k string) (string, error) {
	v, ok := m.data[k]
	if !ok {
		return "", fmt.Errorf("key %q not found", k)
	}
	return v, nil
}

func (m *memSecretsStore) Delete(k string) error {
	delete(m.data, k)
	return nil
}

func (m *memSecretsStore) Keys() ([]string, error) {
	keys := make([]string, 0, len(m.data))
	for k := range m.data {
		keys = append(keys, k)
	}
	return keys, nil
}

func TestBuildMCPServerSharesCacheAcrossBindings(t *testing.T) {
	_, bindings, err := buildMCPServer(&mcpConfig{})
	if err != nil {
		t.Fatalf("buildMCPServer: %v", err)
	}
	if len(bindings) < 2 {
		t.Fatalf("expected multiple bindings, got %d", len(bindings))
	}
	first := bindings[0].env.cache
	if first == nil {
		t.Fatal("expected buildMCPServer to initialize env.cache")
	}
	for _, b := range bindings[1:] {
		if b.env.cache != first {
			t.Fatalf("binding %q has a distinct cache pointer; want shared server cache", b.name)
		}
	}
}

func TestRunContextWithMCPCacheReusesStoreConfigAndClient(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("OLK_CONFIG_DIR", cfgDir)

	const email = "user@example.com"
	cfgData, err := json.Marshal(&config.Config{
		DefaultAccount: email,
		Clients:        map[string]config.Client{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), cfgData, 0o600); err != nil {
		t.Fatal(err)
	}

	memStore := &memSecretsStore{data: map[string]string{}}
	if err := msauth.StoreToken(memStore, email, &msauth.TokenData{
		AccessToken:  "at-cached",
		RefreshToken: "rt-cached",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	cache := &mcpCache{store: memStore}
	r1 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	r2 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}

	s1, err := r1.Store()
	if err != nil {
		t.Fatalf("r1.Store: %v", err)
	}
	s2, err := r2.Store()
	if err != nil {
		t.Fatalf("r2.Store: %v", err)
	}
	if s1 != s2 {
		t.Error("expected Store() to reuse cached store across RunContexts")
	}

	cfg1, err := r1.Config()
	if err != nil {
		t.Fatalf("r1.Config: %v", err)
	}
	cfg2, err := r2.Config()
	if err != nil {
		t.Fatalf("r2.Config: %v", err)
	}
	if cfg1 != cfg2 {
		t.Error("expected Config() to reuse cached config across RunContexts")
	}

	c1, err := r1.GraphClient()
	if err != nil {
		t.Fatalf("r1.GraphClient: %v", err)
	}
	c2, err := r2.GraphClient()
	if err != nil {
		t.Fatalf("r2.GraphClient: %v", err)
	}
	if c1 != c2 {
		t.Error("expected GraphClient() to reuse cached Graph client across RunContexts")
	}
}

func writeTestConfig(t *testing.T, defaultAccount string) {
	t.Helper()
	cfgData, err := json.Marshal(&config.Config{
		DefaultAccount: defaultAccount,
		Clients:        map[string]config.Client{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFilePath(), cfgData, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunContextWithMCPCacheObservesConfigCreatedAfterEmpty(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	const email = "alice@example.com"
	memStore := &memSecretsStore{data: map[string]string{}}
	if err := msauth.StoreToken(memStore, email, &msauth.TokenData{
		AccessToken:  "at-alice",
		RefreshToken: "rt-alice",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	cache := &mcpCache{store: memStore}
	r1 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	if _, err := r1.GraphClient(); err == nil {
		t.Fatal("expected GraphClient to fail when config does not exist yet")
	}

	// Simulate `olk auth login` creating config.json after the server started.
	writeTestConfig(t, email)

	r2 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c2, err := r2.GraphClient()
	if err != nil {
		t.Fatalf("r2.GraphClient after config created: %v", err)
	}
	if c2 == nil {
		t.Fatal("expected non-nil GraphClient after config created")
	}
}

func TestRunContextWithMCPCacheRekeysClientOnDefaultAccountChange(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	const alice = "alice@example.com"
	const bob = "bob-updated@example.com"
	memStore := &memSecretsStore{data: map[string]string{}}
	for _, acct := range []struct{ email, at string }{
		{alice, "at-alice"},
		{bob, "at-bob"},
	} {
		if err := msauth.StoreToken(memStore, acct.email, &msauth.TokenData{
			AccessToken:  acct.at,
			RefreshToken: "rt-" + acct.email,
			ExpiresAt:    time.Now().Add(45 * time.Minute),
			Email:        acct.email,
		}); err != nil {
			t.Fatal(err)
		}
	}

	writeTestConfig(t, alice)
	cache := &mcpCache{store: memStore}

	r1 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c1, err := r1.GraphClient()
	if err != nil {
		t.Fatalf("r1.GraphClient: %v", err)
	}

	// Same default account: client is reused.
	r2 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c2, err := r2.GraphClient()
	if err != nil {
		t.Fatalf("r2.GraphClient: %v", err)
	}
	if c1 != c2 {
		t.Fatal("expected GraphClient to be reused when default account is unchanged")
	}

	// Change default account in config.json.
	writeTestConfig(t, bob)

	r3 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c3, err := r3.GraphClient()
	if err != nil {
		t.Fatalf("r3.GraphClient after account change: %v", err)
	}
	if c3 == c1 {
		t.Fatal("expected a new GraphClient when default account changed")
	}

	// Subsequent call for the new default account reuses the new client.
	r4 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c4, err := r4.GraphClient()
	if err != nil {
		t.Fatalf("r4.GraphClient: %v", err)
	}
	if c4 != c3 {
		t.Fatal("expected GraphClient for new default account to be cached")
	}
}

func TestRunContextWithMCPCacheDetectsSameSizeSameTimestampConfigReplacement(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	const alice = "alice@example.com"
	const bobby = "bobby@example.com" // exact same byte length as alice
	memStore := &memSecretsStore{data: map[string]string{}}
	for _, acct := range []struct{ email, at string }{
		{alice, "at-alice"},
		{bobby, "at-bobby"},
	} {
		if err := msauth.StoreToken(memStore, acct.email, &msauth.TokenData{
			AccessToken:  acct.at,
			RefreshToken: "rt-" + acct.email,
			ExpiresAt:    time.Now().Add(45 * time.Minute),
			Email:        acct.email,
		}); err != nil {
			t.Fatal(err)
		}
	}

	writeTestConfig(t, alice)
	cfgPath := config.ConfigFilePath()
	origInfo, err := os.Lstat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	cache := &mcpCache{store: memStore}
	r1 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c1, err := r1.GraphClient()
	if err != nil {
		t.Fatalf("r1.GraphClient: %v", err)
	}

	// Replace config with a same-size file and preserve the original timestamp.
	writeTestConfig(t, bobby)
	if err := os.Chtimes(cfgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	newInfo, err := os.Lstat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if newInfo.Size() != origInfo.Size() || !newInfo.ModTime().Equal(origInfo.ModTime()) {
		t.Fatalf("test setup failed to preserve size (%d vs %d) and mtime (%v vs %v)",
			newInfo.Size(), origInfo.Size(), newInfo.ModTime(), origInfo.ModTime())
	}

	r2 := &RunContext{Ctx: context.Background(), Flags: &RootFlags{}, cache: cache}
	c2, err := r2.GraphClient()
	if err != nil {
		t.Fatalf("r2.GraphClient: %v", err)
	}
	if c2 == c1 {
		t.Fatal("expected a new GraphClient after same-size, same-timestamp config replacement")
	}
}
