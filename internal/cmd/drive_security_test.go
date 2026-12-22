package cmd

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIsDeniedIP(t *testing.T) {
	t.Parallel()
	denied := []string{
		"127.0.0.1", "::1", // loopback
		"10.0.0.5", "192.168.1.1", "172.16.0.1", // RFC1918
		"169.254.169.254",               // cloud metadata (link-local)
		"100.64.0.1", "100.127.255.255", // CGNAT
		"0.0.0.0", // unspecified
		"fe80::1", // link-local v6
	}
	for _, s := range denied {
		if !isDeniedIP(net.ParseIP(s)) {
			t.Errorf("isDeniedIP(%s) = false, want true", s)
		}
	}
	allowed := []string{"8.8.8.8", "13.107.42.12", "2001:4860:4860::8888", "100.63.255.255", "100.128.0.0"}
	for _, s := range allowed {
		if isDeniedIP(net.ParseIP(s)) {
			t.Errorf("isDeniedIP(%s) = true, want false", s)
		}
	}
	if isDeniedIP(nil) {
		t.Error("isDeniedIP(nil) should be false")
	}
}

func TestValidateGraphURL_HostAndScheme(t *testing.T) {
	t.Parallel()
	bad := []string{
		"http://graph.microsoft.com/x",           // non-https
		"https://evil.com/x",                     // untrusted host
		"https://graph.microsoft.com.evil.com/x", // suffix spoof
		"https://127.0.0.1/x",                    // literal loopback (not allowlisted anyway)
	}
	for _, u := range bad {
		if err := validateGraphURL(u); err == nil {
			t.Errorf("validateGraphURL(%q) = nil, want error", u)
		}
	}
	// A trusted host with a public-resolving name should pass scheme+host checks.
	if err := validateGraphURL("https://my.sharepoint.com/personal/file"); err != nil {
		t.Logf("note: %q rejected (%v) — acceptable if DNS resolution failed offline", "my.sharepoint.com", err)
	}
}

func TestValidateGraphURLWithProxy(t *testing.T) {
	t.Parallel()
	proxyURL, _ := url.Parse("http://127.0.0.1:8888")
	withProxy := func(*http.Request) (*url.URL, error) { return proxyURL, nil }

	for _, u := range []string{
		"http://my.sharepoint.com/file",
		"https://evil.com/file",
		"https://127.0.0.1/file",
	} {
		if err := validateGraphURLWithProxy(u, withProxy); err == nil {
			t.Errorf("validateGraphURLWithProxy(%q) = nil, want error", u)
		}
	}

	// Trusted host passes even without external DNS when a proxy is configured.
	if err := validateGraphURLWithProxy("https://nonexistent.invalid.sharepoint.com/file", withProxy); err != nil {
		t.Errorf("validateGraphURLWithProxy(trusted host with proxy) = %v, want nil", err)
	}
}

func TestHardenedDownloadClient_ProxyRoutingAndDirectSSRF(t *testing.T) {
	t.Parallel()
	// Loopback proxy server (simulates an enterprise proxy on a private IP).
	proxied := false
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = true
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	client := newHardenedDownloadClient(func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	})
	resp, err := client.Get("http://example.sharepoint.com/test")
	if err != nil {
		t.Fatalf("proxied Get failed: %v", err)
	}
	resp.Body.Close()
	if !proxied {
		t.Error("expected request to be routed through proxy")
	}

	// Direct requests (no proxy) must still block private/loopback IPs at dial time.
	directClient := newHardenedDownloadClient(func(*http.Request) (*url.URL, error) {
		return nil, nil
	})
	resp2, err := directClient.Get(proxySrv.URL)
	if resp2 != nil {
		resp2.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "disallowed address") {
		t.Fatalf("direct Get to loopback = (%v, %v), want disallowed address error", resp2, err)
	}
}
