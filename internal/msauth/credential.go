package msauth

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

const tokenRefreshMargin = 5 * time.Minute

// StaticTokenCredential implements azcore.TokenCredential using a pre-obtained
// access token. This bridges our OAuth2 device-code flow tokens into the
// Azure SDK credential system.
type StaticTokenCredential struct {
	accessToken string
	expiresOn   time.Time
}

// NewStaticTokenCredential creates a new StaticTokenCredential with the given
// access token and expiration time.
func NewStaticTokenCredential(token string, expiresOn time.Time) *StaticTokenCredential {
	return &StaticTokenCredential{
		accessToken: token,
		expiresOn:   expiresOn,
	}
}

// GetToken returns the static access token. It satisfies the
// azcore.TokenCredential interface.
func (c *StaticTokenCredential) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{
		Token:     c.accessToken,
		ExpiresOn: c.expiresOn,
	}, nil
}

// Clear overwrites the access token to reduce exposure in memory.
// Note: Go strings are immutable, so this replaces the reference but the
// original bytes may persist until garbage collected. This is a best-effort
// mitigation — use short-lived credentials where possible.
func (c *StaticTokenCredential) Clear() {
	c.accessToken = ""
	c.expiresOn = time.Time{}
}

// CachedTokenCredential implements azcore.TokenCredential for long-lived
// callers (such as the MCP server). It caches the active access token in
// memory and delegates to Authenticator.GetCredential only on first use or
// when the cached token is within 5 minutes of expiry.
type CachedTokenCredential struct {
	auth  *Authenticator
	email string

	mu    sync.Mutex
	token azcore.AccessToken
	epoch string
}

// NewCachedTokenCredential creates a CachedTokenCredential bound to auth and email.
func NewCachedTokenCredential(auth *Authenticator, email string) *CachedTokenCredential {
	return &CachedTokenCredential{
		auth:  auth,
		email: email,
	}
}

// GetToken returns the cached access token when it is still valid beyond the
// refresh margin and no cross-process sign-out or re-login has bumped the
// account epoch, otherwise reloading via Authenticator.GetCredential.
func (c *CachedTokenCredential) GetToken(ctx context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	currentEpoch, err := readAccountEpoch(c.email)
	if err != nil {
		c.token = azcore.AccessToken{}
		c.epoch = ""
		return azcore.AccessToken{}, fmt.Errorf("reading account epoch for %s: %w", c.email, err)
	}
	if c.token.Token != "" && currentEpoch == c.epoch && time.Now().Add(tokenRefreshMargin).Before(c.token.ExpiresOn) {
		return c.token, nil
	}

	cred, err := c.auth.GetCredential(ctx, c.email)
	if err != nil {
		c.token = azcore.AccessToken{}
		c.epoch = currentEpoch
		return azcore.AccessToken{}, err
	}
	tok, err := cred.GetToken(ctx, opts)
	if err != nil {
		c.token = azcore.AccessToken{}
		c.epoch = currentEpoch
		return azcore.AccessToken{}, err
	}
	c.token = tok
	c.epoch = currentEpoch
	return tok, nil
}
