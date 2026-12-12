//go:build !windows

package secrets

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/99designs/keyring"
	"golang.org/x/term"
)

func TestStderrPromptWithContextRestoresTermStateOnCancel(t *testing.T) {
	origOpen := openPromptTTY
	origRead := readPassword
	origGetState := getTermState
	origRestore := restoreTermState
	t.Cleanup(func() {
		openPromptTTY = origOpen
		readPassword = origRead
		getTermState = origGetState
		restoreTermState = origRestore
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer w.Close()

	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	var restored atomic.Bool
	openPromptTTY = func() (*os.File, error) { return r, nil }
	getTermState = func(int) (*term.State, error) { return &term.State{}, nil }
	restoreTermState = func(int, *term.State) error {
		restored.Store(true)
		return nil
	}
	readPassword = func(int) ([]byte, error) {
		close(entered)
		<-release
		return nil, errors.New("unblocked")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type promptRes struct {
		pw  string
		err error
	}
	done := make(chan promptRes, 1)
	go func() {
		pw, promptErr := stderrPromptWithContext(ctx, "Enter passphrase")
		done <- promptRes{pw: pw, err: promptErr}
	}()

	<-entered
	cancel()

	select {
	case res := <-done:
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", res.err)
		}
		if res.pw != "" {
			t.Fatalf("pw = %q, want empty", res.pw)
		}
		if !restored.Load() {
			t.Fatal("expected terminal state to be restored on cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stderrPromptWithContext did not return after context cancellation")
	}
}

func TestKeyringPasswordPromptExitsOnSIGTERM(t *testing.T) {
	dir := t.TempDir()

	cmd := exec.Command(os.Args[0], "-test.run=^TestKeyringPasswordPromptSIGTERMHelper$")
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "OLK_KEYRING_PASSWORD=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"OLK_TEST_KEYRING_SIGNAL_HELPER=1",
		"OLK_TEST_KEYRING_DIR="+dir,
	)
	cmd.Env = env

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	ready := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if scanner.Text() == "READY" {
				ready <- nil
				return
			}
		}
		if scanErr := scanner.Err(); scanErr != nil {
			ready <- scanErr
			return
		}
		ready <- errors.New("child exited before signaling READY")
	}()

	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("waiting for child prompt readiness: %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("timed out waiting for child process to block at password prompt")
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("Signal(SIGTERM): %v", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case waitErr := <-waitCh:
		if waitErr == nil {
			t.Fatal("child exited with code 0 after SIGTERM, want non-zero")
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child process remained blocked at password prompt after SIGTERM")
	}
}

func TestKeyringPasswordPromptSIGTERMHelper(t *testing.T) {
	if os.Getenv("OLK_TEST_KEYRING_SIGNAL_HELPER") != "1" {
		return
	}
	os.Exit(runKeyringPasswordPromptSIGTERMHelper())
}

func runKeyringPasswordPromptSIGTERMHelper() int {
	baseCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r, w, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pipe: %v\n", err)
		return 2
	}
	defer w.Close()

	origOpen := openPromptTTY
	origRead := readPassword
	defer func() {
		openPromptTTY = origOpen
		readPassword = origRead
	}()

	openPromptTTY = func() (*os.File, error) { return r, nil }
	readPassword = func(fd int) ([]byte, error) {
		fmt.Fprintln(os.Stdout, "READY")
		var buf [1]byte
		_, readErr := syscall.Read(fd, buf[:])
		if readErr != nil {
			return nil, readErr
		}
		return nil, nil
	}

	cfg := keyringConfig(os.Getenv("OLK_TEST_KEYRING_DIR"), func(prompt string) (string, error) {
		return stderrPromptWithContext(baseCtx, prompt)
	})
	cfg.AllowedBackends = []keyring.BackendType{keyring.FileBackend}

	ring, err := openKeyring(&cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "openKeyring: %v\n", err)
		return 2
	}

	if err := ring.Set(keyring.Item{Key: TokenKey("user@example.com"), Data: []byte("secret")}); err != nil {
		return 1
	}
	return 0
}
