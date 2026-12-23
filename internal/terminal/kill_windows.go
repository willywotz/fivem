//go:build windows

package terminal

import (
	"os/exec"
	"strconv"
)

// taskkill /T is needed because killing cmd.exe leaves child processes holding the pipes open.
func killProcess(cmd *exec.Cmd) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
