package main

import (
	"fmt"
	"log/slog"
	"os/exec"
	"syscall"

	"github.com/willywotz/fivem/internal/terminal"
	"golang.org/x/sys/windows"
)

const maxTerminalSessions = 8

type termOutputMsg struct {
	Action    string `json:"action"`
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Data      string `json:"data"`
}

type termExitMsg struct {
	Action    string `json:"action"`
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	ExitCode  int    `json:"exit_code"`
	Error     string `json:"error,omitempty"`
}

func newToolTerminal(send func(any) error, machineID string) *terminal.Manager {
	onOutput := func(id, data string) {
		if err := send(termOutputMsg{
			Action:    "term_output",
			MachineID: machineID,
			SessionID: id,
			Data:      data,
		}); err != nil {
			slog.Error("failed to send term output", "err", err)
		}
	}
	onExit := func(id string, exitCode int, errMsg string) {
		if err := send(termExitMsg{
			Action:    "term_exit",
			MachineID: machineID,
			SessionID: id,
			ExitCode:  exitCode,
			Error:     errMsg,
		}); err != nil {
			slog.Error("failed to send term exit", "err", err)
		}
	}
	return terminal.NewManager(shellFactory("cmd"), onOutput, onExit, maxTerminalSessions)
}

func shellFactory(shell string) func() (*exec.Cmd, error) {
	return func() (*exec.Cmd, error) {
		var cmd *exec.Cmd
		switch shell {
		case "", "cmd":
			cmd = exec.Command("cmd.exe")
		case "powershell":
			cmd = exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-Command", "-")
		default:
			return nil, fmt.Errorf("unsupported shell: %s", shell)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
		return cmd, nil
	}
}

func handleTerminalTool(mgr *terminal.Manager, send func(any) error, machineID string, req wsRequest) {
	sendErr := func(err error) {
		if serr := send(termExitMsg{
			Action:    "term_exit",
			MachineID: machineID,
			SessionID: req.SessionID,
			ExitCode:  -1,
			Error:     err.Error(),
		}); serr != nil {
			slog.Error("failed to send term error", "err", serr)
		}
	}

	switch req.Action {
	case "term_open":
		if err := mgr.OpenWith(req.SessionID, shellFactory(req.Shell)); err != nil {
			sendErr(err)
		}
	case "term_input":
		if err := mgr.Input(req.SessionID, []byte(req.Data)); err != nil {
			sendErr(err)
		}
	case "term_close":
		mgr.Close(req.SessionID)
	}
}
