package msauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPollForTokenTerminalErrors(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantHint bool
	}{
		{
			name:     "conditional access block hints at browser flow",
			body:     `{"error":"access_denied","error_description":"AADSTS53003: blocked by Conditional Access"}`,
			wantHint: true,
		},
		{
			name:     "invalid_grant hints at browser flow",
			body:     `{"error":"invalid_grant","error_description":"AADSTS50199: security check required"}`,
			wantHint: true,
		},
		{
			name:     "user declined gets no browser hint",
			body:     `{"error":"authorization_declined","error_description":"user said no"}`,
			wantHint: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()
			overrideAuthority(t, srv.URL)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
			if err == nil {
				t.Fatal("expected error")
			}
			if got := strings.Contains(err.Error(), "--browser"); got != tt.wantHint {
				t.Errorf("error %q: --browser hint present = %v, want %v", err, got, tt.wantHint)
			}
		})
	}
}

func TestPollForTokenReportsExpiredCode(t *testing.T) {
	tests := []struct {
		name     string
		handler  http.HandlerFunc
		inFlight bool // hold the poll request open until the test ends
	}{
		{
			name: "deadline passes while authorization is pending",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
			},
		},
		{
			name:     "deadline passes while a poll request is in flight",
			inFlight: true,
		},
		{
			name: "server reports expired_token",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"expired_token","error_description":"code expired"}`)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := tt.handler
			release := make(chan struct{})
			if tt.inFlight {
				handler = func(_ http.ResponseWriter, r *http.Request) {
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}
			}
			srv := httptest.NewServer(handler)
			defer srv.Close()
			defer close(release) // runs before srv.Close so a held request can finish
			overrideAuthority(t, srv.URL)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// expiresIn of 2s lets at least one poll start before the deadline.
			_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 2, "verifier", false)
			if !errors.Is(err, ErrDeviceCodeExpired) {
				t.Fatalf("error = %v, want ErrDeviceCodeExpired", err)
			}
			if strings.Contains(err.Error(), "deadline exceeded") {
				t.Errorf("error %q still leaks the raw context error", err)
			}
		})
	}
}

func TestPollForTokenCancellationIsNotExpiry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"authorization_pending"}`)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(1500*time.Millisecond, cancel)
	_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrDeviceCodeExpired) {
		t.Fatal("a cancelled login must not be reported as an expired code")
	}
}

func TestPollForTokenRetriesTransientErrors(t *testing.T) {
	tests := []struct {
		name      string
		failFirst func(w http.ResponseWriter)
	}{
		{
			name: "transport error on connection drop",
			failFirst: func(w http.ResponseWriter) {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
					}
				}
			},
		},
		{
			name: "unexpected EOF reading body",
			failFirst: func(w http.ResponseWriter) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("partial"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
					}
				}
			},
		},
		{
			name: "503 service unavailable",
			failFirst: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, "service unavailable")
			},
		},
		{
			name: "429 too many requests",
			failFirst: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":"temporarily_unavailable","error_description":"busy"}`)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				switch attempts.Add(1) {
				case 1:
					tt.failFirst(w)
				case 2:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":"authorization_pending"}`)
				default:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600,"token_type":"Bearer"}`)
				}
			}))
			defer srv.Close()
			overrideAuthority(t, srv.URL)

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tok, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
			if err != nil {
				t.Fatalf("PollForToken() unexpected error: %v", err)
			}
			if tok.AccessToken != "tok" || tok.RefreshToken != "ref" {
				t.Fatalf("PollForToken() = %+v, want access_token=tok refresh_token=ref", tok)
			}
			if got := attempts.Load(); got != 3 {
				t.Errorf("attempts = %d, want 3", got)
			}
		})
	}
}

func TestPollForTokenResetsTransientErrorCountOnPending(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := attempts.Add(1)
		switch {
		case n <= 3:
			w.WriteHeader(http.StatusBadGateway)
		case n == 4:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
		case n <= 7:
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600,"token_type":"Bearer"}`)
		}
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tok, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
	if err != nil {
		t.Fatalf("PollForToken() unexpected error: %v", err)
	}
	if tok.AccessToken != "tok" {
		t.Fatalf("PollForToken() = %+v, want access_token=tok", tok)
	}
	if got := attempts.Load(); got != 8 {
		t.Errorf("attempts = %d, want 8", got)
	}
}

func TestPollForTokenAbortsAfterMaxTransientRetries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 120, "verifier", false)
	if err == nil {
		t.Fatal("expected error after exhausting transient retries")
	}
	if !strings.Contains(err.Error(), "503") {
		t.Errorf("error = %v, want status 503", err)
	}
	if got := attempts.Load(); got != maxTransientRetries+1 {
		t.Errorf("attempts = %d, want %d", got, maxTransientRetries+1)
	}
}

