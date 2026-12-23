package terminal

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func shellFactory() (*exec.Cmd, error) {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd.exe", "/Q", "/D"), nil
	}
	return exec.Command("/bin/sh"), nil
}

func testInput() []byte {
	if runtime.GOOS == "windows" {
		return []byte("echo hello-term\r\nexit 7\r\n")
	}
	return []byte("echo hello-term\nexit 7\n")
}

func TestEchoOutputAndExitCode(t *testing.T) {
	var mu sync.Mutex
	var out strings.Builder
	exited := make(chan int, 1)

	mgr := NewManager(shellFactory,
		func(id, data string) {
			mu.Lock()
			out.WriteString(data)
			mu.Unlock()
		},
		func(id string, code int, err string) {
			exited <- code
		},
		4,
	)
	defer mgr.CloseAll()

	if err := mgr.Open("s1"); err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := mgr.Input("s1", testInput()); err != nil {
		t.Fatalf("input: %v", err)
	}

	select {
	case code := <-exited:
		if code != 7 {
			t.Fatalf("exit code = %d, want 7", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for exit")
	}

	mu.Lock()
	got := out.String()
	mu.Unlock()
	if !strings.Contains(got, "hello-term") {
		t.Fatalf("output = %q", got)
	}
}

func TestDuplicateUnknownAndMaxSessions(t *testing.T) {
	mgr := NewManager(shellFactory, nil, nil, 2)
	defer mgr.CloseAll()

	if err := mgr.Input("missing", []byte("x\n")); err == nil {
		t.Fatal("expected error on unknown id")
	}
	if err := mgr.Open("s1"); err != nil {
		t.Fatalf("open s1: %v", err)
	}
	if err := mgr.Open("s1"); err == nil {
		t.Fatal("expected duplicate session error")
	}
	if err := mgr.Open("s2"); err != nil {
		t.Fatalf("open s2: %v", err)
	}
	if err := mgr.Open("s3"); err == nil {
		t.Fatal("expected max sessions error")
	}
}

func TestCloseAndRace(t *testing.T) {
	exits := make(chan string, 10)
	mgr := NewManager(shellFactory,
		func(id, data string) {},
		func(id string, code int, err string) { exits <- id },
		8,
	)
	defer mgr.CloseAll()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("r-%d", i)
		if err := mgr.Open(id); err != nil {
			t.Fatalf("open %s: %v", id, err)
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_ = mgr.Input(id, []byte("echo ok\n"))
			}
		}(id)
	}
	wg.Wait()

	mgr.Close("r-0")
	if err := mgr.Input("r-0", []byte("echo after\n")); err == nil {
		t.Fatal("expected error after close")
	}
	mgr.CloseAll()

	seen := make(map[string]bool)
	deadline := time.After(3 * time.Second)
	for len(seen) < 4 {
		select {
		case id := <-exits:
			seen[id] = true
		case <-deadline:
			t.Fatalf("only %d/4 sessions exited", len(seen))
		}
	}
}

func TestOpenWithStartErrorCleansUp(t *testing.T) {
	mgr := NewManager(shellFactory, nil, nil, 1)
	defer mgr.CloseAll()

	badFactory := func() (*exec.Cmd, error) {
		return exec.Command("/nonexistent-binary-for-terminal-test"), nil
	}
	if err := mgr.OpenWith("s1", badFactory); err == nil {
		t.Fatal("expected start error")
	}
	// Session slot must remain free after start failure.
	if err := mgr.Open("s1"); err != nil {
		t.Fatalf("open after failed start: %v", err)
	}
}
