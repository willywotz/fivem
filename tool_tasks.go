package main

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/willywotz/fivem/internal/tasks"
)

const psToolTimeout = 15 * time.Second

type taskResult struct {
	Action    string          `json:"action"`
	MachineID string          `json:"machine_id"`
	RequestID string          `json:"request_id"`
	Kind      string          `json:"kind"`
	OK        bool            `json:"ok"`
	Tasks     []tasks.Process `json:"tasks,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type serviceResult struct {
	Action    string          `json:"action"`
	MachineID string          `json:"machine_id"`
	RequestID string          `json:"request_id"`
	OK        bool            `json:"ok"`
	Services  []tasks.Service `json:"services,omitempty"`
	Error     string          `json:"error,omitempty"`
}

const psTaskListScript = `
$ErrorActionPreference='SilentlyContinue'
$cores = [Math]::Max(1, [Environment]::ProcessorCount)
$a = @{}
Get-Process | ForEach-Object { if ($null -ne $_.CPU) { $a[$_.Id] = [double]$_.CPU } }
Start-Sleep -Milliseconds 500
$rows = Get-Process | ForEach-Object {
  $c = 0.0
  if ($null -ne $_.CPU -and $a.ContainsKey($_.Id)) {
    $d = [double]$_.CPU - $a[$_.Id]
    if ($d -gt 0) { $c = [Math]::Round(($d / 0.5 / $cores) * 100, 1) }
  }
  [PSCustomObject]@{
    pid = [int]$_.Id
    name = [string]$_.ProcessName
    mem_mb = [Math]::Round($_.WorkingSet64 / 1MB, 1)
    cpu = $c
  }
} | Sort-Object -Property @{Expression='cpu';Descending=$true}, @{Expression='mem_mb';Descending=$true} | Select-Object -First 50
ConvertTo-Json -InputObject @($rows) -Compress
`

const psServiceListScript = `
$rows = Get-Service | ForEach-Object {
  [PSCustomObject]@{
    name = [string]$_.Name
    display_name = [string]$_.DisplayName
    status = [string]$_.Status
  }
}
ConvertTo-Json -InputObject @($rows) -Compress
`

func psErrorText(stderr string, err error) string {
	if stderr != "" {
		return stderr
	}
	return err.Error()
}

func handleTaskTool(send func(any) error, machineID string, req wsRequest) {
	switch req.Action {
	case "task_list":
		go func() {
			res := taskResult{Action: "task_result", MachineID: machineID, RequestID: req.RequestID, Kind: "list"}
			stdout, stderr, err := runPowerShell(psToolTimeout, psTaskListScript)
			if err != nil {
				res.Error = psErrorText(stderr, err)
			} else if list, perr := tasks.ParseProcessJSON([]byte(stdout)); perr != nil {
				res.Error = perr.Error()
			} else {
				res.OK = true
				res.Tasks = list
			}
			if serr := send(res); serr != nil {
				slog.Error("failed to send task list result", "err", serr)
			}
		}()

	case "task_kill":
		go func() {
			res := taskResult{Action: "task_result", MachineID: machineID, RequestID: req.RequestID, Kind: "kill"}
			if !tasks.ValidPID(req.PID) {
				res.Error = "invalid pid"
			} else {
				script := fmt.Sprintf("$ErrorActionPreference='Stop'; Stop-Process -Id %d -Force", req.PID)
				_, stderr, err := runPowerShell(psToolTimeout, script)
				if err != nil {
					res.Error = psErrorText(stderr, err)
				} else {
					res.OK = true
				}
			}
			if serr := send(res); serr != nil {
				slog.Error("failed to send task kill result", "err", serr)
			}
		}()

	case "service_list":
		go func() {
			res := serviceResult{Action: "service_result", MachineID: machineID, RequestID: req.RequestID}
			stdout, stderr, err := runPowerShell(psToolTimeout, psServiceListScript)
			if err != nil {
				res.Error = psErrorText(stderr, err)
			} else if list, perr := tasks.ParseServiceJSON([]byte(stdout)); perr != nil {
				res.Error = perr.Error()
			} else {
				res.OK = true
				res.Services = list
			}
			if serr := send(res); serr != nil {
				slog.Error("failed to send service list result", "err", serr)
			}
		}()

	case "service_action":
		go func() {
			res := serviceResult{Action: "service_result", MachineID: machineID, RequestID: req.RequestID}
			if !tasks.ValidServiceName(req.Name) || !tasks.ValidServiceOp(req.Op) {
				res.Error = "invalid service name or op"
			} else {
				var cmdlet string
				switch req.Op {
				case "start":
					cmdlet = fmt.Sprintf("Start-Service -Name '%s'", req.Name)
				case "stop":
					cmdlet = fmt.Sprintf("Stop-Service -Name '%s' -Force", req.Name)
				case "restart":
					cmdlet = fmt.Sprintf("Restart-Service -Name '%s' -Force", req.Name)
				}
				script := "$ErrorActionPreference='Stop'; " + cmdlet
				_, stderr, err := runPowerShell(psToolTimeout, script)
				if err != nil {
					res.Error = psErrorText(stderr, err)
				} else {
					res.OK = true
				}
			}
			if serr := send(res); serr != nil {
				slog.Error("failed to send service action result", "err", serr)
			}
		}()
	}
}
