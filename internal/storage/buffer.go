package storage

import (
	"sort"
	"sync"
	"time"

	"disk-monitor/internal/etw"
)

// BucketKey groups disk I/O events within a single time bucket.
type BucketKey struct {
	BucketUnixNano int64
	PhysicalDisk   string
	LogicalDisk    string
	PID            uint32
	ProcessName    string
	Direction      string
}

type bucketValue struct {
	bytes    uint64
	opsCount uint64
}

// Buffer aggregates incoming disk events in RAM by time bucket and composite key.
type Buffer struct {
	mu            sync.Mutex
	bucketSize    time.Duration
	bucketSeconds int64
	entries       map[BucketKey]*bucketValue
}

// NewBuffer creates an in-memory bucket aggregator with the given time step (default 1s).
func NewBuffer(bucketSize time.Duration) *Buffer {
	if bucketSize <= 0 {
		bucketSize = time.Second
	}
	sec := int64(bucketSize / time.Second)
	if sec <= 0 {
		sec = 1
	}
	return &Buffer{
		bucketSize:    bucketSize,
		bucketSeconds: sec,
		entries:       make(map[BucketKey]*bucketValue),
	}
}

// Add folds a single disk event into its aligned RAM time bucket and returns the current buffer size.
func (b *Buffer) Add(ts time.Time, physicalDisk, logicalDisk string, pid uint32, processName string, dir etw.Direction, bytes uint64) int {
	if processName == "" {
		processName = "<unknown>"
	}
	bucketTS := ts.UTC().Truncate(b.bucketSize)
	key := BucketKey{
		BucketUnixNano: bucketTS.UnixNano(),
		PhysicalDisk:   physicalDisk,
		LogicalDisk:    logicalDisk,
		PID:            pid,
		ProcessName:    processName,
		Direction:      directionString(dir),
	}

	b.mu.Lock()
	val := b.entries[key]
	if val == nil {
		val = &bucketValue{}
		b.entries[key] = val
	}
	val.bytes += bytes
	val.opsCount++
	count := len(b.entries)
	b.mu.Unlock()
	return count
}

// PendingCount returns the number of unique bucket entries currently held in RAM.
func (b *Buffer) PendingCount() int {
	b.mu.Lock()
	n := len(b.entries)
	b.mu.Unlock()
	return n
}

// DrainCompleted extracts and removes all buckets strictly older than now truncated to bucketSize.
// Keeping the active in-progress bucket in RAM avoids writing partial duplicate rows for the same second.
func (b *Buffer) DrainCompleted(now time.Time) []BucketRecord {
	cutoff := now.UTC().Truncate(b.bucketSize).UnixNano()

	b.mu.Lock()
	var records []BucketRecord
	for key, val := range b.entries {
		if key.BucketUnixNano < cutoff {
			records = append(records, b.toRecord(key, val))
			delete(b.entries, key)
		}
	}
	b.mu.Unlock()

	sortRecords(records)
	return records
}

// DrainAll extracts and removes all buckets from RAM (used on shutdown or forced threshold flush).
func (b *Buffer) DrainAll() []BucketRecord {
	b.mu.Lock()
	if len(b.entries) == 0 {
		b.mu.Unlock()
		return nil
	}
	records := make([]BucketRecord, 0, len(b.entries))
	for key, val := range b.entries {
		records = append(records, b.toRecord(key, val))
	}
	b.entries = make(map[BucketKey]*bucketValue)
	b.mu.Unlock()

	sortRecords(records)
	return records
}

// Snapshot returns a sorted copy of all buckets currently in RAM without removing them.
func (b *Buffer) Snapshot() []BucketRecord {
	b.mu.Lock()
	if len(b.entries) == 0 {
		b.mu.Unlock()
		return nil
	}
	records := make([]BucketRecord, 0, len(b.entries))
	for key, val := range b.entries {
		records = append(records, b.toRecord(key, val))
	}
	b.mu.Unlock()

	sortRecords(records)
	return records
}

// PruneOlderThan removes buckets strictly older than cutoff to bound RAM usage for live views.
func (b *Buffer) PruneOlderThan(cutoff time.Time) {
	cutNano := cutoff.UTC().UnixNano()
	b.mu.Lock()
	for key := range b.entries {
		if key.BucketUnixNano < cutNano {
			delete(b.entries, key)
		}
	}
	b.mu.Unlock()
}

// Requeue merges previously drained records back into RAM if a disk flush fails transiently.
func (b *Buffer) Requeue(records []BucketRecord) {
	if len(records) == 0 {
		return
	}
	b.mu.Lock()
	for _, rec := range records {
		key := BucketKey{
			BucketUnixNano: rec.BucketTimestamp.UTC().Truncate(b.bucketSize).UnixNano(),
			PhysicalDisk:   rec.PhysicalDisk,
			LogicalDisk:    rec.LogicalDisk,
			PID:            pidFromPtr(rec.PID),
			ProcessName:    rec.ProcessName,
			Direction:      rec.Direction,
		}
		val := b.entries[key]
		if val == nil {
			val = &bucketValue{}
			b.entries[key] = val
		}
		val.bytes += rec.Bytes
		val.opsCount += rec.OpsCount
	}
	b.mu.Unlock()
}

func (b *Buffer) toRecord(key BucketKey, val *bucketValue) BucketRecord {
	return BucketRecord{
		BucketTimestamp: time.Unix(0, key.BucketUnixNano).UTC(),
		BucketSeconds:   b.bucketSeconds,
		PhysicalDisk:    key.PhysicalDisk,
		LogicalDisk:     key.LogicalDisk,
		PID:             pidPtr(key.PID),
		ProcessName:     key.ProcessName,
		Direction:       key.Direction,
		Bytes:           val.bytes,
		OpsCount:        val.opsCount,
	}
}

func sortRecords(records []BucketRecord) {
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if !a.BucketTimestamp.Equal(b.BucketTimestamp) {
			return a.BucketTimestamp.Before(b.BucketTimestamp)
		}
		if a.PhysicalDisk != b.PhysicalDisk {
			return a.PhysicalDisk < b.PhysicalDisk
		}
		if a.LogicalDisk != b.LogicalDisk {
			return a.LogicalDisk < b.LogicalDisk
		}
		pidA, pidB := pidFromPtr(a.PID), pidFromPtr(b.PID)
		if pidA != pidB {
			return pidA < pidB
		}
		if a.ProcessName != b.ProcessName {
			return a.ProcessName < b.ProcessName
		}
		return a.Direction < b.Direction
	})
}
