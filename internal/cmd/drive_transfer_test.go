package cmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const uploadURL = "https://example.sharepoint.com/upload?tempauth=SECRET-TOKEN"

func statusResponse(req *http.Request, code int) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: req}
}

func TestUploadChunks(t *testing.T) {
	prevDelay := chunkRetryBaseDelay
	chunkRetryBaseDelay = time.Millisecond
	t.Cleanup(func() { chunkRetryBaseDelay = prevDelay })

	data := bytes.Repeat([]byte("x"), 100)
	for _, tc := range []struct {
		name      string
		file      []byte
		transport transportFunc
		wantErr   string
	}{
		{"completed", data, func(r *http.Request) (*http.Response, error) { return statusResponse(r, http.StatusCreated), nil }, ""},
		{"file shrank", data[:60], func(r *http.Request) (*http.Response, error) { return statusResponse(r, http.StatusCreated), nil }, "reading file chunk"},
		{"never confirmed", data, func(r *http.Request) (*http.Response, error) { return statusResponse(r, http.StatusAccepted), nil }, "upload incomplete"},
		{"transport failure", data, func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset") }, "connection failed"},
		{"malformed redirect", data, func(r *http.Request) (*http.Response, error) {
			resp := statusResponse(r, http.StatusFound)
			resp.Header.Set("Location", "https://example.sharepoint.com/%zz?tempauth=SECRET-TOKEN")
			return resp, nil
		}, "connection failed"},
		{"cancelled", data, func(*http.Request) (*http.Response, error) { return nil, context.Canceled }, "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := uploadChunks(context.Background(), &http.Client{Transport: tc.transport}, uploadURL, bytes.NewReader(tc.file), int64(len(data)))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("upload: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			// The session URL is a bearer credential; no error may quote it.
			if strings.Contains(err.Error(), "SECRET-TOKEN") || strings.Contains(err.Error(), "sharepoint.com") {
				t.Errorf("error leaks the upload URL: %v", err)
			}
		})
	}
}

