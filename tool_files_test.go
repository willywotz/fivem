package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/willywotz/fivem/internal/filetransfer"
)

func TestHandleFileToolDuplicateBeginPreservesActiveTransfer(t *testing.T) {
	dir := t.TempDir()
	writers := filetransfer.NewWriter(dir)
	defer writers.CloseAll()

	var results []fileResult
	send := func(v any) error {
		results = append(results, v.(fileResult))
		return nil
	}

	handleFileTool(writers, send, "m1", wsRequest{
		Action: "file_begin", TransferID: "tr1", Name: "ok.txt", Size: 5,
	})
	// Duplicate file_begin with the same TransferID must fail without aborting tr1.
	handleFileTool(writers, send, "m1", wsRequest{
		Action: "file_begin", TransferID: "tr1", Name: "other.txt", Size: 3,
	})
	if len(results) != 1 || results[0].OK || results[0].Error == "" {
		t.Fatalf("duplicate begin results = %+v", results)
	}

	handleFileTool(writers, send, "m1", wsRequest{
		Action: "file_chunk", TransferID: "tr1", Offset: 0,
		Data: base64.StdEncoding.EncodeToString([]byte("hello")),
	})
	handleFileTool(writers, send, "m1", wsRequest{
		Action: "file_end", TransferID: "tr1",
	})
	if len(results) != 2 || !results[1].OK || results[1].Bytes != 5 {
		t.Fatalf("final results = %+v", results)
	}
	got, err := os.ReadFile(filepath.Join(dir, "ok.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("content = %q err = %v", got, err)
	}
}
