package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/rlrghb/olkcli/internal/config"
	"github.com/rlrghb/olkcli/internal/msauth"
)

func TestAuthCleanOrphanedTokenInvalidatesCachedCredential(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)

	const email = "orphan@example.com"
	memStore := &memSecretsStore{data: map[string]string{}}
	if err := msauth.StoreToken(memStore, email, &msauth.TokenData{
		AccessToken:  "at-orphan",
		RefreshToken: "rt-orphan",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	serverAuth := msauth.NewAuthenticator(memStore, config.DefaultClientID, config.DefaultTenantID)
	cred, err := serverAuth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}
	tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil || tok.Token != "at-orphan" {
		t.Fatalf("initial GetToken = (%q, %v), want (at-orphan, nil)", tok.Token, err)
	}

	// No account metadata file exists in AccountsDir, so `auth clean` takes the
	// orphaned-token cleanup path.
	runCtx := &RunContext{
		Ctx:   context.Background(),
		Flags: &RootFlags{Force: true},
		store: memStore,
	}
	if err := (&AuthCleanCmd{}).Run(runCtx); err != nil {
		t.Fatalf("AuthCleanCmd.Run: %v", err)
	}

	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected cached credential to fail after orphaned-token cleanup")
	}
}

func TestAuthCleanOrphanedTokenFailsWhenEpochWriteFails(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)

	const email = "orphan@example.com"
	memStore := &memSecretsStore{data: map[string]string{}}
	if err := msauth.StoreToken(memStore, email, &msauth.TokenData{
		AccessToken:  "at-orphan",
		RefreshToken: "rt-orphan",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	// Create and then remove account metadata so the token is orphaned.
	if err := os.MkdirAll(config.AccountsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	acctMeta := filepath.Join(config.AccountsDir(), email+".json")
	if err := os.WriteFile(acctMeta, []byte(`{"email":"`+email+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(acctMeta); err != nil {
		t.Fatal(err)
	}

	serverAuth := msauth.NewAuthenticator(memStore, config.DefaultClientID, config.DefaultTenantID)
	cred, err := serverAuth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}
	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err != nil {
		t.Fatalf("initial GetToken: %v", err)
	}

	// Point cache dirs at a regular file so InvalidateAccountEpoch fails.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", blockingFile)
	t.Setenv("HOME", blockingFile)

	runCtx := &RunContext{
		Ctx:   context.Background(),
		Flags: &RootFlags{Force: true},
		store: memStore,
	}
	err = (&AuthCleanCmd{}).Run(runCtx)
	if err == nil {
		t.Fatal("expected AuthCleanCmd.Run to report an error when epoch invalidation fails")
	}
	if !strings.Contains(err.Error(), "invalidating cached credentials") {
		t.Errorf("error = %v, want mention of invalidating cached credentials", err)
	}
	if !strings.Contains(err.Error(), "MCP server") {
		t.Errorf("error = %v, want recovery guidance mentioning MCP server", err)
	}

	// Restore a writable cache directory and retry cleanup: because the token
	// was kept in the store on epoch failure, retrying cleans it up and
	// invalidates the previously cached credential.
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("HOME", cacheDir)
	if err := (&AuthCleanCmd{}).Run(runCtx); err != nil {
		t.Fatalf("retry AuthCleanCmd.Run after fixing cache dir: %v", err)
	}
	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected previously cached credential to fail after recovery cleanup")
	}
}