func TestCopyDeclared(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		size       int64
		wantErr    string
	}{
		{"exact", "hello", 5, ""},
		{"short", "hel", 5, "ended after"},
		{"long", "hello!", 5, "more data than expected"},
	} {
		var out bytes.Buffer
		err := copyDeclared(&out, strings.NewReader(tc.body), tc.size)
		if tc.wantErr == "" {
			if err != nil || out.String() != tc.body {
				t.Errorf("%s: %q, %v", tc.name, out.String(), err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

// Failures are told apart by their types, never by text that could quote the
// pre-authenticated URL.
func TestTransportFailureNamesTheKind(t *testing.T) {
	wrap := func(err error) error {
		return &url.Error{Op: "Put", URL: uploadURL, Err: err}
	}
	for want, err := range map[string]error{
		"TLS certificate verification failed": wrap(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}),
		"DNS lookup failed":                   wrap(&net.DNSError{Err: "no such host", Name: "example.sharepoint.com"}),
		"connection failed":                   wrap(errors.New("connection refused")),
	} {
		got := transportFailure(err)
		if got.Error() != want {
			t.Errorf("%v: got %q, want %q", err, got, want)
		}
		if strings.Contains(got.Error(), "SECRET-TOKEN") || strings.Contains(got.Error(), "sharepoint") {
			t.Errorf("leaked: %v", got)
		}
	}
}

func TestHardenedDownloadClientSharedAndTimeouts(t *testing.T) {
	c1 := hardenedDownloadClient()
	c2 := hardenedDownloadClient()
	if c1 != c2 || c1.Transport != c2.Transport {
		t.Fatalf("hardenedDownloadClient() should reuse a shared client and transport across calls")
	}
	tr, ok := c1.Transport.(*proxyAwareTransport)
	if !ok {
		t.Fatalf("Transport = %T, want *proxyAwareTransport", c1.Transport)
	}
	for name, sub := range map[string]*http.Transport{"direct": tr.direct, "proxied": tr.proxied} {
		if sub.ResponseHeaderTimeout <= 0 {
			t.Errorf("%s ResponseHeaderTimeout = %v, want > 0", name, sub.ResponseHeaderTimeout)
		}
		if sub.IdleConnTimeout <= 0 {
			t.Errorf("%s IdleConnTimeout = %v, want > 0", name, sub.IdleConnTimeout)
		}
	}
	if tr.proxied.Proxy == nil {
		t.Error("proxied transport Proxy func is nil, want proxy support")
	}
}

func TestRunContextTransferContext(t *testing.T) {
	t.Run("default timeout detaches short API deadline while retaining cancellation", func(t *testing.T) {
		baseCtx, baseCancel := context.WithCancel(context.Background())
		defer baseCancel()

		apiCtx, apiCancel := context.WithTimeout(baseCtx, 10*time.Millisecond)
		defer apiCancel()

		rc := &RunContext{Ctx: apiCtx, transferCtx: baseCtx}
		txCtx, txCancel := rc.TransferContext()
		defer txCancel()

		<-apiCtx.Done()
		if txCtx.Err() != nil {
			t.Fatalf("TransferContext expired with default API deadline: %v", txCtx.Err())
		}
		deadline, ok := txCtx.Deadline()
		if !ok || time.Until(deadline) < time.Hour {
			t.Fatalf("TransferContext deadline = (%v, %v), want >= 1h remaining", deadline, ok)
		}

		baseCancel()
		<-txCtx.Done()
		if !errors.Is(txCtx.Err(), context.Canceled) {
			t.Fatalf("TransferContext err after base cancel = %v, want context.Canceled", txCtx.Err())
		}
	})

	t.Run("explicit timeout preserves caller deadline", func(t *testing.T) {
		explicitCtx, explicitCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer explicitCancel()

		rc := &RunContext{Ctx: explicitCtx}
		txCtx, txCancel := rc.TransferContext()
		defer txCancel()

		<-txCtx.Done()
		if !errors.Is(txCtx.Err(), context.DeadlineExceeded) {
			t.Fatalf("TransferContext err = %v, want context.DeadlineExceeded", txCtx.Err())
		}
	})

	t.Run("explicit context cancellation propagates to transfer", func(t *testing.T) {
		explicitCtx, explicitCancel := context.WithCancel(context.Background())
		rc := &RunContext{Ctx: explicitCtx}
		txCtx, txCancel := rc.TransferContext()
		defer txCancel()

		explicitCancel()
		<-txCtx.Done()
		if !errors.Is(txCtx.Err(), context.Canceled) {
			t.Fatalf("TransferContext err = %v, want context.Canceled", txCtx.Err())
		}
	})
}

func TestTimeoutExplicitDetection(t *testing.T) {
	noEnv := func(string) string { return "" }
	withEnv := func(k string) string {
		if k == "OLK_TIMEOUT" {
			return "30"
		}
		return ""
	}
	for _, tc := range []struct {
		name   string
		argv   []string
		getenv func(string) string
		want   bool
	}{
		{"default", []string{"drive", "download", "id"}, noEnv, false},
		{"explicit flag", []string{"--timeout", "1", "drive", "download", "id"}, noEnv, true},
		{"explicit equals", []string{"--timeout=60", "drive", "download", "id"}, noEnv, true},
		{"explicit env", []string{"drive", "download", "id"}, withEnv, true},
		{"after double dash", []string{"drive", "download", "--", "--timeout"}, noEnv, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := timeoutExplicit(tc.argv, tc.getenv); got != tc.want {
				t.Errorf("timeoutExplicit(%v) = %v, want %v", tc.argv, got, tc.want)
			}
		})
	}
}

func TestUploadChunks_RetryAndResume(t *testing.T) {
	prevDelay := chunkRetryBaseDelay
	chunkRetryBaseDelay = time.Millisecond
	t.Cleanup(func() { chunkRetryBaseDelay = prevDelay })

	data := []byte("0123456789abcdefghij")

	t.Run("retries transient 503 and succeeds", func(t *testing.T) {
		attempts := 0
		tr := transportFunc(func(r *http.Request) (*http.Response, error) {
			attempts++
			if attempts <= 2 {
				return statusResponse(r, http.StatusServiceUnavailable), nil
			}
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, data) {
				t.Errorf("uploaded %q, want %q", body, data)
			}
			return statusResponse(r, http.StatusCreated), nil
		})
		if err := uploadChunks(context.Background(), &http.Client{Transport: tr}, uploadURL, bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatalf("uploadChunks: %v", err)
		}
		if attempts != 3 {
			t.Errorf("attempts = %d, want 3", attempts)
		}
	})

	t.Run("resumes via nextExpectedRanges on 416", func(t *testing.T) {
		var uploaded string
		tr := transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"nextExpectedRanges":["10-19"]}`)),
					Header:     http.Header{},
					Request:    r,
				}, nil
			}
			if r.Header.Get("Content-Range") == "bytes 0-19/20" {
				return statusResponse(r, http.StatusRequestedRangeNotSatisfiable), nil
			}
			body, _ := io.ReadAll(r.Body)
			uploaded = string(body)
			if got := r.Header.Get("Content-Range"); got != "bytes 10-19/20" {
				t.Errorf("Content-Range = %q, want %q", got, "bytes 10-19/20")
			}
			return statusResponse(r, http.StatusCreated), nil
		})
		if err := uploadChunks(context.Background(), &http.Client{Transport: tr}, uploadURL, bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatalf("uploadChunks: %v", err)
		}
		if uploaded != "abcdefghij" {
			t.Errorf("resumed chunk = %q, want %q", uploaded, "abcdefghij")
		}
	})

	t.Run("resumes via GET after transport error", func(t *testing.T) {
		putCalls := 0
		var resumedRange string
		tr := transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"nextExpectedRanges":["10-"]}`)),
					Header:     http.Header{},
					Request:    r,
				}, nil
			}
			putCalls++
			if putCalls == 1 {
				return nil, errors.New("connection reset")
			}
			resumedRange = r.Header.Get("Content-Range")
			return statusResponse(r, http.StatusCreated), nil
		})
		if err := uploadChunks(context.Background(), &http.Client{Transport: tr}, uploadURL, bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatalf("uploadChunks: %v", err)
		}
		if resumedRange != "bytes 10-19/20" {
			t.Errorf("resumed Content-Range = %q, want %q", resumedRange, "bytes 10-19/20")
		}
	})
}

