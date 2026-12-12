package cmd

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rlrghb/olkcli/internal/secrets"
)

type blockingPromptStore struct {
	ctx     context.Context
	entered chan struct{}
	calls   atomic.Int32
}

func (s *blockingPromptStore) Get(string) (string, error) {
	if s.calls.Add(1) == 1 {
		return "", errors.New("first call ended")
	}
	close(s.entered)
	<-s.ctx.Done()
	return "", s.ctx.Err()
}
func (*blockingPromptStore) Set(string, string) error { return nil }
func (*blockingPromptStore) Delete(string) error      { return nil }
func (*blockingPromptStore) Keys() ([]string, error)  { return nil, nil }

func TestMCPSharedStoreUsesServerCancellation(t *testing.T) {
	t.Setenv("OLK_CONFIG_DIR", t.TempDir())
	t.Setenv("OLK_ACCOUNT", "alice@example.com")
	serverCtx, stop := context.WithCancel(context.Background())
	defer stop()
	var store *blockingPromptStore
	previous := newKeyringStore
	newKeyringStore = func(ctx context.Context) (secrets.Store, error) {
		store = &blockingPromptStore{ctx: ctx, entered: make(chan struct{})}
		return store, nil
	}
	t.Cleanup(func() { newKeyringStore = previous })
	_, bindings, err := buildMCPServer(&mcpConfig{env: callEnv{signalCtx: serverCtx, account: "alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	var binding *toolBinding
	for _, b := range bindings {
		if b.name == "mail_list" {
			binding = b
			break
		}
	}
	if binding == nil {
		t.Fatal("mail_list binding not found")
	}
	handler := makeHandler(binding)
	req := &mcp.CallToolRequest{}
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	_, err = handler(firstCtx, req)
	cancelFirst()
	if err != nil {
		t.Fatal(err)
	}
	if store == nil {
		t.Fatal("store was not initialized")
	}
	if err := store.ctx.Err(); err != nil {
		t.Fatalf("cached store canceled with first call: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := handler(context.Background(), req); done <- err }()
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("second call did not reach store")
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool remained blocked after server cancellation")
	}
}
