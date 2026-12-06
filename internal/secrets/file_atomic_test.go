package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/99designs/keyring"
)

func TestOpenKeyringUsesAtomicFileBackend(t *testing.T) {
	dir := t.TempDir()
	ring, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("test"),
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}
	if _, ok := ring.(*atomicFileKeyring); !ok {
		t.Fatalf("ring type = %T, want *atomicFileKeyring", ring)
	}
}

func TestOpenKeyringFallsBackToAtomicFileBackend(t *testing.T) {
	dir := t.TempDir()
	ring, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.BackendType("nonexistent"), keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("test"),
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}
	if _, ok := ring.(*atomicFileKeyring); !ok {
		t.Fatalf("ring type = %T, want *atomicFileKeyring", ring)
	}
}

func TestOpenKeyringDoesNotUseFileBackendWhenDisallowed(t *testing.T) {
	_, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.BackendType("nonexistent")},
		FileDir:          t.TempDir(),
		FilePasswordFunc: keyring.FixedStringPrompt("test"),
	})
	if err == nil {
		t.Fatal("openKeyring succeeded, want error when no allowed backend is available")
	}
}

func TestAtomicFileKeyringInteroperatesWithUpstreamFileBackend(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	// Seed with upstream 99designs/keyring FileBackend to simulate existing tokens.
	upstream, err := keyring.Open(keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("open upstream file keyring: %v", err)
	}
	if err := upstream.Set(keyring.Item{Key: key, Data: []byte("v1"), Label: "l1"}); err != nil {
		t.Fatalf("upstream Set: %v", err)
	}

	ring, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}

	got, err := ring.Get(key)
	if err != nil {
		t.Fatalf("Get seeded item: %v", err)
	}
	if string(got.Data) != "v1" || got.Label != "l1" {
		t.Fatalf("got = %+v, want data=v1 label=l1", got)
	}

	// Update via atomicFileKeyring and verify upstream FileBackend can still read it.
	if err := ring.Set(keyring.Item{Key: key, Data: []byte("v2"), Label: "l2"}); err != nil {
		t.Fatalf("atomic Set: %v", err)
	}
	fromUpstream, err := upstream.Get(key)
	if err != nil {
		t.Fatalf("upstream Get after atomic Set: %v", err)
	}
	if string(fromUpstream.Data) != "v2" || fromUpstream.Label != "l2" {
		t.Fatalf("upstream got = %+v, want data=v2 label=l2", fromUpstream)
	}

	if _, err := ring.GetMetadata(key); err != nil {
		t.Fatalf("GetMetadata: %v", err)
	}

	if runtime.GOOS != "windows" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("dir entries = %d, want 1", len(entries))
		}
		info, err := entries[0].Info()
		if err != nil {
			t.Fatalf("entry Info: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file perm = %o, want 0600", perm)
		}
	}

	if err := ring.Remove(key); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := ring.Get(key); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Get after Remove = %v, want ErrKeyNotFound", err)
	}
}

func TestAtomicFileKeyringPreservesExistingItemOnFailedWrite(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}

	if err := ring.Set(keyring.Item{Key: key, Data: []byte("valid-token")}); err != nil {
		t.Fatalf("initial Set: %v", err)
	}

	errCrash := errors.New("simulated crash before rename")
	ring.beforeCommit = func(string) error { return errCrash }

	if err := ring.Set(keyring.Item{Key: key, Data: []byte("replacement-token")}); !errors.Is(err, errCrash) {
		t.Fatalf("failing Set error = %v, want %v", err, errCrash)
	}

	// Staging directory must be cleaned up and original item must remain intact.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpDirPrefix) {
			t.Errorf("leftover staging entry %q after failed Set", e.Name())
		}
	}

	got, err := ring.Get(key)
	if err != nil {
		t.Fatalf("Get after failed Set: %v", err)
	}
	if string(got.Data) != "valid-token" {
		t.Fatalf("stored data = %q, want %q", got.Data, "valid-token")
	}
}

func TestAtomicFileKeyringKeysFiltersStagingDirectories(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	ring, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}

	if err := ring.Set(keyring.Item{Key: key, Data: []byte("tok")}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, tmpDirPrefix+"stale"), 0o700); err != nil {
		t.Fatalf("Mkdir stale staging dir: %v", err)
	}

	keys, err := ring.Keys()
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != 1 || keys[0] != key {
		t.Fatalf("Keys = %v, want [%s]", keys, key)
	}
}

func TestAtomicFileKeyringPromptsOnceAndHidesStagingDir(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	var prompts atomic.Int32
	var seenPrompt string
	ring, err := openKeyring(&keyring.Config{
		AllowedBackends: []keyring.BackendType{keyring.FileBackend},
		FileDir:         dir,
		FilePasswordFunc: func(prompt string) (string, error) {
			prompts.Add(1)
			seenPrompt = prompt
			return "secret", nil
		},
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}

	if err := ring.Set(keyring.Item{Key: key, Data: []byte("v1")}); err != nil {
		t.Fatalf("first Set: %v", err)
	}
	if _, err := ring.Get(key); err != nil {
		t.Fatalf("first Get: %v", err)
	}
	if err := ring.Set(keyring.Item{Key: key, Data: []byte("v2")}); err != nil {
		t.Fatalf("second Set: %v", err)
	}

	if prompts.Load() != 1 {
		t.Fatalf("password prompt called %d times, want 1", prompts.Load())
	}
	if strings.Contains(seenPrompt, tmpDirPrefix) {
		t.Fatalf("prompt %q leaked staging directory prefix", seenPrompt)
	}
	if !strings.Contains(seenPrompt, dir) {
		t.Fatalf("prompt %q did not reference keyring directory %q", seenPrompt, dir)
	}
}

func TestAtomicFileKeyringConcurrentReadsNeverSeePartialWrite(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	ring, err := openKeyring(&keyring.Config{
		AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("openKeyring: %v", err)
	}

	if err := ring.Set(keyring.Item{Key: key, Data: []byte("initial")}); err != nil {
		t.Fatalf("seed Set: %v", err)
	}

	const writers = 2
	const readers = 4
	const iterations = 15

	var wg sync.WaitGroup
	errCh := make(chan error, writers*iterations+readers*iterations)

	for w := range writers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				val := fmt.Sprintf("writer-%d-iter-%d", id, i)
				if err := ring.Set(keyring.Item{Key: key, Data: []byte(val)}); err != nil {
					errCh <- fmt.Errorf("writer %d iter %d: %w", id, i, err)
					return
				}
			}
		}(w)
	}

	for r := range readers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				item, err := ring.Get(key)
				if err != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, i, err)
					return
				}
				if len(item.Data) == 0 {
					errCh <- fmt.Errorf("reader %d iter %d: got empty data", id, i)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