func TestUploadChunks_CancelledDuringTransfer(t *testing.T) {
	prevDelay := chunkRetryBaseDelay
	chunkRetryBaseDelay = 5 * time.Second
	t.Cleanup(func() { chunkRetryBaseDelay = prevDelay })

	ctx, cancel := context.WithCancel(context.Background())
	data := []byte("0123456789abcdefghij")
	calls := 0
	tr := transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return statusResponse(r, http.StatusServiceUnavailable), nil
	})

	err := uploadChunks(ctx, &http.Client{Transport: tr}, uploadURL, bytes.NewReader(data), int64(len(data)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("uploadChunks err = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (should not retry after cancellation)", calls)
	}
}

func TestRetryDelay(t *testing.T) {
	prevDelay := chunkRetryBaseDelay
	chunkRetryBaseDelay = time.Second
	t.Cleanup(func() { chunkRetryBaseDelay = prevDelay })

	if got := retryDelay(1, "300"); got != 300*time.Second {
		t.Errorf("retryDelay(1, \"300\") = %v, want 300s", got)
	}
	if got := retryDelay(1, " 120 "); got != 120*time.Second {
		t.Errorf("retryDelay(1, \" 120 \") = %v, want 120s", got)
	}
	if got := retryDelay(1, "0"); got != 0 {
		t.Errorf("retryDelay(1, \"0\") = %v, want 0", got)
	}
	if got := retryDelay(2, "-5"); got != 2*time.Second {
		t.Errorf("retryDelay(2, \"-5\") = %v, want 2s backoff", got)
	}

	future := time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)
	if got := retryDelay(1, future); got < 115*time.Second || got > 121*time.Second {
		t.Errorf("retryDelay(1, %q) = %v, want ~120s", future, got)
	}

	past := time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)
	if got := retryDelay(1, past); got != 0 {
		t.Errorf("retryDelay(1, %q) = %v, want 0", past, got)
	}

	if got := retryDelay(3, "not-a-date"); got != 4*time.Second {
		t.Errorf("retryDelay(3, \"not-a-date\") = %v, want 4s backoff", got)
	}
	if got := retryDelay(10, ""); got != maxRetryBackoff {
		t.Errorf("retryDelay(10, \"\") = %v, want %v", got, maxRetryBackoff)
	}
}

func TestUploadChunks_RetryAfterRespectsContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	data := []byte("0123456789abcdefghij")
	calls := 0
	tr := transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		resp := statusResponse(r, http.StatusTooManyRequests)
		resp.Header.Set("Retry-After", "300")
		return resp, nil
	})

	start := time.Now()
	err := uploadChunks(ctx, &http.Client{Transport: tr}, uploadURL, bytes.NewReader(data), int64(len(data)))
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("uploadChunks err = %v, want context.DeadlineExceeded", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
	}
	if elapsed > time.Second {
		t.Errorf("uploadChunks took %v, expected abort at context deadline", elapsed)
	}
}
