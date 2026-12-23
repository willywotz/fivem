package main

import (
	"encoding/base64"
	"log/slog"
	"os"
	"strings"

	"github.com/willywotz/fivem/internal/filetransfer"
)

type fileResult struct {
	Action     string `json:"action"`
	MachineID  string `json:"machine_id"`
	TransferID string `json:"transfer_id"`
	OK         bool   `json:"ok"`
	Path       string `json:"path,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Error      string `json:"error,omitempty"`
}

func sendFileResult(send func(any) error, res fileResult) {
	if err := send(res); err != nil {
		slog.Error("failed to send file result", "err", err)
	}
}

func handleFileTool(writers *filetransfer.Writer, send func(any) error, machineID string, req wsRequest) {
	sendErr := func(err error) {
		sendFileResult(send, fileResult{
			Action:     "file_result",
			MachineID:  machineID,
			TransferID: req.TransferID,
			OK:         false,
			Error:      err.Error(),
		})
	}
	fail := func(err error) {
		writers.Abort(req.TransferID)
		sendErr(err)
	}

	switch req.Action {
	case "file_begin":
		// Do not abort on Begin failure: a duplicate TransferID must not delete the active transfer.
		if err := writers.Begin(req.TransferID, req.Name, expandPath(req.Path), req.Size); err != nil {
			sendErr(err)
		}
	case "file_chunk":
		raw, err := base64.StdEncoding.DecodeString(req.Data)
		if err != nil {
			fail(err)
			return
		}
		if err := writers.Write(req.TransferID, req.Offset, raw); err != nil {
			fail(err)
		}
	case "file_end":
		res, err := writers.End(req.TransferID)
		if err != nil {
			fail(err)
			return
		}
		sendFileResult(send, fileResult{
			Action:     "file_result",
			MachineID:  machineID,
			TransferID: req.TransferID,
			OK:         true,
			Path:       res.Path,
			Bytes:      res.Bytes,
		})
	}
}

// expandPath expands $VAR and Windows %VAR% forms without collapsing an unset %VAR%.
func expandPath(p string) string {
	p = os.ExpandEnv(p)
	var b strings.Builder
	for i := 0; i < len(p); {
		if p[i] == '%' {
			if j := strings.IndexByte(p[i+1:], '%'); j > 0 {
				if v, ok := os.LookupEnv(p[i+1 : i+1+j]); ok {
					b.WriteString(v)
				} else {
					b.WriteString(p[i : i+j+2])
				}
				i += j + 2
				continue
			}
		}
		b.WriteByte(p[i])
		i++
	}
	return b.String()
}
