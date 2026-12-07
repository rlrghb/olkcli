package secrets

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestAtomicFileKeyringCrashHelper(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	dir := os.Getenv("OLK_TEST_KEYRING_DIR")
	key := os.Getenv("OLK_TEST_KEY")
	data := os.Getenv("OLK_TEST_DATA")

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	ring.beforeCommit = func(string) error {
		os.Exit(1)
		return nil
	}
	_ = ring.Set(keyring.Item{Key: key, Data: []byte(data)})
}

func runCrashBeforeCommit(t *testing.T, dir, key, data string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestAtomicFileKeyringCrashHelper$")
	cmd.Env = append(os.Environ(),
		"GO_WANT_HELPER_PROCESS=1",
		"OLK_TEST_KEYRING_DIR="+dir,
		"OLK_TEST_KEY="+key,
		"OLK_TEST_DATA="+data,
	)
	if err := cmd.Run(); err == nil {
		t.Fatal("crash helper exited with code 0, want non-zero")
	}
}

func countStagingDirs(t *testing.T, dir string) int {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), tmpDirPrefix) {
			count++
		}
	}
	return count
}

func TestAtomicFileKeyringCleansAbandonedStagingOnRemove(t *testing.T) {
	t.Run("committed item with interrupted update", func(t *testing.T) {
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

		runCrashBeforeCommit(t, dir, key, "replacement-token")

		if got := countStagingDirs(t, dir); got != 1 {
			t.Fatalf("staging dirs after crash = %d, want 1", got)
		}

		if err := ring.Remove(key); err != nil {
			t.Fatalf("Remove: %v", err)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir after Remove: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("dir entries after Remove = %d, want 0", len(entries))
		}
		if _, err := ring.Get(key); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("Get after Remove = %v, want ErrKeyNotFound", err)
		}
	})

	t.Run("new item with interrupted write", func(t *testing.T) {
		dir := t.TempDir()
		key := TokenKey("newuser@example.com")

		runCrashBeforeCommit(t, dir, key, "first-token")

		if got := countStagingDirs(t, dir); got != 1 {
			t.Fatalf("staging dirs after crash = %d, want 1", got)
		}

		ring, err := openKeyring(&keyring.Config{
			AllowedBackends:  []keyring.BackendType{keyring.FileBackend},
			FileDir:          dir,
			FilePasswordFunc: keyring.FixedStringPrompt("secret"),
		})
		if err != nil {
			t.Fatalf("openKeyring: %v", err)
		}

		// Opening the keyring should already clean up the abandoned staging dir.
		if got := countStagingDirs(t, dir); got != 0 {
			t.Fatalf("staging dirs after openKeyring = %d, want 0", got)
		}

		// Simulate another abandoned write occurring while ring is already open,
		// then verify Remove cleans it up even though no committed item exists.
		runCrashBeforeCommit(t, dir, key, "second-token")
		if got := countStagingDirs(t, dir); got != 1 {
			t.Fatalf("staging dirs after second crash = %d, want 1", got)
		}

		if err := ring.Remove(key); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Remove = %v, want os.ErrNotExist", err)
		}
		if got := countStagingDirs(t, dir); got != 0 {
			t.Fatalf("staging dirs after Remove = %d, want 0", got)
		}
	})
}

