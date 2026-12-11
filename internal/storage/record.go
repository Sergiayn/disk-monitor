package storage

import (
	"time"

	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
)

// BucketRecord is a single aggregated disk-activity row written as one JSONL line.
type BucketRecord struct {
	BucketTimestamp time.Time `json:"bucket_timestamp"`
	BucketSeconds   int64     `json:"bucket_seconds"`
	PhysicalDisk    string    `json:"physical_disk"`
	LogicalDisk     string    `json:"logical_disk"`
	PID             *uint32   `json:"pid"`
	ProcessName     string    `json:"process_name"`
	Direction       string    `json:"direction"`
	Bytes           uint64    `json:"bytes"`
	OpsCount        uint64    `json:"ops_count"`
}

func directionString(d etw.Direction) string {
	switch d {
	case etw.DirectionRead:
		return "read"
	case etw.DirectionWrite:
		return "write"
	default:
		return "unknown"
	}
}

func pidPtr(pid uint32) *uint32 {
	if pid == procinfo.UnknownPID {
		return nil
	}
	v := pid
	return &v
}

func pidFromPtr(p *uint32) uint32 {
	if p == nil {
		return procinfo.UnknownPID
	}
	return *p
}
