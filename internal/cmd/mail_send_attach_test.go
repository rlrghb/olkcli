package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rlrghb/olkcli/internal/graphapi"
)

func createSparseTestFile(t *testing.T, dir, name string, size int64) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMailSendRejectsOversizeAttachments(t *testing.T) {
	dir := t.TempDir()

	t.Run("single file at 3 MB limit", func(t *testing.T) {
		large := createSparseTestFile(t, dir, "large.bin", graphapi.MaxInlineAttachmentBytes)
		_, calls, err := runMailCommand(t, []string{"mail", "send"},
			[]string{"--to", "a@example.com", "--subject", "s", "--body", "b", "--attach", large},
			func(req *http.Request) *http.Response {
				t.Fatal("unexpected Graph request")
				return nil
			})
		if err == nil || !strings.Contains(err.Error(), "under 3 MB") || calls != 0 {
			t.Fatalf("err = %v, calls = %d; want under-3-MB error and 0 calls", err, calls)
		}
	})

	t.Run("multiple files exceeding 3 MB total", func(t *testing.T) {
		part1 := createSparseTestFile(t, dir, "part1.bin", 2<<20)
		part2 := createSparseTestFile(t, dir, "part2.bin", 2<<20)
		_, calls, err := runMailCommand(t, []string{"mail", "send"},
			[]string{"--to", "a@example.com", "--subject", "s", "--body", "b", "--attach", part1, "--attach", part2},
			func(req *http.Request) *http.Response {
				t.Fatal("unexpected Graph request")
				return nil
			})
		if err == nil || !strings.Contains(err.Error(), "under 3 MB") || calls != 0 {
			t.Fatalf("err = %v, calls = %d; want under-3-MB error and 0 calls", err, calls)
		}
	})

	t.Run("file just under 3 MB is accepted in dry-run", func(t *testing.T) {
		okFile := createSparseTestFile(t, dir, "ok.bin", graphapi.MaxInlineAttachmentBytes-1)
		out, calls, err := runMailCommand(t, []string{"mail", "send"},
			[]string{"--to", "a@example.com", "--subject", "s", "--body", "b", "--attach", okFile, "--dry-run"},
			func(req *http.Request) *http.Response {
				t.Fatal("unexpected Graph request")
				return nil
			})
		if err != nil || calls != 0 {
			t.Fatalf("err = %v, calls = %d", err, calls)
		}
		if !strings.Contains(out, "Attachments: 1 file(s)") {
			t.Fatalf("unexpected dry-run output: %s", out)
		}
	})
}

func TestDetectAttachmentContentType(t *testing.T) {
	zipHeader := []byte("PK\x03\x04\x14\x00\x00\x00")

	tests := []struct {
		name string
		path string
		data []byte
		want string
	}{
		{
			name: "docx with zip magic bytes",
			path: "/tmp/report.docx",
			data: zipHeader,
			want: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		},
		{
			name: "uppercase DOCX with zip magic bytes",
			path: "/tmp/REPORT.DOCX",
			data: zipHeader,
			want: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		},
		{
			name: "xlsx with zip magic bytes",
			path: "/tmp/budget.xlsx",
			data: zipHeader,
			want: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		},
		{
			name: "pptx with zip magic bytes",
			path: "/tmp/slides.pptx",
			data: zipHeader,
			want: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		},
		{
			name: "zip archive stays application/zip",
			path: "/tmp/archive.zip",
			data: zipHeader,
			want: "application/zip",
		},
		{
			name: "extensionless binary falls back to DetectContentType",
			path: "/tmp/blob",
			data: []byte{0x00, 0x01, 0x02, 0x03},
			want: "application/octet-stream",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := detectAttachmentContentType(tc.path, tc.data)
			if got != tc.want {
				t.Fatalf("detectAttachmentContentType(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestMailSendAttachmentSendsExtensionContentType(t *testing.T) {
	dir := t.TempDir()
	docxPath := filepath.Join(dir, "proposal.docx")
	// Real .docx files start with a ZIP local file header; http.DetectContentType
	// would report application/zip instead of the WordprocessingML MIME type.
	if err := os.WriteFile(docxPath, []byte("PK\x03\x04\x14\x00\x00\x00fake-docx"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotContentType string
	_, calls, err := runMailCommand(t, []string{"mail", "send"},
		[]string{"--to", "a@example.com", "--subject", "Proposal", "--body", "See attached", "--attach", docxPath},
		func(req *http.Request) *http.Response {
			body, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				t.Fatal(readErr)
			}
			var payload struct {
				Message struct {
					Attachments []struct {
						Name        string `json:"name"`
						ContentType string `json:"contentType"`
					} `json:"attachments"`
				} `json:"message"`
			}
			if unmarshalErr := json.Unmarshal(body, &payload); unmarshalErr != nil {
				t.Fatal(unmarshalErr)
			}
			if len(payload.Message.Attachments) != 1 {
				t.Fatalf("got %d attachments, want 1", len(payload.Message.Attachments))
			}
			gotContentType = payload.Message.Attachments[0].ContentType
			return graphJSONResponse(req, `{}`)
		})
	if err != nil {
		t.Fatalf("mail send: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	want := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	if gotContentType != want {
		t.Fatalf("contentType = %q, want %q", gotContentType, want)
	}
}
