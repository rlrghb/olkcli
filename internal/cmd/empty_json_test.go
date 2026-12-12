package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func assertEmptyJSONEnvelope(t *testing.T, output string) {
	t.Helper()
	var env struct {
		Results []json.RawMessage `json:"results"`
		Count   int               `json:"count"`
	}
	if err := json.Unmarshal([]byte(output), &env); err != nil {
		t.Fatalf("expected valid JSON envelope, got %q: %v", output, err)
	}
	if env.Results == nil {
		t.Fatalf("expected non-nil results array, got null in %q", output)
	}
	if len(env.Results) != 0 || env.Count != 0 {
		t.Fatalf("expected empty results and count=0, got len=%d count=%d in %q", len(env.Results), env.Count, output)
	}
}

func TestEmptyResultsJSONOutput(t *testing.T) {
	emptyValueResponder := func(req *http.Request) *http.Response {
		return graphJSONResponse(req, `{"value":[]}`)
	}

	tests := []struct {
		name string
		path []string
		args []string
	}{
		{
			name: "mail attachments list",
			path: []string{"mail", "attachments"},
			args: []string{"message-id", "--json"},
		},
		{
			name: "mail attachments save",
			path: []string{"mail", "attachments"},
			args: []string{"message-id", "--save", "--out", filepath.Join(t.TempDir(), "unused"), "--json"},
		},
		{
			name: "calendar attachments list",
			path: []string{"calendar", "attachments", "list"},
			args: []string{"event-id", "--json"},
		},
		{
			name: "todo attach list",
			path: []string{"todo", "attach", "list"},
			args: []string{"task-id", "--list", "list-id", "--json"},
		},
		{
			name: "drive versions",
			path: []string{"drive", "versions"},
			args: []string{"item-id", "--drive-id", "drive-id", "--json"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			output, _, err := runMailCommand(t, tc.path, tc.args, emptyValueResponder)
			if err != nil {
				t.Fatalf("command failed: %v", err)
			}
			assertEmptyJSONEnvelope(t, output)
		})
	}

	t.Run("mail attachments save does not create out dir when empty", func(t *testing.T) {
		outDir := filepath.Join(t.TempDir(), "should-not-exist")
		output, _, err := runMailCommand(
			t,
			[]string{"mail", "attachments"},
			[]string{"message-id", "--save", "--out", outDir, "--json"},
			emptyValueResponder,
		)
		if err != nil {
			t.Fatalf("command failed: %v", err)
		}
		assertEmptyJSONEnvelope(t, output)
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("expected %q not to be created, stat err = %v", outDir, statErr)
		}
	})
}

func TestAuthListAndStatusEmptyJSONOutput(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	memStore := &memSecretsStore{data: map[string]string{}}

	t.Run("auth list empty", func(t *testing.T) {
		runCtx := &RunContext{
			Ctx:   context.Background(),
			Flags: &RootFlags{JSON: true},
			store: memStore,
		}
		output, _, err := captureStd(func() error {
			return (&AuthListCmd{}).Run(runCtx)
		})
		if err != nil {
			t.Fatalf("AuthListCmd.Run: %v", err)
		}
		assertEmptyJSONEnvelope(t, output)
	})

	t.Run("auth status unconfigured", func(t *testing.T) {
		runCtx := &RunContext{
			Ctx:   context.Background(),
			Flags: &RootFlags{JSON: true},
			store: memStore,
		}
		output, _, err := captureStd(func() error {
			return (&AuthStatusCmd{}).Run(runCtx)
		})
		if err != nil {
			t.Fatalf("AuthStatusCmd.Run: %v", err)
		}
		var env struct {
			Results struct {
				Account       string `json:"account"`
				Authenticated bool   `json:"authenticated"`
				Status        string `json:"status"`
			} `json:"results"`
			Count int `json:"count"`
		}
		if err := json.Unmarshal([]byte(output), &env); err != nil {
			t.Fatalf("expected valid JSON envelope, got %q: %v", output, err)
		}
		if env.Count != 0 || env.Results.Authenticated || env.Results.Status != "unconfigured" {
			t.Fatalf("unexpected auth status JSON: %+v", env)
		}
		var raw struct {
			Results map[string]any `json:"results"`
		}
		if err := json.Unmarshal([]byte(output), &raw); err != nil {
			t.Fatalf("expected valid JSON envelope, got %q: %v", output, err)
		}
		if _, hasAccount := raw.Results["account"]; hasAccount {
			t.Fatalf("expected account field to be omitted when unconfigured, got %+v", raw.Results)
		}
	})
}
