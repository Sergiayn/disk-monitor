package procinfo

import (
	"path/filepath"
	"strings"
	"sync"
)

// UnknownPID indicates that neither IssuingThreadId nor EventHeader.ProcessId yielded a valid PID.
const UnknownPID uint32 = 0xFFFFFFFF

// Resolver maintains read-only in-memory caches mapping TID -> PID and PID -> executable name.
type Resolver struct {
	mu       sync.RWMutex
	pidNames map[uint32]string
	tidToPID map[uint32]uint32
}

// NewResolver initializes a Resolver and preloads running processes/threads from the OS.
func NewResolver() *Resolver {
	r := &Resolver{
		pidNames: map[uint32]string{
			0: "System Idle",
			4: "System",
		},
		tidToPID: make(map[uint32]uint32),
	}
	r.preloadSnapshot()
	return r
}

// UpdateThread records a thread-to-process mapping (e.g. from ETW Thread Start/DCStart).
func (r *Resolver) UpdateThread(tid, pid uint32) {
	if tid == 0 || tid == UnknownPID || pid == UnknownPID {
		return
	}
	r.mu.Lock()
	r.tidToPID[tid] = pid
	r.mu.Unlock()
}

// UpdateProcess records a PID-to-image-name mapping (e.g. from ETW Process Start/DCStart).
func (r *Resolver) UpdateProcess(pid uint32, imageName string) {
	if pid == UnknownPID {
		return
	}
	name := cleanProcessName(imageName)
	if name == "" {
		return
	}
	r.mu.Lock()
	r.pidNames[pid] = name
	r.mu.Unlock()
}

// Resolve maps an ETW DiskIo event's IssuingThreadId and EventHeader.ProcessId to (pid, processName).
// Falls back safely to UnknownPID / "<unknown>" when the process has already exited or access is restricted.
func (r *Resolver) Resolve(issuingTID, headerPID uint32) (uint32, string) {
	pid := UnknownPID

	if issuingTID != 0 && issuingTID != UnknownPID {
		r.mu.RLock()
		cachedPID, ok := r.tidToPID[issuingTID]
		r.mu.RUnlock()
		if ok && cachedPID != UnknownPID {
			pid = cachedPID
		} else if queriedPID, ok := queryPIDForThread(issuingTID); ok {
			pid = queriedPID
			r.UpdateThread(issuingTID, pid)
		}
	}

	if pid == UnknownPID && headerPID != UnknownPID {
		pid = headerPID
	}

	if pid == UnknownPID {
		return UnknownPID, "<unknown>"
	}

	r.mu.RLock()
	name, ok := r.pidNames[pid]
	r.mu.RUnlock()
	if ok && name != "" {
		return pid, name
	}

	if queriedName, ok := queryProcessName(pid); ok && queriedName != "" {
		name = cleanProcessName(queriedName)
		if name != "" {
			r.UpdateProcess(pid, name)
			return pid, name
		}
	}

	return pid, "<unknown>"
}

func cleanProcessName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Handle both Windows backslashes and forward slashes cleanly across platforms.
	if idx := strings.LastIndexAny(s, `\/`); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return filepath.Base(s)
}
