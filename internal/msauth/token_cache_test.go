package msauth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/rlrghb/olkcli/internal/secrets"
)

type countingStore struct {
	secrets.Store
	gets atomic.Int32
	sets atomic.Int32
}

func (s *countingStore) Get(key string) (string, error) {
	s.gets.Add(1)
	return s.Store.Get(key)
}

func (s *countingStore) Set(key, value string) error {
	s.sets.Add(1)
	return s.Store.Set(key, value)
}

func TestStoreTokenPersistsAccessTokenAndExpiry(t *testing.T) {
	store := newMemStore()
	email := "user@example.com"
	exp := time.Now().Add(45 * time.Minute).UTC().Truncate(time.Second)

	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-persisted",
		RefreshToken: "rt-persisted",
		ExpiresAt:    exp,
		Email:        email,
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}

	got, err := LoadToken(store, email)
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	if got.AccessToken != "at-persisted" {
		t.Errorf("AccessToken = %q, want at-persisted", got.AccessToken)
	}
	if got.RefreshToken != "rt-persisted" {
		t.Errorf("RefreshToken = %q, want rt-persisted", got.RefreshToken)
	}
	if !got.ExpiresAt.Equal(exp) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, exp)
	}
}

func TestGetCredentialUsesPersistedAccessToken(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tokenCalls.Add(1)
		http.Error(w, "unexpected refresh", http.StatusInternalServerError)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	store := &countingStore{Store: newMemStore()}
	const email = "user@example.com"
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-valid",
		RefreshToken: "rt1",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}
	store.sets.Store(0)

	auth := NewAuthenticator(store, testClientID, testTenantID)
	cred, err := auth.GetCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCredential: %v", err)
	}
	tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil {
		t.Fatalf("GetToken: %v", err)
	}
	if tok.Token != "at-valid" {
		t.Errorf("Token = %q, want at-valid", tok.Token)
	}
	if tokenCalls.Load() != 0 {
		t.Errorf("token endpoint called %d times, want 0", tokenCalls.Load())
	}
	if store.sets.Load() != 0 {
		t.Errorf("keyring Set called %d times, want 0", store.sets.Load())
	}
}

func TestGetCredentialRefreshesWhenExpiredOrMissingAccessToken(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"at-%d","refresh_token":"rt-%d","expires_in":3600,"token_type":"Bearer"}`, n, n)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	const email = "user@example.com"
	cases := []struct {
		name string
		data TokenData
	}{
		{
			name: "expiring within margin",
			data: TokenData{AccessToken: "at-old", RefreshToken: "rt0", ExpiresAt: time.Now().Add(2 * time.Minute), Email: email},
		},
		{
			name: "empty access token with future expiry",
			data: TokenData{AccessToken: "", RefreshToken: "rt0", ExpiresAt: time.Now().Add(1 * time.Hour), Email: email},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokenCalls.Store(0)
			store := newMemStore()
			if err := StoreToken(store, email, &tc.data); err != nil {
				t.Fatal(err)
			}
			auth := NewAuthenticator(store, testClientID, testTenantID)

			cred, err := auth.GetCredential(context.Background(), email)
			if err != nil {
				t.Fatalf("GetCredential (first): %v", err)
			}
			tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
			if err != nil {
				t.Fatalf("GetToken: %v", err)
			}
			if tok.Token != "at-1" {
				t.Errorf("Token = %q, want at-1", tok.Token)
			}
			if tokenCalls.Load() != 1 {
				t.Errorf("token endpoint called %d times, want 1", tokenCalls.Load())
			}

			// Second GetCredential must reuse the newly persisted access token.
			cred2, err := auth.GetCredential(context.Background(), email)
			if err != nil {
				t.Fatalf("GetCredential (second): %v", err)
			}
			tok2, err := cred2.GetToken(context.Background(), policy.TokenRequestOptions{})
			if err != nil {
				t.Fatalf("GetToken (second): %v", err)
			}
			if tok2.Token != "at-1" {
				t.Errorf("second Token = %q, want at-1", tok2.Token)
			}
			if tokenCalls.Load() != 1 {
				t.Errorf("token endpoint called %d times after second GetCredential, want 1", tokenCalls.Load())
			}
		})
	}
}

func TestCachedTokenCredentialReusesMemoryAndRefreshesOnExpiry(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"at-refreshed-%d","refresh_token":"rt-%d","expires_in":3600,"token_type":"Bearer"}`, n, n)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	store := &countingStore{Store: newMemStore()}
	const email = "user@example.com"
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-initial",
		RefreshToken: "rt0",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	auth := NewAuthenticator(store, testClientID, testTenantID)
	cred, err := auth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}
	cached := cred.(*CachedTokenCredential)

	// Subsequent GetToken calls must be served purely from memory without touching the store.
	getsAfterInit := store.gets.Load()
	for i := 0; i < 5; i++ {
		tok, err := cached.GetToken(context.Background(), policy.TokenRequestOptions{})
		if err != nil {
			t.Fatalf("GetToken[%d]: %v", i, err)
		}
		if tok.Token != "at-initial" {
			t.Errorf("GetToken[%d] = %q, want at-initial", i, tok.Token)
		}
	}
	if store.gets.Load() != getsAfterInit {
		t.Errorf("store.Get called %d extra times on cached credential, want 0", store.gets.Load()-getsAfterInit)
	}
	if tokenCalls.Load() != 0 {
		t.Errorf("token endpoint called %d times, want 0", tokenCalls.Load())
	}

	// Simulate the in-memory and stored token approaching expiry.
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-initial",
		RefreshToken: "rt0",
		ExpiresAt:    time.Now().Add(2 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}
	cached.mu.Lock()
	cached.token.ExpiresOn = time.Now().Add(2 * time.Minute)
	cached.mu.Unlock()

	tok, err := cached.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil {
		t.Fatalf("GetToken after expiry: %v", err)
	}
	if tok.Token != "at-refreshed-1" {
		t.Errorf("refreshed Token = %q, want at-refreshed-1", tok.Token)
	}
	if tokenCalls.Load() != 1 {
		t.Errorf("token endpoint called %d times, want 1", tokenCalls.Load())
	}
}

