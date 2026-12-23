package main

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	maxPSStdoutBytes = 256 * 1024
	maxPSStderrBytes = 64 * 1024
)

func runPowerShell(timeout time.Duration, script string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	outBuf := &limitedBuffer{max: maxPSStdoutBytes}
	errBuf := &limitedBuffer{max: maxPSStderrBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	err = cmd.Run()
	return outBuf.buf.String(), strings.TrimSpace(errBuf.buf.String()), err
}
