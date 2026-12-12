//go:build !windows

package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rlrghb/olkcli/internal/secrets"
)

type signalPromptStore struct {
	ctx   context.Context
	ready string
}

func (s *signalPromptStore) Get(string) (string, error) {
	if err := os.WriteFile(s.ready, []byte("ready"), 0o600); err != nil {
		return "", err
	}
	<-s.ctx.Done()
	return "", s.ctx.Err()
}
func (*signalPromptStore) Set(string, string) error { return nil }
func (*signalPromptStore) Delete(string) error      { return nil }
func (*signalPromptStore) Keys() ([]string, error)  { return nil, nil }

func TestMCPStorePromptSIGTERM(t *testing.T) {
	if os.Getenv("OLK_TEST_MCP_SIGNAL_HELPER") == "1" {
		newKeyringStore = func(ctx context.Context) (secrets.Store, error) {
			return &signalPromptStore{ctx: ctx, ready: os.Getenv("OLK_TEST_MCP_READY")}, nil
		}
		err := (&MCPCmd{}).Run(&RunContext{Flags: &RootFlags{Account: "alice@example.com"}})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPStorePromptSIGTERM$")
	cmd.Env = append(os.Environ(), "OLK_TEST_MCP_SIGNAL_HELPER=1", "OLK_TEST_MCP_READY="+ready, "OLK_CONFIG_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	_, err = fmt.Fprint(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n"+`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mail_list","arguments":{}}}`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("MCP call did not reach the password prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("MCP server remained blocked after SIGTERM")
	}
}
