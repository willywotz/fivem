package filetransfer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// MaxTransferBytes bounds transfers that declare size 0 (unknown length).
const MaxTransferBytes = int64(2) << 30

type Result struct {
	Path  string
	Bytes int64
}

type transfer struct {
	file    *os.File
	temp    string
	path    string
	size    int64
	written int64
}

type Writer struct {
	defaultDir string
	mu         sync.Mutex
	active     map[string]*transfer
}

func NewWriter(defaultDir string) *Writer {
	return &Writer{
		defaultDir: defaultDir,
		active:     make(map[string]*transfer),
	}
}

// ResolvePath validates name as a plain filename and resolves the target path.
func ResolvePath(name, path, defaultDir string) (string, error) {
	// Reject path separators, drive/ADS colons, and NUL bytes in filenames.
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") || filepath.Base(name) != name {
		return "", fmt.Errorf("invalid file name: %q", name)
	}
	if path == "" {
		if defaultDir == "" {
			return "", errors.New("default directory is empty")
		}
		return filepath.Join(defaultDir, name), nil
	}
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, `\`) && !(len(path) >= 2 && path[1] == ':') && defaultDir != "" {
		path = filepath.Join(defaultDir, path)
	}
	if strings.HasSuffix(path, "/") || strings.HasSuffix(path, `\`) {
		return filepath.Join(path, name), nil
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return filepath.Join(path, name), nil
	}
	return filepath.Clean(path), nil
}

func (w *Writer) Begin(id, name, path string, size int64) error {
	if id == "" {
		return errors.New("transfer id is required")
	}
	if size < 0 {
		return errors.New("negative file size")
	}
	target, err := ResolvePath(name, path, w.defaultDir)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.active[id]; exists {
		return fmt.Errorf("transfer %q already active", id)
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Stage into a temp file in the target directory so aborts never clobber an existing target.
	f, err := os.CreateTemp(dir, ".fivem-xfer-*")
	if err != nil {
		return err
	}
	w.active[id] = &transfer{file: f, temp: f.Name(), path: target, size: size}
	return nil
}

func (w *Writer) Write(id string, offset int64, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	t, ok := w.active[id]
	if !ok {
		return fmt.Errorf("unknown transfer %q", id)
	}
	if offset != t.written {
		w.abortLocked(id, t)
		return fmt.Errorf("offset %d does not match written %d", offset, t.written)
	}
	if t.written+int64(len(data)) > MaxTransferBytes {
		w.abortLocked(id, t)
		return fmt.Errorf("write exceeds max transfer size %d", MaxTransferBytes)
	}
	if t.size > 0 && t.written+int64(len(data)) > t.size {
		w.abortLocked(id, t)
		return fmt.Errorf("write exceeds declared size %d", t.size)
	}
	for len(data) > 0 {
		n, err := t.file.Write(data)
		t.written += int64(n)
		if err != nil {
			w.abortLocked(id, t)
			return err
		}
		data = data[n:]
	}
	return nil
}

func (w *Writer) End(id string) (Result, error) {
	w.mu.Lock()
	t, ok := w.active[id]
	if !ok {
		w.mu.Unlock()
		return Result{}, fmt.Errorf("unknown transfer %q", id)
	}
	delete(w.active, id)
	w.mu.Unlock()

	if err := t.file.Close(); err != nil {
		_ = os.Remove(t.temp)
		return Result{}, err
	}
	if t.size > 0 && t.written != t.size {
		_ = os.Remove(t.temp)
		return Result{}, fmt.Errorf("size mismatch: wrote %d of %d bytes", t.written, t.size)
	}
	if err := replaceFile(t.temp, t.path); err != nil {
		_ = os.Remove(t.temp)
		return Result{}, err
	}
	return Result{Path: t.path, Bytes: t.written}, nil
}

func (w *Writer) Abort(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if t, ok := w.active[id]; ok {
		w.abortLocked(id, t)
	}
}

func (w *Writer) CloseAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, t := range w.active {
		w.abortLocked(id, t)
	}
}

func (w *Writer) abortLocked(id string, t *transfer) {
	delete(w.active, id)
	_ = t.file.Close()
	_ = os.Remove(t.temp)
}

// replaceFile prefers rename, then falls back for locked/read-only Windows targets.
func replaceFile(temp, target string) error {
	renameErr := os.Rename(temp, target)
	if renameErr == nil {
		return nil
	}
	if err := copyFile(temp, target); err == nil {
		_ = os.Remove(temp)
		return nil
	}
	if err := os.Remove(target); err == nil || errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(temp, target); err == nil {
			return nil
		}
	}
	return renameErr
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
