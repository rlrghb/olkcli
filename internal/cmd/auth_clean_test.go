package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	// Create the epoch marker path as a directory so lockAccount succeeds
	// while InvalidateAccountEpoch fails on atomic rename (EISDIR).
	userCacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir: %v", err)
	}
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	epochPath := filepath.Join(userCacheDir, config.Namespace, "locks", hex.EncodeToString(sum[:16])+".epoch")
	if err := os.MkdirAll(epochPath, 0o700); err != nil {
		t.Fatal(err)
	}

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

	// Remove the blocking directory and retry cleanup: because the token was
	// kept in the store on epoch failure, retrying cleans it up and
	// invalidates the previously cached credential.
	if err := os.Remove(epochPath); err != nil {
		t.Fatal(err)
	}
	if err := (&AuthCleanCmd{}).Run(runCtx); err != nil {
		t.Fatalf("retry AuthCleanCmd.Run after fixing epoch path: %v", err)
	}
	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected previously cached credential to fail after recovery cleanup")
	}
}
