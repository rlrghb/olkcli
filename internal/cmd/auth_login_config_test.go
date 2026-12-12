package cmd

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rlrghb/olkcli/internal/config"
	"github.com/rlrghb/olkcli/internal/msauth"
)

func seedAliceAccount(t *testing.T, memStore *memSecretsStore) {
	t.Helper()
	const alice = "alice@example.com"
	if err := config.EnsureConfigDir(); err != nil {
		t.Fatalf("EnsureConfigDir: %v", err)
	}
	if err := msauth.StoreToken(memStore, alice, &msauth.TokenData{
		AccessToken:  "at-alice",
		RefreshToken: "rt-alice",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        alice,
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}
	acctFile := filepath.Join(config.AccountsDir(), alice+".json")
	if err := os.WriteFile(acctFile, []byte(`{"email":"`+alice+`"}`), 0o600); err != nil {
		t.Fatalf("WriteFile account: %v", err)
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.SetClient(alice, config.Client{
			ClientID: config.DefaultClientID,
			TenantID: config.DefaultTenantID,
		})
		cfg.SetDefaultAccount(alice)
		return nil
	}); err != nil {
		t.Fatalf("seed config.Update: %v", err)
	}
}

func TestLoginLogoutInterleaving_SetsDefault(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)

	memStore := &memSecretsStore{data: map[string]string{}}
	seedAliceAccount(t, memStore)

	// Simulate Bob's login starting while Alice is still the default account,
	// then Alice logging out before Bob's locked config update runs.
	preLogoutCfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if preLogoutCfg.GetDefaultAccount() != "alice@example.com" {
		t.Fatalf("pre-logout DefaultAccount = %q, want alice@example.com", preLogoutCfg.GetDefaultAccount())
	}

	logoutCtx := &RunContext{
		Ctx:   context.Background(),
		Flags: &RootFlags{},
		store: memStore,
	}
	if err := (&AuthLogoutCmd{Email: "alice@example.com"}).Run(logoutCtx); err != nil {
		t.Fatalf("AuthLogoutCmd.Run: %v", err)
	}

	if err := saveLoginConfig("bob@example.com", config.DefaultClientID, config.DefaultTenantID); err != nil {
		t.Fatalf("saveLoginConfig: %v", err)
	}

	final, err := config.Load()
	if err != nil {
		t.Fatalf("final Load: %v", err)
	}
	if final.GetDefaultAccount() != "bob@example.com" {
		t.Errorf("DefaultAccount = %q, want bob@example.com", final.GetDefaultAccount())
	}
	if _, ok := final.Clients["alice@example.com"]; ok {
		t.Errorf("alice@example.com should be removed from Clients")
	}
	if _, ok := final.Clients["bob@example.com"]; !ok {
		t.Errorf("bob@example.com should be present in Clients")
	}
}

func TestLoginLogoutInterleaving_Concurrent(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)

	memStore := &memSecretsStore{data: map[string]string{}}
	seedAliceAccount(t, memStore)

	logoutCtx := &RunContext{
		Ctx:   context.Background(),
		Flags: &RootFlags{},
		store: memStore,
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- (&AuthLogoutCmd{Email: "alice@example.com"}).Run(logoutCtx)
	}()
	go func() {
		defer wg.Done()
		errs <- saveLoginConfig("bob@example.com", config.DefaultClientID, config.DefaultTenantID)
	}()
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent login/logout error: %v", err)
		}
	}

	final, err := config.Load()
	if err != nil {
		t.Fatalf("final Load: %v", err)
	}
	if _, ok := final.Clients["alice@example.com"]; ok {
		t.Errorf("alice@example.com should be removed from Clients")
	}
	if _, ok := final.Clients["bob@example.com"]; !ok {
		t.Errorf("bob@example.com should be present in Clients")
	}
	if def := final.GetDefaultAccount(); def != "" && def != "bob@example.com" {
		t.Errorf("DefaultAccount = %q, want bob@example.com or empty", def)
	}
}