func TestCachedTokenCredentialInvalidatedOnLogout(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	store := newLockedStore()
	const email = "user@example.com"
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-initial",
		RefreshToken: "rt0",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	serverAuth := NewAuthenticator(store, testClientID, testTenantID)
	cred, err := serverAuth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}

	tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil || tok.Token != "at-initial" {
		t.Fatalf("initial GetToken = (%q, %v), want (at-initial, nil)", tok.Token, err)
	}

	// Simulate another process signing out of the same account.
	otherProcessAuth := NewAuthenticator(store, testClientID, testTenantID)
	if err := otherProcessAuth.Logout(email); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected GetToken to fail after cross-process Logout, but it returned a cached token")
	}

	// If the account signs back in, the cached credential must pick up the new token.
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-relogin",
		RefreshToken: "rt1",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}
	if err := InvalidateAccountEpoch(email); err != nil {
		t.Fatal(err)
	}

	tok2, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil {
		t.Fatalf("GetToken after re-login: %v", err)
	}
	if tok2.Token != "at-relogin" {
		t.Errorf("Token after re-login = %q, want at-relogin", tok2.Token)
	}
}

func TestCachedTokenCredentialInvalidatedOnPartialLogout(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	store := newLockedStore()
	const email = "user@example.com"
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-initial",
		RefreshToken: "rt0",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	// Make accountFilePath(email) a non-empty directory so os.Remove fails
	// after token deletion succeeds.
	acctPath := accountFilePath(email)
	if err := os.MkdirAll(acctPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acctPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	serverAuth := NewAuthenticator(store, testClientID, testTenantID)
	cred, err := serverAuth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}

	tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil || tok.Token != "at-initial" {
		t.Fatalf("initial GetToken = (%q, %v), want (at-initial, nil)", tok.Token, err)
	}

	otherProcessAuth := NewAuthenticator(store, testClientID, testTenantID)
	if err := otherProcessAuth.Logout(email); err == nil {
		t.Fatal("expected Logout to fail when account file removal fails")
	}

	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected GetToken to fail after partial Logout deleted the token, even though account file removal failed")
	}
}

func TestCachedTokenCredentialFailsClosedOnEpochReadError(t *testing.T) {
	isolateLocks(t)
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())

	store := newLockedStore()
	const email = "user@example.com"
	if err := StoreToken(store, email, &TokenData{
		AccessToken:  "at-initial",
		RefreshToken: "rt0",
		ExpiresAt:    time.Now().Add(45 * time.Minute),
		Email:        email,
	}); err != nil {
		t.Fatal(err)
	}

	auth := NewAuthenticator(store, testClientID, testTenantID)
	cred, err := auth.GetCachedCredential(context.Background(), email)
	if err != nil {
		t.Fatalf("GetCachedCredential: %v", err)
	}
	tok, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil || tok.Token != "at-initial" {
		t.Fatalf("initial GetToken = (%q, %v), want (at-initial, nil)", tok.Token, err)
	}

	// Turn the epoch path into a directory so os.ReadFile fails with EISDIR
	// instead of os.IsNotExist.
	epochPath := accountEpochPath(email)
	if err := os.MkdirAll(epochPath, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{}); err == nil {
		t.Fatal("expected GetToken to fail closed when reading account epoch fails")
	}

	// Removing the unreadable directory allows recovery on the next call.
	if err := os.Remove(epochPath); err != nil {
		t.Fatal(err)
	}
	tok2, err := cred.GetToken(context.Background(), policy.TokenRequestOptions{})
	if err != nil || tok2.Token != "at-initial" {
		t.Fatalf("GetToken after recovery = (%q, %v), want (at-initial, nil)", tok2.Token, err)
	}
}
