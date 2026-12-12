package secrets

import (
	"errors"
	"fmt"
	"io"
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

func envWithTempDir(base []string, tmpDir string) []string {
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		if strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "TMP=") || strings.HasPrefix(kv, "TEMP=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TMPDIR="+tmpDir, "TMP="+tmpDir, "TEMP="+tmpDir)
}

func writeReadyFile(path, content string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func waitForReadyFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			return string(data)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ReadFile(%q): %v", path, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ready file %q", path)
	return ""
}

func TestAtomicFileKeyringCrossProcessInitHelper(t *testing.T) {
	if os.Getenv("GO_WANT_CROSS_PROCESS_INIT_HELPER") != "1" {
		return
	}

	dir := os.Getenv("OLK_TEST_KEYRING_DIR")
	key := os.Getenv("OLK_TEST_KEY")
	data := os.Getenv("OLK_TEST_DATA")
	readyFile := os.Getenv("OLK_TEST_READY_FILE")

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	ring.beforeStageLock = func(tmpDir string) error {
		f, createErr := os.OpenFile(filepath.Join(tmpDir, stagingLockName), os.O_RDWR|os.O_CREATE, 0o600)
		if createErr != nil {
			return createErr
		}
		if closeErr := f.Close(); closeErr != nil {
			return closeErr
		}
		if err := writeReadyFile(readyFile, tmpDir); err != nil {
			return err
		}
		_, _ = io.ReadAll(os.Stdin)
		return nil
	}
	if err := ring.Set(keyring.Item{Key: key, Data: []byte(data)}); err != nil {
		t.Fatalf("Set: %v", err)
	}
}

func TestAtomicFileKeyringCrossProcessRemoveHelper(t *testing.T) {
	if os.Getenv("GO_WANT_CROSS_PROCESS_REMOVE_HELPER") != "1" {
		return
	}

	dir := os.Getenv("OLK_TEST_KEYRING_DIR")
	key := os.Getenv("OLK_TEST_KEY")
	wantNotExist := os.Getenv("OLK_TEST_WANT_NOT_EXIST") == "1"

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	err = ring.Remove(key)
	if wantNotExist {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Remove = %v, want os.ErrNotExist", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestAtomicFileKeyringCrossProcessDifferentTempDirs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keyring")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	tmpA := t.TempDir()
	tmpB := t.TempDir()

	t.Setenv("TMPDIR", tmpA)
	t.Setenv("TMP", tmpA)
	t.Setenv("TEMP", tmpA)
	lockA := stagingCoordinatorLockPath(dir)

	t.Setenv("TMPDIR", tmpB)
	t.Setenv("TMP", tmpB)
	t.Setenv("TEMP", tmpB)
	lockB := stagingCoordinatorLockPath(dir)

	if lockA != lockB {
		t.Fatalf("coordinator lock path differed across temp dirs: %q vs %q", lockA, lockB)
	}

	key := TokenKey("someone@example.com")
	otherKey := TokenKey("other@example.com")
	readyFile := filepath.Join(t.TempDir(), "ready")

	writerCmd := exec.Command(os.Args[0], "-test.run=^TestAtomicFileKeyringCrossProcessInitHelper$")
	writerCmd.Env = append(envWithTempDir(os.Environ(), tmpA),
		"GO_WANT_CROSS_PROCESS_INIT_HELPER=1",
		"OLK_TEST_KEYRING_DIR="+dir,
		"OLK_TEST_KEY="+key,
		"OLK_TEST_DATA=persisted-token",
		"OLK_TEST_READY_FILE="+readyFile,
	)
	writerStdin, err := writerCmd.StdinPipe()
	if err != nil {
		t.Fatalf("writer StdinPipe: %v", err)
	}
	if err := writerCmd.Start(); err != nil {
		t.Fatalf("writer Start: %v", err)
	}
	writerDone := make(chan error, 1)
	go func() {
		writerDone <- writerCmd.Wait()
	}()

	tmpDir := waitForReadyFile(t, readyFile)

	sweeperCmd := exec.Command(os.Args[0], "-test.run=^TestAtomicFileKeyringCrossProcessRemoveHelper$")
	sweeperCmd.Env = append(envWithTempDir(os.Environ(), tmpB),
		"GO_WANT_CROSS_PROCESS_REMOVE_HELPER=1",
		"OLK_TEST_KEYRING_DIR="+dir,
		"OLK_TEST_KEY="+otherKey,
		"OLK_TEST_WANT_NOT_EXIST=1",
	)
	if err := sweeperCmd.Start(); err != nil {
		_ = writerStdin.Close()
		t.Fatalf("sweeper Start: %v", err)
	}
	sweeperDone := make(chan error, 1)
	go func() {
		sweeperDone <- sweeperCmd.Wait()
	}()

	select {
	case err := <-sweeperDone:
		_ = writerStdin.Close()
		t.Fatalf("sweeper finished before writer released coordinator lock (err=%v)", err)
	case <-time.After(100 * time.Millisecond):
	}

	if _, err := os.Stat(tmpDir); err != nil {
		_ = writerStdin.Close()
		t.Fatalf("staging dir %q removed while writer was initializing: %v", tmpDir, err)
	}

	if err := writerStdin.Close(); err != nil {
		t.Fatalf("close writerStdin: %v", err)
	}
	if err := <-writerDone; err != nil {
		t.Fatalf("writer failed: %v", err)
	}
	if err := <-sweeperDone; err != nil {
		t.Fatalf("sweeper failed: %v", err)
	}

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	got, err := ring.Get(key)
	if err != nil {
		t.Fatalf("Get after cross-process write/sweep: %v", err)
	}
	if string(got.Data) != "persisted-token" {
		t.Fatalf("stored data = %q, want %q", got.Data, "persisted-token")
	}
}

