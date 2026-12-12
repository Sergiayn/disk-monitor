package monitor

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
	"disk-monitor/internal/storage"
	"disk-monitor/internal/topology"
)

// DataSource defines which telemetry source is displayed in the Data tab.
type DataSource int

const (
	SourceLive DataSource = iota
	SourceFile
	SourceCombined
)

// LoadedHistory holds records and aggregated totals parsed from an unencrypted JSONL log file.
type LoadedHistory struct {
	Path        string
	LoadedAt    time.Time
	RecordCount int
	MinTime     time.Time
	MaxTime     time.Time
	Records     []storage.BucketRecord
	Summary     collector.Snapshot
	Recent      []storage.BucketRecord // newest first (capped)
}

// LoadHistoryFromJSONL reads an unencrypted JSONL file and aggregates its cumulative totals.
func LoadHistoryFromJSONL(path string) (*LoadedHistory, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("путь к JSONL-файлу не задан")
	}

	records, err := storage.ReadRecords(trimmed)
	if err != nil {
		return nil, err
	}

	h := &LoadedHistory{
		Path:        trimmed,
		LoadedAt:    time.Now(),
		RecordCount: len(records),
		Records:     records,
	}

	if len(records) > 0 {
		h.MinTime = records[0].BucketTimestamp
		h.MaxTime = records[0].BucketTimestamp
		for _, rec := range records {
			if rec.BucketTimestamp.Before(h.MinTime) {
				h.MinTime = rec.BucketTimestamp
			}
			if rec.BucketTimestamp.After(h.MaxTime) {
				h.MaxTime = rec.BucketTimestamp
			}
		}
	}

	h.Summary = AggregateRecords(records)
	h.Recent = LatestRecords(records, 300)
	return h, nil
}

// AggregateRecords folds a slice of BucketRecord entries into cumulative per-disk and per-process stats.
func AggregateRecords(records []storage.BucketRecord) collector.Snapshot {
	agg := collector.NewAggregator()
	for _, rec := range records {
		diskNum, err := topology.ParsePhysicalDiskNumber(rec.PhysicalDisk)
		if err != nil {
			diskNum = 0
		}
		pid := procinfo.UnknownPID
		if rec.PID != nil {
			pid = *rec.PID
		}
		dir := parseDirection(rec.Direction)
		if dir == 0 {
			continue
		}
		// BucketRecord already has aggregated OpsCount and Bytes; record totals cleanly.
		agg.RecordBatch(diskNum, rec.LogicalDisk, pid, rec.ProcessName, dir, rec.OpsCount, rec.Bytes)
	}
	return agg.Snapshot()
}

// CombineHistoryAndLiveRecords merges historical file records with live session buckets without
// double-counting records already flushed by the currently active session.
func CombineHistoryAndLiveRecords(hist *LoadedHistory, sessionStart time.Time, liveBuckets []storage.BucketRecord) []storage.BucketRecord {
	var merged []storage.BucketRecord
	if hist != nil && len(hist.Records) > 0 {
		if sessionStart.IsZero() {
			merged = append(merged, hist.Records...)
		} else {
			cutoff := sessionStart.UTC().Truncate(time.Second)
			for _, rec := range hist.Records {
				if rec.BucketTimestamp.Before(cutoff) {
					merged = append(merged, rec)
				}
			}
		}
	}
	merged = append(merged, liveBuckets...)
	return merged
}

// CombineHistoryAndLive merges historical file records with current live session buckets without
// double-counting records already flushed by the currently active session.
func CombineHistoryAndLive(hist *LoadedHistory, sessionStart time.Time, liveBuckets []storage.BucketRecord) (collector.Snapshot, []storage.BucketRecord) {
	merged := CombineHistoryAndLiveRecords(hist, sessionStart, liveBuckets)
	return AggregateRecords(merged), LatestRecords(merged, 300)
}

// LatestRecords returns up to limit most recent records ordered newest-first.
func LatestRecords(records []storage.BucketRecord, limit int) []storage.BucketRecord {
	if len(records) == 0 {
		return nil
	}
	cp := make([]storage.BucketRecord, len(records))
	copy(cp, records)
	sort.Slice(cp, func(i, j int) bool {
		if !cp[i].BucketTimestamp.Equal(cp[j].BucketTimestamp) {
			return cp[i].BucketTimestamp.After(cp[j].BucketTimestamp)
		}
		if cp[i].Bytes != cp[j].Bytes {
			return cp[i].Bytes > cp[j].Bytes
		}
		return cp[i].ProcessName < cp[j].ProcessName
	})
	if limit > 0 && len(cp) > limit {
		cp = cp[:limit]
	}
	return cp
}

func parseDirection(s string) etw.Direction {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "read":
		return etw.DirectionRead
	case "write":
		return etw.DirectionWrite
	default:
		return 0
	}
}