func TestAtomicFileKeyringPreservesActiveStagingDir(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	if err := ring.Set(keyring.Item{Key: key, Data: []byte("tok")}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	activeDir := filepath.Join(dir, tmpDirPrefix+"active")
	if err := os.Mkdir(activeDir, 0o700); err != nil {
		t.Fatalf("Mkdir active: %v", err)
	}
	activeLock, err := lockStagingDir(activeDir)
	if err != nil {
		t.Fatalf("lockStagingDir active: %v", err)
	}
	defer activeLock.Close()

	abandonedDir := filepath.Join(dir, tmpDirPrefix+"abandoned")
	if err := os.Mkdir(abandonedDir, 0o700); err != nil {
		t.Fatalf("Mkdir abandoned: %v", err)
	}
	abandonedLock, err := lockStagingDir(abandonedDir)
	if err != nil {
		t.Fatalf("lockStagingDir abandoned: %v", err)
	}
	if err := abandonedLock.Close(); err != nil {
		t.Fatalf("Close abandoned lock: %v", err)
	}

	if err := ring.Remove(key); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active staging dir should be preserved while locked: %v", err)
	}
	if _, err := os.Stat(abandonedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned staging dir stat = %v, want ErrNotExist", err)
	}

	// Once the active process releases its lock, subsequent cleanup removes it.
	if err := activeLock.Close(); err != nil {
		t.Fatalf("Close active lock: %v", err)
	}
	ring.cleanupAbandonedStaging()
	if _, err := os.Stat(activeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlocked staging dir stat = %v, want ErrNotExist", err)
	}
}

func TestAtomicFileKeyringCleansStaleLocklessStagingDir(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}

	freshDir := filepath.Join(dir, tmpDirPrefix+"fresh")
	if err := os.Mkdir(freshDir, 0o700); err != nil {
		t.Fatalf("Mkdir fresh: %v", err)
	}

	oldDir := filepath.Join(dir, tmpDirPrefix+"old")
	if err := os.Mkdir(oldDir, 0o700); err != nil {
		t.Fatalf("Mkdir old: %v", err)
	}
	past := time.Now().Add(-staleStagingAge - time.Minute)
	if err := os.Chtimes(oldDir, past, past); err != nil {
		t.Fatalf("Chtimes old: %v", err)
	}

	_ = ring.Remove(key)

	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("fresh lockless staging dir should be preserved: %v", err)
	}
	if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale lockless staging dir stat = %v, want ErrNotExist", err)
	}
}

func TestAtomicFileKeyringSweepWaitsForInitializingWriter(t *testing.T) {
	dir := t.TempDir()
	key := TokenKey("someone@example.com")
	otherKey := TokenKey("other@example.com")

	writer, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring writer: %v", err)
	}
	sweeper, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring sweeper: %v", err)
	}

	initReached := make(chan string, 1)
	releaseInit := make(chan struct{})
	writer.beforeStageLock = func(tmpDir string) error {
		// Create an unlocked .lock file to simulate the window right before
		// acquiring the staging lock; the sweeper must still block until
		// coordination finishes and must not delete tmpDir.
		f, createErr := os.OpenFile(filepath.Join(tmpDir, stagingLockName), os.O_RDWR|os.O_CREATE, 0o600)
		if createErr != nil {
			return createErr
		}
		if closeErr := f.Close(); closeErr != nil {
			return closeErr
		}
		initReached <- tmpDir
		<-releaseInit
		return nil
	}

	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- writer.Set(keyring.Item{Key: key, Data: []byte("persisted-token")})
	}()

	tmpDir := <-initReached

	sweepDone := make(chan error, 1)
	go func() {
		sweepDone <- sweeper.Remove(otherKey)
	}()

	// Give the sweeper time to attempt cleanup while the writer is paused
	// between creating the staging dir/.lock and locking it.
	select {
	case err := <-sweepDone:
		close(releaseInit)
		t.Fatalf("sweeper finished before initializing writer acquired staging lock (err=%v)", err)
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := os.Stat(tmpDir); err != nil {
		close(releaseInit)
		t.Fatalf("staging dir %q removed while writer was initializing: %v", tmpDir, err)
	}

	close(releaseInit)

	if err := <-writeErrCh; err != nil {
		t.Fatalf("writer.Set: %v", err)
	}
	if err := <-sweepDone; !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sweeper.Remove = %v, want os.ErrNotExist", err)
	}

	got, err := sweeper.Get(key)
	if err != nil {
		t.Fatalf("sweeper.Get after Set: %v", err)
	}
	if string(got.Data) != "persisted-token" {
		t.Fatalf("stored data = %q, want %q", got.Data, "persisted-token")
	}
}
