package msauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// generatePKCE creates a PKCE code verifier and its S256 challenge.
// See RFC 7636 §4.1 and §4.2.
func generatePKCE() (verifier, challenge string, err error) {
	// 32 random bytes → 43-char base64url verifier (within the 43–128 range)
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generating PKCE verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)

	h := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(h[:])
	return verifier, challenge, nil
}

var validTenantID = regexp.MustCompile(`^(?:common|organizations|consumers|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)
var validClientID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validateTenantID(tenantID string) error {
	if !validTenantID.MatchString(tenantID) {
		return fmt.Errorf("invalid tenant ID %q: must be a UUID or one of: common, organizations, consumers", tenantID)
	}
	return nil
}

func validateClientID(clientID string) error {
	if !validClientID.MatchString(clientID) {
		return fmt.Errorf("invalid client ID %q: must be a UUID", clientID)
	}
	return nil
}

// httpClient is a shared HTTP client with a sensible timeout for auth operations.
var httpClient = &http.Client{Timeout: 30 * time.Second}

// authorityBase is the Microsoft identity platform base URL. It is a var
// (not a const) so in-package tests can point token exchanges at a local
// httptest server.
var authorityBase = "https://login.microsoftonline.com"

// DeviceCodeResponse holds the response from the device code authorization request.
type DeviceCodeResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	Message         string `json:"message"`
	// CodeVerifier holds the PKCE verifier generated during the device code
	// request. It must be passed back during token polling.
	CodeVerifier string `json:"-"`
}

// TokenResponse holds the OAuth2 token response from the token endpoint.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
}

// ErrDeviceCodeExpired is returned when the device code expires before the user
// finishes signing in. Without it the caller sees a bare "context deadline
// exceeded", which does not tell the user what happened or what to do next.
var ErrDeviceCodeExpired = errors.New("the sign-in code expired before sign-in was completed; run 'olk auth login' again to get a new code")

// pollStopped reports code expiry only when the code's own timer fired.
// Earlier caller deadlines and explicit cancellation keep their original errors.
func pollStopped(ctx context.Context) error {
	if errors.Is(context.Cause(ctx), ErrDeviceCodeExpired) {
		return ErrDeviceCodeExpired
	}
	return ctx.Err()
}

// ErrorResponse represents an OAuth2 error response.
type ErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// deviceCodeURL returns the device code endpoint for the given tenant.
func deviceCodeURL(tenantID string) string {
	return fmt.Sprintf("%s/%s/oauth2/v2.0/devicecode", authorityBase, tenantID)
}

// tokenURL returns the token endpoint for the given tenant.
func tokenURL(tenantID string) string {
	return fmt.Sprintf("%s/%s/oauth2/v2.0/token", authorityBase, tenantID)
}

// RequestDeviceCode initiates the device code flow by requesting a device code
// from the Microsoft identity platform.
func RequestDeviceCode(ctx context.Context, clientID, tenantID string, scopes []string) (*DeviceCodeResponse, error) {
	if err := validateClientID(clientID); err != nil {
		return nil, err
	}
	if err := validateTenantID(tenantID); err != nil {
		return nil, err
	}

	// Generate PKCE challenge (RFC 7636) for defense-in-depth.
	codeVerifier, codeChallenge, err := generatePKCE()
	if err != nil {
		return nil, err
	}

	data := url.Values{
		"client_id":             {clientID},
		"scope":                 {strings.Join(scopes, " ")},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, deviceCodeURL(tenantID), strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("creating device code request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting device code: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 100<<10)) // 100 KB limit for OAuth responses
	if err != nil {
		return nil, fmt.Errorf("reading device code response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ErrorResponse
		if jsonErr := json.Unmarshal(body, &errResp); jsonErr == nil && errResp.Error != "" {
			return nil, fmt.Errorf("device code request failed: %s: %s", sanitizeStr(errResp.Error), sanitizeStr(errResp.ErrorDescription))
		}
		return nil, fmt.Errorf("device code request failed with status %d", resp.StatusCode)
	}

	var dcResp DeviceCodeResponse
	if err := json.Unmarshal(body, &dcResp); err != nil {
		return nil, fmt.Errorf("decoding device code response: %w", err)
	}

	if dcResp.DeviceCode == "" {
		return nil, fmt.Errorf("device code response contained empty device_code")
	}

	// Bounds-check interval: default to 5, cap at 120.
	if dcResp.Interval <= 0 || dcResp.Interval > 120 {
		dcResp.Interval = 5
	}

	// Bounds-check ExpiresIn to prevent time.Duration overflow (cap at 1 hour).
	if dcResp.ExpiresIn <= 0 || dcResp.ExpiresIn > 3600 {
		dcResp.ExpiresIn = 900
	}

	// Carry the PKCE verifier so PollForToken can present it.
	dcResp.CodeVerifier = codeVerifier

	return &dcResp, nil
}

const maxTransientRetries = 5

func isTransientStatus(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests ||
		statusCode == http.StatusRequestTimeout ||
		(statusCode >= 500 && statusCode <= 599)
}

// PollForToken polls the token endpoint until the user completes authentication,
// the device code expires, or an unrecoverable error occurs.
// expiresIn from the device code response caps the maximum polling duration.
// codeVerifier is the PKCE verifier from the device code request (RFC 7636).
func PollForToken(ctx context.Context, clientID, tenantID, deviceCode string, interval, expiresIn int, codeVerifier string, verbose bool) (*TokenResponse, error) {
	if err := validateClientID(clientID); err != nil {
		return nil, err
	}
	if err := validateTenantID(tenantID); err != nil {
		return nil, err
	}

	if interval <= 0 || interval > 120 {
		interval = 5
	}

	// Enforce a maximum polling duration based on the device code expiry.
	if expiresIn > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, time.Duration(expiresIn)*time.Second, ErrDeviceCodeExpired)
		defer cancel()
	}

	data := url.Values{
		"client_id":   {clientID},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
	}
	if codeVerifier != "" {
		data.Set("code_verifier", codeVerifier)
	}

	consecutiveErrors := 0

	for {
		select {
		case <-ctx.Done():
			return nil, pollStopped(ctx)
		case <-time.After(time.Duration(interval) * time.Second):
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL(tenantID), strings.NewReader(data.Encode()))
		if err != nil {
			return nil, fmt.Errorf("creating token request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := httpClient.Do(req)
		if err != nil {
			// A deadline or cancellation can interrupt a poll request;
			// preserve its cause instead of reporting a transport failure.
			if ctx.Err() != nil {
				return nil, pollStopped(ctx)
			}
			consecutiveErrors++
			if consecutiveErrors <= maxTransientRetries {
				if verbose {
					fmt.Fprintf(os.Stderr, "[verbose] poll request failed (%d/%d): %v (retrying)\n", consecutiveErrors, maxTransientRetries, err)
				}
				continue
			}
			return nil, fmt.Errorf("polling for token: %w", err)
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, 100<<10)) // 100 KB limit for OAuth responses
		resp.Body.Close()
		if err != nil {
			if ctx.Err() != nil {
				return nil, pollStopped(ctx)
			}
			consecutiveErrors++
			if consecutiveErrors <= maxTransientRetries {
				if verbose {
					fmt.Fprintf(os.Stderr, "[verbose] poll response read failed (%d/%d): %v (retrying)\n", consecutiveErrors, maxTransientRetries, err)
				}
				continue
			}
			return nil, fmt.Errorf("reading token response: %w", err)
		}

		// Check for pending/slow_down errors.
		if resp.StatusCode != http.StatusOK {
			var errResp ErrorResponse
			if jsonErr := json.Unmarshal(body, &errResp); jsonErr == nil && errResp.Error != "" {
				if verbose {
					fmt.Fprintf(os.Stderr, "[verbose] poll response: status=%d error=%s description=%s\n", resp.StatusCode, sanitizeStr(errResp.Error), sanitizeStr(errResp.ErrorDescription))
				}
				switch errResp.Error {
				case "authorization_pending":
					// User hasn't completed auth yet; keep polling.
					consecutiveErrors = 0
					continue
				case "expired_token":
					// RFC 8628 section 3.5: the device code has expired.
					return nil, ErrDeviceCodeExpired
				case "slow_down":
					// Server asks us to slow down; increase interval.
					consecutiveErrors = 0
					interval += 5
					if interval > 120 {
						interval = 120
					}
					continue
				default:
					if isTransientStatus(resp.StatusCode) {
						consecutiveErrors++
						if consecutiveErrors <= maxTransientRetries {
							if verbose {
								fmt.Fprintf(os.Stderr, "[verbose] poll transient status %d (%d/%d), retrying\n", resp.StatusCode, consecutiveErrors, maxTransientRetries)
							}
							continue
						}
					}
					// Conditional Access blocks on device code flow surface as
					// access_denied or invalid_grant (e.g. AADSTS53003,
					// AADSTS530003); the browser flow can satisfy them.
					hint := ""
					if errResp.Error == "access_denied" || errResp.Error == "invalid_grant" {
						hint = " (if your organization blocks device code flow or requires a compliant device, retry with --browser)"
					}
					return nil, fmt.Errorf("token request failed: %s: %s%s", sanitizeStr(errResp.Error), sanitizeStr(errResp.ErrorDescription), hint)
				}
			}
			if isTransientStatus(resp.StatusCode) {
				consecutiveErrors++
				if verbose {
					fmt.Fprintf(os.Stderr, "[verbose] poll response: status=%d (%d/%d)\n", resp.StatusCode, consecutiveErrors, maxTransientRetries)
				}
				if consecutiveErrors <= maxTransientRetries {
					continue
				}
			}
			return nil, fmt.Errorf("token request failed with status %d", resp.StatusCode)
		}

		if verbose {
			fmt.Fprintf(os.Stderr, "[verbose] poll response: status=%d (success)\n", resp.StatusCode)
		}

		var tokenResp TokenResponse
		if err := json.Unmarshal(body, &tokenResp); err != nil {
			return nil, fmt.Errorf("decoding token response: %w", err)
		}
		if tokenResp.AccessToken == "" {
			return nil, fmt.Errorf("token response contained empty access token")
		}

		return &tokenResp, nil
	}
}
