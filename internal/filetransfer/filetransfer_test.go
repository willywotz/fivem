package filetransfer

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestSequentialTransfer(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)
	if err := w.Begin("t1", "hello.txt", "", 11); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := w.Write("t1", 0, []byte("hello ")); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	if err := w.Write("t1", 6, []byte("world")); err != nil {
		t.Fatalf("write 2: %v", err)
	}
	res, err := w.End("t1")
	if err != nil {
		t.Fatalf("end: %v", err)
	}
	wantPath := filepath.Join(dir, "hello.txt")
	if res.Path != wantPath || res.Bytes != 11 {
		t.Fatalf("res = %+v", res)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil || string(got) != "hello world" {
		t.Fatalf("content = %q err %v", got, err)
	}
}

func TestOffsetGapAndOverlapAbortAndRemove(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int64
	}{
		{"gap", 5},
		{"overlap", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			w := NewWriter(dir)
			if err := w.Begin("t1", "a.bin", "", 0); err != nil {
				t.Fatalf("begin: %v", err)
			}
			if err := w.Write("t1", 0, []byte("abcd")); err != nil {
				t.Fatalf("write 1: %v", err)
			}
			if err := w.Write("t1", tc.offset, []byte("x")); err == nil {
				t.Fatal("expected offset error")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("partial or temp file not removed: %v %v", entries, err)
			}
			if _, err := w.End("t1"); err == nil {
				t.Fatal("expected aborted transfer to be removed")
			}
		})
	}
}

func TestSizeOverflowAndMismatchRemoveFile(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)

	if err := w.Begin("over", "over.bin", "", 4); err != nil {
		t.Fatalf("begin over: %v", err)
	}
	if err := w.Write("over", 0, []byte("12345")); err == nil {
		t.Fatal("expected size overflow error")
	}
	if _, err := os.Stat(filepath.Join(dir, "over.bin")); !os.IsNotExist(err) {
		t.Fatal("overflow file was not removed")
	}

	if err := w.Begin("short", "short.bin", "", 10); err != nil {
		t.Fatalf("begin short: %v", err)
	}
	if err := w.Write("short", 0, []byte("123")); err != nil {
		t.Fatalf("write short: %v", err)
	}
	if _, err := w.End("short"); err == nil {
		t.Fatal("expected size mismatch error")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("mismatched or temp file not removed: %v %v", entries, err)
	}
}

func TestResolvePathAndBadNames(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "existing")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ResolvePath("f.txt", "", dir)
	if err != nil || got != filepath.Join(dir, "f.txt") {
		t.Fatalf("default = %q err %v", got, err)
	}
	got, err = ResolvePath("f.txt", sub, dir)
	if err != nil || got != filepath.Join(sub, "f.txt") {
		t.Fatalf("existing dir = %q err %v", got, err)
	}
	got, err = ResolvePath("f.txt", filepath.Join(dir, "newdir")+"/", dir)
	if err != nil || got != filepath.Join(dir, "newdir", "f.txt") {
		t.Fatalf("trailing slash = %q err %v", got, err)
	}
	got, err = ResolvePath("f.txt", filepath.Join(dir, "custom", "out.bin"), dir)
	if err != nil || got != filepath.Join(dir, "custom", "out.bin") {
		t.Fatalf("explicit file = %q err %v", got, err)
	}
	got, err = ResolvePath("f.txt", "out.bin", dir)
	if err != nil || got != filepath.Join(dir, "out.bin") {
		t.Fatalf("relative file = %q err %v", got, err)
	}

	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "../x", "a:b", "C:foo", "a\x00b"} {
		if _, err := ResolvePath(bad, "", dir); err == nil {
			t.Fatalf("expected error for bad name %q", bad)
		}
	}
}

func TestConcurrentTransfers(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("tr-%d", i)
			name := fmt.Sprintf("file-%d.txt", i)
			payload := fmt.Sprintf("payload-%d", i)
			if err := w.Begin(id, name, "", int64(len(payload))); err != nil {
				errs <- err
				return
			}
			if err := w.Write(id, 0, []byte(payload[:4])); err != nil {
				errs <- err
				return
			}
			if err := w.Write(id, 4, []byte(payload[4:])); err != nil {
				errs <- err
				return
			}
			res, err := w.End(id)
			if err != nil {
				errs <- err
				return
			}
			if res.Bytes != int64(len(payload)) {
				errs <- fmt.Errorf("bytes = %d", res.Bytes)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent error: %v", err)
	}
}

func TestCloseAllRemovesPartials(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)
	if err := w.Begin("p1", "p1.bin", "", 100); err != nil {
		t.Fatal(err)
	}
	if err := w.Write("p1", 0, []byte("part")); err != nil {
		t.Fatal(err)
	}
	w.CloseAll()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("partial or temp file not removed on CloseAll: %v %v", entries, err)
	}
	if err := w.Write("p1", 4, []byte("more")); err == nil {
		t.Fatal("expected write after CloseAll to fail")
	}
}

func TestAbortAndMismatchPreserveExistingTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := NewWriter(dir)

	// Abort must preserve the pre-existing file and remove its temp file.
	if err := w.Begin("t1", "keep.txt", "", 10); err != nil {
		t.Fatalf("begin abort: %v", err)
	}
	if err := w.Write("t1", 0, []byte("partial")); err != nil {
		t.Fatalf("write abort: %v", err)
	}
	w.Abort("t1")
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "original" {
		t.Fatalf("after abort: content=%q err=%v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("after abort: entries=%d err=%v", len(entries), err)
	}

	// Size mismatch on End must also preserve the pre-existing file.
	if err := w.Begin("t2", "keep.txt", "", 10); err != nil {
		t.Fatalf("begin mismatch: %v", err)
	}
	if err := w.Write("t2", 0, []byte("short")); err != nil {
		t.Fatalf("write mismatch: %v", err)
	}
	if _, err := w.End("t2"); err == nil {
		t.Fatal("expected size mismatch error")
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "original" {
		t.Fatalf("after mismatch: content=%q err=%v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("after mismatch: entries=%d err=%v", len(entries), err)
	}

	// Successful transfer atomically replaces the target and leaves no temp files.
	if err := w.Begin("t3", "keep.txt", "", 7); err != nil {
		t.Fatalf("begin replace: %v", err)
	}
	if err := w.Write("t3", 0, []byte("updated")); err != nil {
		t.Fatalf("write replace: %v", err)
	}
	if _, err := w.End("t3"); err != nil {
		t.Fatalf("end replace: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "updated" {
		t.Fatalf("after replace: content=%q err=%v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("after replace: entries=%d err=%v", len(entries), err)
	}
}
