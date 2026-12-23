package main

import (
	"log/slog"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func startAudioHelperSupervisor() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		slog.Error("failed to create audio job object", "err", err)
		return
	}
	defer func() { _ = windows.CloseHandle(job) }()

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		slog.Error("failed to configure audio job object", "err", err)
		return
	}

	for {
		exe, err := os.Executable()
		if err != nil {
			slog.Error("failed to get executable path", "err", err)
			time.Sleep(5 * time.Second)
			continue
		}
		handle, done, err := startInUserSession(`"` + exe + `" -audio`)
		if err != nil {
			slog.Error("failed to start audio helper", "err", err)
			time.Sleep(5 * time.Second)
			continue
		}
		if err := windows.AssignProcessToJobObject(job, handle); err != nil {
			slog.Error("failed to assign audio helper to job", "err", err)
		}
		_ = windows.CloseHandle(handle)
		<-done
		slog.Info("audio helper exited")
		time.Sleep(5 * time.Second)
	}
}
