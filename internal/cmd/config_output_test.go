package cmd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/rlrghb/olkcli/internal/config"
)

func runConfigOutput(t *testing.T, args ...string) string {
	t.Helper()
	cli := &CLI{}
	parser, err := newKongParser(cli)
	if err != nil {
		t.Fatal(err)
	}
	kctx, err := parser.Parse(append([]string{"config"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	output, _, err := captureStd(func() error {
		return kctx.Run(&RunContext{Ctx: context.Background(), Flags: &cli.RootFlags})
	})
	if err != nil {
		t.Fatal(err)
	}
	return output
}

func assertConfigJSON(t *testing.T, output, want string, resultsOnly bool) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output), &raw); err != nil {
		t.Fatalf("expected JSON, got %q: %v", output, err)
	}
	if resultsOnly {
		if len(raw) != 1 {
			t.Fatalf("expected bare timezone object, got %s", output)
		}
	} else {
		var count int
		if err := json.Unmarshal(raw["count"], &count); err != nil || count != 1 {
			t.Fatalf("expected count 1, got %s: %v", output, err)
		}
		var results map[string]json.RawMessage
		if err := json.Unmarshal(raw["results"], &results); err != nil {
			t.Fatalf("expected results object, got %s: %v", output, err)
		}
		raw = results
	}
	if len(raw) != 1 || string(raw["timezone"]) != `"`+want+`"` {
		t.Fatalf("expected timezone %q, got %s", want, output)
	}
}

func TestConfigTimezoneJSONOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OLK_CONFIG_DIR", filepath.Join(home, "config", "olk"))
	t.Setenv("OLK_JSON", "false")
	t.Setenv("OLK_PLAIN", "false")
	t.Setenv("OLK_RESULTS_ONLY", "false")
	t.Setenv("OLK_TIMEZONE", "")

	assertConfigJSON(t, runConfigOutput(t, "get", "timezone", "--json"), "", false)
	assertConfigJSON(t, runConfigOutput(t, "get", "timezone", "--json", "--results-only"), "", true)

	assertConfigJSON(t, runConfigOutput(t, "set", "timezone", "America/New_York", "--json"), "America/New_York", false)
	assertConfigJSON(t, runConfigOutput(t, "set", "timezone", "America/New_York", "--json", "--results-only"), "America/New_York", true)
	assertConfigJSON(t, runConfigOutput(t, "get", "timezone", "--json"), "America/New_York", false)
	assertConfigJSON(t, runConfigOutput(t, "get", "timezone", "--json", "--results-only"), "America/New_York", true)

	cfg, err := config.Load()
	if err != nil || cfg.GetTimezone() != "America/New_York" {
		t.Fatalf("saved timezone = %v, load error = %v", cfg, err)
	}
}

func TestConfigTimezoneTextOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OLK_CONFIG_DIR", filepath.Join(home, "config", "olk"))
	t.Setenv("OLK_JSON", "false")
	t.Setenv("OLK_PLAIN", "false")
	t.Setenv("OLK_RESULTS_ONLY", "false")

	if got := runConfigOutput(t, "get", "timezone"); got != "Local (not set)\n" {
		t.Fatalf("unset human output = %q", got)
	}
	for _, flag := range []string{"", "--plain"} {
		args := []string{"set", "timezone", "America/New_York"}
		if flag != "" {
			args = append(args, flag)
		}
		if got := runConfigOutput(t, args...); got != "timezone = America/New_York\n" {
			t.Fatalf("set output with %q = %q", flag, got)
		}
		args = []string{"get", "timezone"}
		if flag != "" {
			args = append(args, flag)
		}
		if got := runConfigOutput(t, args...); got != "America/New_York\n" {
			t.Fatalf("get output with %q = %q", flag, got)
		}
	}
}
