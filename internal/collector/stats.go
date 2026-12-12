package collector

import (
	"fmt"
	"sort"
	"sync"

	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
	"disk-monitor/internal/topology"
)

// ProcessDiskKey uniquely identifies an aggregated row per process and logical/physical disk.
type ProcessDiskKey struct {
	DiskNumber    uint32
	LogicalVolume string
	PID           uint32
}

// DiskKey identifies an aggregated row per physical disk and logical volume.
type DiskKey struct {
	DiskNumber    uint32
	LogicalVolume string
}

// Counters stores read/write operation counts and byte totals.
type Counters struct {
	ReadOps    uint64
	ReadBytes  uint64
	WriteOps   uint64
	WriteBytes uint64
}

func (c Counters) TotalBytes() uint64 { return c.ReadBytes + c.WriteBytes }
func (c Counters) TotalOps() uint64   { return c.ReadOps + c.WriteOps }

// ProcessDiskStat is a sorted snapshot entry for a process on a specific disk/volume.
type ProcessDiskStat struct {
	PhysicalDisk  string
	DiskNumber    uint32
	LogicalVolume string
	PID           uint32
	ProcessName   string
	Counters
}

// DiskStat is a sorted snapshot entry for a physical disk and logical volume.
type DiskStat struct {
	PhysicalDisk  string
	DiskNumber    uint32
	LogicalVolume string
	Counters
}

// Snapshot holds a point-in-time aggregated view of collected disk I/O telemetry.
type Snapshot struct {
	Total       Counters
	FilteredOut uint64
	ByDisk      []DiskStat
	ByProcess   []ProcessDiskStat
}

// Aggregator threadsafely collects filtered disk I/O telemetry in RAM.
type Aggregator struct {
	mu           sync.Mutex
	total        Counters
	filteredOut  uint64
	byDisk       map[DiskKey]*Counters
	byProc       map[ProcessDiskKey]*procEntry
}

type procEntry struct {
	name     string
	counters Counters
}

func NewAggregator() *Aggregator {
	return &Aggregator{
		byDisk: make(map[DiskKey]*Counters),
		byProc: make(map[ProcessDiskKey]*procEntry),
	}
}

// RecordFilteredOut increments the count of events excluded by the active disk/volume filter.
func (a *Aggregator) RecordFilteredOut() {
	a.mu.Lock()
	a.filteredOut++
	a.mu.Unlock()
}

// Record adds one disk I/O operation to the in-memory aggregates.
func (a *Aggregator) Record(diskNumber uint32, logicalVolume string, pid uint32, processName string, dir etw.Direction, bytes uint64) {
	a.RecordBatch(diskNumber, logicalVolume, pid, processName, dir, 1, bytes)
}

// RecordBatch adds a pre-aggregated batch of ops and bytes (e.g. from a JSONL bucket record).
func (a *Aggregator) RecordBatch(diskNumber uint32, logicalVolume string, pid uint32, processName string, dir etw.Direction, ops uint64, bytes uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()

	dk := DiskKey{DiskNumber: diskNumber, LogicalVolume: logicalVolume}
	dc := a.byDisk[dk]
	if dc == nil {
		dc = &Counters{}
		a.byDisk[dk] = dc
	}

	pk := ProcessDiskKey{DiskNumber: diskNumber, LogicalVolume: logicalVolume, PID: pid}
	pe := a.byProc[pk]
	if pe == nil {
		pe = &procEntry{name: processName}
		a.byProc[pk] = pe
	} else if (pe.name == "" || pe.name == "<unknown>") && processName != "" && processName != "<unknown>" {
		pe.name = processName
	}

	switch dir {
	case etw.DirectionRead:
		a.total.ReadOps += ops
		a.total.ReadBytes += bytes
		dc.ReadOps += ops
		dc.ReadBytes += bytes
		pe.counters.ReadOps += ops
		pe.counters.ReadBytes += bytes
	case etw.DirectionWrite:
		a.total.WriteOps += ops
		a.total.WriteBytes += bytes
		dc.WriteOps += ops
		dc.WriteBytes += bytes
		pe.counters.WriteOps += ops
		pe.counters.WriteBytes += bytes
	}
}

// Snapshot returns sorted per-disk and per-process statistics.
func (a *Aggregator) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()

	snap := Snapshot{
		Total:       a.total,
		FilteredOut: a.filteredOut,
		ByDisk:      make([]DiskStat, 0, len(a.byDisk)),
		ByProcess:   make([]ProcessDiskStat, 0, len(a.byProc)),
	}

	for dk, c := range a.byDisk {
		snap.ByDisk = append(snap.ByDisk, DiskStat{
			PhysicalDisk:  topology.PhysicalDiskName(dk.DiskNumber),
			DiskNumber:    dk.DiskNumber,
			LogicalVolume: dk.LogicalVolume,
			Counters:      *c,
		})
	}
	sort.Slice(snap.ByDisk, func(i, j int) bool {
		if snap.ByDisk[i].DiskNumber != snap.ByDisk[j].DiskNumber {
			return snap.ByDisk[i].DiskNumber < snap.ByDisk[j].DiskNumber
		}
		return snap.ByDisk[i].LogicalVolume < snap.ByDisk[j].LogicalVolume
	})

	for pk, pe := range a.byProc {
		name := pe.name
		if name == "" {
			name = "<unknown>"
		}
		snap.ByProcess = append(snap.ByProcess, ProcessDiskStat{
			PhysicalDisk:  topology.PhysicalDiskName(pk.DiskNumber),
			DiskNumber:    pk.DiskNumber,
			LogicalVolume: pk.LogicalVolume,
			PID:           pk.PID,
			ProcessName:   name,
			Counters:      pe.counters,
		})
	}
	sort.Slice(snap.ByProcess, func(i, j int) bool {
		if snap.ByProcess[i].TotalBytes() != snap.ByProcess[j].TotalBytes() {
			return snap.ByProcess[i].TotalBytes() > snap.ByProcess[j].TotalBytes()
		}
		if snap.ByProcess[i].TotalOps() != snap.ByProcess[j].TotalOps() {
			return snap.ByProcess[i].TotalOps() > snap.ByProcess[j].TotalOps()
		}
		return snap.ByProcess[i].PID < snap.ByProcess[j].PID
	})

	return snap
}

// FormatPID formats a PID cleanly, showing "-" when PID could not be resolved.
func FormatPID(pid uint32) string {
	if pid == procinfo.UnknownPID {
		return "-"
	}
	return fmt.Sprintf("%d", pid)
}

// FormatBytes formats a byte count in human-readable binary units.
func FormatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.2f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