func overrideHTTPClient(t *testing.T, client *http.Client) {
	t.Helper()
	prev := httpClient
	httpClient = client
	t.Cleanup(func() { httpClient = prev })
}

func TestBackoffWait(t *testing.T) {
	tests := []struct {
		interval          int
		consecutiveErrors int
		want              time.Duration
	}{
		{interval: 5, consecutiveErrors: 0, want: 5 * time.Second},
		{interval: 5, consecutiveErrors: 1, want: 10 * time.Second},
		{interval: 5, consecutiveErrors: 2, want: 20 * time.Second},
		{interval: 5, consecutiveErrors: 3, want: 40 * time.Second},
		{interval: 5, consecutiveErrors: 4, want: 80 * time.Second},
		{interval: 5, consecutiveErrors: 5, want: 160 * time.Second},
		{interval: 1, consecutiveErrors: 1, want: 2 * time.Second},
		{interval: 1, consecutiveErrors: 2, want: 4 * time.Second},
		{interval: 60, consecutiveErrors: 2, want: 240 * time.Second},
		{interval: 120, consecutiveErrors: 1, want: 240 * time.Second},
		{interval: 120, consecutiveErrors: 2, want: 480 * time.Second},
		{interval: 120, consecutiveErrors: 5, want: 3840 * time.Second},
	}

	for _, tt := range tests {
		if got := backoffWait(tt.interval, tt.consecutiveErrors); got != tt.want {
			t.Errorf("backoffWait(%d, %d) = %s, want %s", tt.interval, tt.consecutiveErrors, got, tt.want)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		header string
		want   time.Duration
		wantOK bool
	}{
		{name: "empty", header: "", want: 0, wantOK: false},
		{name: "integer seconds", header: "8", want: 8 * time.Second, wantOK: true},
		{name: "trimmed integer", header: " 15 ", want: 15 * time.Second, wantOK: true},
		{name: "zero seconds", header: "0", want: 0, wantOK: true},
		{name: "negative seconds", header: "-5", want: 0, wantOK: false},
		{name: "future http date", header: now.Add(12 * time.Second).Format(http.TimeFormat), want: 12 * time.Second, wantOK: true},
		{name: "past http date", header: now.Add(-10 * time.Second).Format(http.TimeFormat), want: 0, wantOK: true},
		{name: "malformed", header: "soon", want: 0, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseRetryAfter(tt.header, now)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("parseRetryAfter(%q) = (%s, %v), want (%s, %v)", tt.header, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestPollForTokenBacksOffOnConnectionTimeout(t *testing.T) {
	var mu sync.Mutex
	var timestamps []time.Time
	var attempts atomic.Int32
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		timestamps = append(timestamps, time.Now())
		mu.Unlock()

		if attempts.Add(1) <= 2 {
			// Hold longer than httpClient.Timeout to simulate a connection/request timeout.
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(250 * time.Millisecond):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	defer close(release)
	overrideAuthority(t, srv.URL)
	overrideHTTPClient(t, &http.Client{Timeout: 50 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
	if err != nil {
		t.Fatalf("PollForToken() unexpected error: %v", err)
	}
	if tok.AccessToken != "tok" {
		t.Fatalf("PollForToken() = %+v, want access_token=tok", tok)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 3 {
		t.Fatalf("len(timestamps) = %d, want 3", len(timestamps))
	}
	firstGap := timestamps[1].Sub(timestamps[0])
	secondGap := timestamps[2].Sub(timestamps[1])
	if firstGap < 1800*time.Millisecond {
		t.Errorf("first retry gap = %s, want >= 1.8s (backed off from 1s)", firstGap)
	}
	if secondGap < 3800*time.Millisecond {
		t.Errorf("second retry gap = %s, want >= 3.8s (exponential backoff)", secondGap)
	}
}

func TestPollForTokenHonorsRetryAfterOn429(t *testing.T) {
	var mu sync.Mutex
	var timestamps []time.Time
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		timestamps = append(timestamps, time.Now())
		mu.Unlock()

		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":"temporarily_unavailable","error_description":"rate limited"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	// interval=1s so 5 retries without Retry-After would have exhausted in ~5s,
	// before the 7s Retry-After window elapsed.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tok, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
	if err != nil {
		t.Fatalf("PollForToken() unexpected error: %v", err)
	}
	if tok.AccessToken != "tok" {
		t.Fatalf("PollForToken() = %+v, want access_token=tok", tok)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 2 {
		t.Fatalf("len(timestamps) = %d, want 2", len(timestamps))
	}
	if gap := timestamps[1].Sub(timestamps[0]); gap < 6500*time.Millisecond {
		t.Errorf("retry gap = %s, want >= 6.5s honoring Retry-After: 7", gap)
	}
}

func TestPollForTokenRetryAfterRespectsDeadlines(t *testing.T) {
	make429Server := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":"temporarily_unavailable","error_description":"rate limited"}`)
		}))
	}

	t.Run("device code deadline", func(t *testing.T) {
		srv := make429Server()
		defer srv.Close()
		overrideAuthority(t, srv.URL)

		start := time.Now()
		_, err := PollForToken(context.Background(), testClientID, testTenantID, "device-code", 1, 2, "verifier", false)
		if !errors.Is(err, ErrDeviceCodeExpired) {
			t.Fatalf("error = %v, want ErrDeviceCodeExpired", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("elapsed = %s, waited past device-code deadline", elapsed)
		}
	})

	t.Run("caller context deadline", func(t *testing.T) {
		srv := make429Server()
		defer srv.Close()
		overrideAuthority(t, srv.URL)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		start := time.Now()
		_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if errors.Is(err, ErrDeviceCodeExpired) {
			t.Fatal("caller deadline must not be reported as ErrDeviceCodeExpired")
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("elapsed = %s, waited past caller deadline", elapsed)
		}
	})
}

func TestPollForTokenTimeoutBackoffRespectsDeadlines(t *testing.T) {
	makeTimeoutServer := func(attempts *atomic.Int32, release <-chan struct{}) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(250 * time.Millisecond):
			}
		}))
	}

	t.Run("device code deadline", func(t *testing.T) {
		var attempts atomic.Int32
		release := make(chan struct{})
		srv := makeTimeoutServer(&attempts, release)
		defer srv.Close()
		defer close(release)
		overrideAuthority(t, srv.URL)
		overrideHTTPClient(t, &http.Client{Timeout: 50 * time.Millisecond})

		start := time.Now()
		// First poll at ~1s times out and schedules a 2s backoff (t ~ 3.05s),
		// which must be cut short by the 2s device-code deadline.
		_, err := PollForToken(context.Background(), testClientID, testTenantID, "device-code", 1, 2, "verifier", false)
		if !errors.Is(err, ErrDeviceCodeExpired) {
			t.Fatalf("error = %v, want ErrDeviceCodeExpired", err)
		}
		if elapsed := time.Since(start); elapsed > 2800*time.Millisecond {
			t.Errorf("elapsed = %s, waited past device-code deadline", elapsed)
		}
		if got := attempts.Load(); got != 1 {
			t.Errorf("attempts = %d, want 1", got)
		}
	})

	t.Run("caller context deadline", func(t *testing.T) {
		var attempts atomic.Int32
		release := make(chan struct{})
		srv := makeTimeoutServer(&attempts, release)
		defer srv.Close()
		defer close(release)
		overrideAuthority(t, srv.URL)
		overrideHTTPClient(t, &http.Client{Timeout: 50 * time.Millisecond})

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		start := time.Now()
		_, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if errors.Is(err, ErrDeviceCodeExpired) {
			t.Fatal("caller deadline must not be reported as ErrDeviceCodeExpired")
		}
		if elapsed := time.Since(start); elapsed > 2800*time.Millisecond {
			t.Errorf("elapsed = %s, waited past caller deadline", elapsed)
		}
		if got := attempts.Load(); got != 1 {
			t.Errorf("attempts = %d, want 1", got)
		}
	})
}

func TestPollForTokenHonorsRetryAfterOn429AuthorizationPending(t *testing.T) {
	var mu sync.Mutex
	var timestamps []time.Time
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		timestamps = append(timestamps, time.Now())
		mu.Unlock()

		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	overrideAuthority(t, srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tok, err := PollForToken(ctx, testClientID, testTenantID, "device-code", 1, 60, "verifier", false)
	if err != nil {
		t.Fatalf("PollForToken() unexpected error: %v", err)
	}
	if tok.AccessToken != "tok" {
		t.Fatalf("PollForToken() = %+v, want access_token=tok", tok)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 2 {
		t.Fatalf("len(timestamps) = %d, want 2", len(timestamps))
	}
	if gap := timestamps[1].Sub(timestamps[0]); gap < 6500*time.Millisecond {
		t.Errorf("retry gap = %s, want >= 6.5s honoring Retry-After: 7 on 429 authorization_pending", gap)
	}
}