func TestAtomicFileKeyringStagedCrashHelper(t *testing.T) {
	if os.Getenv("GO_WANT_STAGED_CRASH_HELPER") != "1" {
		return
	}

	dir := os.Getenv("OLK_TEST_KEYRING_DIR")
	key := os.Getenv("OLK_TEST_KEY")
	data := os.Getenv("OLK_TEST_DATA")
	readyFile := os.Getenv("OLK_TEST_READY_FILE")
	crash := os.Getenv("OLK_TEST_CRASH") == "1"

	ring, err := newAtomicFileKeyring(&keyring.Config{
		FileDir:          dir,
		FilePasswordFunc: keyring.FixedStringPrompt("secret"),
	})
	if err != nil {
		t.Fatalf("newAtomicFileKeyring: %v", err)
	}
	ring.beforeCommit = func(string) error {
		if err := writeReadyFile(readyFile, "staged"); err != nil {
			return err
		}
		_, _ = io.ReadAll(os.Stdin)
		if crash {
			os.Exit(1)
		}
		return nil
	}
	if err := ring.Set(keyring.Item{Key: key, Data: []byte(data)}); err != nil {
		t.Fatalf("Set: %v", err)
	}
}

func TestAtomicFileKeyringRemoveCoordinatesWithInFlightWrite(t *testing.T) {
	t.Run("writer crashes after staging", func(t *testing.T) {
		dir := t.TempDir()
		key := TokenKey("someone@example.com")

		ring, err := newAtomicFileKeyring(&keyring.Config{
			FileDir:          dir,
			FilePasswordFunc: keyring.FixedStringPrompt("secret"),
		})
		if err != nil {
			t.Fatalf("newAtomicFileKeyring: %v", err)
		}
		if err := ring.Set(keyring.Item{Key: key, Data: []byte("initial-token")}); err != nil {
			t.Fatalf("initial Set: %v", err)
		}

		readyFile := filepath.Join(t.TempDir(), "ready")
		writerCmd := exec.Command(os.Args[0], "-test.run=^TestAtomicFileKeyringStagedCrashHelper$")
		writerCmd.Env = append(os.Environ(),
			"GO_WANT_STAGED_CRASH_HELPER=1",
			"OLK_TEST_KEYRING_DIR="+dir,
			"OLK_TEST_KEY="+key,
			"OLK_TEST_DATA=staged-token",
			"OLK_TEST_READY_FILE="+readyFile,
			"OLK_TEST_CRASH=1",
		)
		writerStdin, err := writerCmd.StdinPipe()
		if err != nil {
			t.Fatalf("writer StdinPipe: %v", err)
		}
		if err := writerCmd.Start(); err != nil {
			t.Fatalf("writer Start: %v", err)
		}
		writerDone := make(chan error, 1)
		go func() {
			writerDone <- writerCmd.Wait()
		}()

		waitForReadyFile(t, readyFile)

		removeDone := make(chan error, 1)
		go func() {
			removeDone <- ring.Remove(key)
		}()

		select {
		case err := <-removeDone:
			_ = writerStdin.Close()
			t.Fatalf("Remove returned while write was in flight (err=%v)", err)
		case <-time.After(50 * time.Millisecond):
		}

		if err := writerStdin.Close(); err != nil {
			t.Fatalf("close writerStdin: %v", err)
		}
		if err := <-writerDone; err == nil {
			t.Fatal("crash helper exited with code 0, want non-zero")
		}
		if err := <-removeDone; err != nil {
			t.Fatalf("Remove: %v", err)
		}

		if got := countStagingDirs(t, dir); got != 0 {
			t.Fatalf("staging dirs after Remove = %d, want 0", got)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("dir entries after Remove = %d, want 0", len(entries))
		}
		if _, err := ring.Get(key); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("Get after Remove = %v, want ErrKeyNotFound", err)
		}
	})

	t.Run("writer commits before logout finishes", func(t *testing.T) {
		dir := t.TempDir()
		key := TokenKey("someone@example.com")

		ring, err := newAtomicFileKeyring(&keyring.Config{
			FileDir:          dir,
			FilePasswordFunc: keyring.FixedStringPrompt("secret"),
		})
		if err != nil {
			t.Fatalf("newAtomicFileKeyring: %v", err)
		}

		readyFile := filepath.Join(t.TempDir(), "ready")
		writerCmd := exec.Command(os.Args[0], "-test.run=^TestAtomicFileKeyringStagedCrashHelper$")
		writerCmd.Env = append(os.Environ(),
			"GO_WANT_STAGED_CRASH_HELPER=1",
			"OLK_TEST_KEYRING_DIR="+dir,
			"OLK_TEST_KEY="+key,
			"OLK_TEST_DATA=new-token",
			"OLK_TEST_READY_FILE="+readyFile,
			"OLK_TEST_CRASH=0",
		)
		writerStdin, err := writerCmd.StdinPipe()
		if err != nil {
			t.Fatalf("writer StdinPipe: %v", err)
		}
		if err := writerCmd.Start(); err != nil {
			t.Fatalf("writer Start: %v", err)
		}
		writerDone := make(chan error, 1)
		go func() {
			writerDone <- writerCmd.Wait()
		}()

		waitForReadyFile(t, readyFile)

		removeDone := make(chan error, 1)
		go func() {
			removeDone <- ring.Remove(key)
		}()

		select {
		case err := <-removeDone:
			_ = writerStdin.Close()
			t.Fatalf("Remove returned while write was in flight (err=%v)", err)
		case <-time.After(50 * time.Millisecond):
		}

		if err := writerStdin.Close(); err != nil {
			t.Fatalf("close writerStdin: %v", err)
		}
		if err := <-writerDone; err != nil {
			t.Fatalf("writer failed: %v", err)
		}
		if err := <-removeDone; err != nil {
			t.Fatalf("Remove: %v", err)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("dir entries after Remove = %d, want 0", len(entries))
		}
		if _, err := ring.Get(key); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("Get after Remove = %v, want ErrKeyNotFound", err)
		}
	})
}
