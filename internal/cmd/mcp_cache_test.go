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
	"github.com/rlrghb/olkcli/internal/secrets"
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

	// Ensure secrets.Store interface is satisfied without extra allocations.
	var _ secrets.Store = s1
}
