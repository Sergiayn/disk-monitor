//go:build windows

package uac

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsElevated reports whether the current process is running with Administrator privileges.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// RelaunchAsAdmin triggers a Windows UAC elevation prompt to restart the current executable as Administrator.
// Returns (true, nil) if the elevated instance was launched, (false, nil) if the user cancelled UAC.
func RelaunchAsAdmin(ownerHWND uintptr) (bool, error) {
	exePath, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("resolve executable path: %w", err)
	}
	workDir, _ := os.Getwd()
	if workDir == "" {
		workDir = filepath.Dir(exePath)
	}

	var args []string
	for _, a := range os.Args[1:] {
		args = append(args, syscall.EscapeArg(a))
	}
	params := strings.Join(args, " ")

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return false, err
	}
	exePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return false, err
	}
	var paramsPtr *uint16
	if params != "" {
		paramsPtr, err = windows.UTF16PtrFromString(params)
		if err != nil {
			return false, err
		}
	}
	dirPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return false, err
	}

	err = windows.ShellExecute(windows.Handle(ownerHWND), verbPtr, exePtr, paramsPtr, dirPtr, windows.SW_SHOWNORMAL)
	if err != nil {
		if err == windows.ERROR_CANCELLED {
			return false, nil
		}
		return false, fmt.Errorf("ShellExecute(runas) failed: %w", err)
	}
	return true, nil
}

// OpenFolder opens the specified directory in Windows Explorer.
func OpenFolder(ownerHWND uintptr, dir string) error {
	if dir == "" {
		return fmt.Errorf("empty folder path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	verbPtr, err := windows.UTF16PtrFromString("explore")
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	return windows.ShellExecute(windows.Handle(ownerHWND), verbPtr, dirPtr, nil, nil, windows.SW_SHOWNORMAL)
}
