package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDriveDownloadSmallFileReportsSavedFile(t *testing.T) {
	const (
		name     = "meadow-notes.txt"
		content  = "synthetic meadow notes\n"
		existing = "earlier file\n"
	)

	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{name: "human"},
		{name: "json", flags: []string{"--json"}},
		{name: "results only", flags: []string{"--json", "--results-only"}},
		{name: "wrap untrusted", flags: []string{"--json", "--wrap-untrusted"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			original := filepath.Join(dir, name)
			if err := os.WriteFile(original, []byte(existing), 0o600); err != nil {
				t.Fatalf("seed existing file: %v", err)
			}
			saved := filepath.Join(dir, "meadow-notes(1).txt")

			args := []string{"synthetic-item", "--drive-id", "synthetic-drive", "--output", dir}
			output, calls, err := runMailCommand(t, []string{"drive", "download"}, append(args, tc.flags...),
				func(req *http.Request) *http.Response {
					if strings.HasSuffix(req.URL.Path, "/content") {
						return &http.Response{
							StatusCode:    http.StatusOK,
							Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
							Body:          io.NopCloser(strings.NewReader(content)),
							Request:       req,
							ContentLength: int64(len(content)),
						}
					}
					return graphJSONResponse(req, fmt.Sprintf(
						`{"id":"synthetic-item","name":%q,"size":%d,"file":{"mimeType":"text/plain"}}`,
						name, len(content)))
				})
			if err != nil {
				t.Fatalf("run drive download: %v", err)
			}
			if calls != 2 {
				t.Fatalf("Graph handler calls = %d, want 2", calls)
			}
			assertFileContent(t, original, existing)
			assertFileContent(t, saved, content)

			switch tc.name {
			case "human":
				want := fmt.Sprintf("Downloaded meadow-notes(1).txt (%s)\n", formatBytes(int64(len(content))))
				if output != want {
					t.Errorf("output = %q, want %q", output, want)
				}
			case "json":
				assertSavedEnvelope(t, output, saved)
			case "results only":
				var result map[string]any
				if err := json.Unmarshal([]byte(output), &result); err != nil {
					t.Fatalf("decode JSON output: %v\n%s", err, output)
				}
				if len(result) != 1 || result["path"] != saved {
					t.Errorf("results = %v, want only path %q", result, saved)
				}
			case "wrap untrusted":
				var envelope struct {
					UntrustedNotice string    `json:"untrustedNotice"`
					Results         savedFile `json:"results"`
				}
				if err := json.Unmarshal([]byte(output), &envelope); err != nil {
					t.Fatalf("decode JSON output: %v\n%s", err, output)
				}
				if envelope.UntrustedNotice == "" {
					t.Error("JSON omitted the untrusted-content notice")
				}
				got := envelope.Results.Path
				if !strings.HasPrefix(got, "[UNTRUSTED:") || !strings.Contains(got, "]"+saved+"[/UNTRUSTED:") {
					t.Errorf("path = %q, want %q inside untrusted markers", got, saved)
				}
			}
		})
	}
}

// The streaming path needs a real download host, so its shared success
// formatter is covered directly.
func TestPrintDownloaded(t *testing.T) {
	saved := filepath.Join("downloads", "orchard-video(2).mp4")
	const size = maxSmallDownload + 1

	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			output, _, err := captureStd(func() error {
				return printDownloaded(&RunContext{Ctx: context.Background(), Flags: &RootFlags{JSON: jsonMode}}, saved, size)
			})
			if err != nil {
				t.Fatalf("printDownloaded: %v", err)
			}
			if jsonMode {
				assertSavedEnvelope(t, output, saved)
				return
			}
			want := fmt.Sprintf("Downloaded orchard-video(2).mp4 (%s)\n", formatBytes(size))
			if output != want {
				t.Errorf("output = %q, want %q", output, want)
			}
		})
	}
}

func assertSavedEnvelope(t *testing.T, output, saved string) {
	t.Helper()
	var envelope struct {
		Results savedFile `json:"results"`
		Count   int       `json:"count"`
	}
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, output)
	}
	if envelope.Count != 1 || envelope.Results.Path != saved {
		t.Errorf("envelope = %+v, want count 1 and path %q", envelope, saved)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s content = %q, want %q", path, got, want)
	}
}
