//go:build windows

package procinfo

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procOpenThread           = kernel32.NewProc("OpenThread")
	procGetProcessIdOfThread = kernel32.NewProc("GetProcessIdOfThread")
)

const (
	threadQueryLimitedInformation = 0x0800
)

func (r *Resolver) preloadSnapshot() {
	r.snapshotProcesses()
	r.snapshotThreads()
}

func (r *Resolver) snapshotProcesses() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	if err := windows.Process32First(snap, &entry); err != nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		name := cleanProcessName(windows.UTF16ToString(entry.ExeFile[:]))
		if name != "" {
			r.pidNames[entry.ProcessID] = name
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
}

func (r *Resolver) snapshotThreads() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	if err := windows.Thread32First(snap, &entry); err != nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if entry.ThreadID != 0 && entry.OwnerProcessID != UnknownPID {
			r.tidToPID[entry.ThreadID] = entry.OwnerProcessID
		}
		if err := windows.Thread32Next(snap, &entry); err != nil {
			break
		}
	}
}

func queryPIDForThread(tid uint32) (uint32, bool) {
	h, _, _ := procOpenThread.Call(
		uintptr(threadQueryLimitedInformation),
		0,
		uintptr(tid),
	)
	if h == 0 {
		return UnknownPID, false
	}
	defer windows.CloseHandle(windows.Handle(h))

	pid, _, _ := procGetProcessIdOfThread.Call(h)
	if pid == 0 {
		return UnknownPID, false
	}
	return uint32(pid), true
}

func queryProcessName(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, windows.MAX_PATH*2)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return "", false
	}
	if size == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}
