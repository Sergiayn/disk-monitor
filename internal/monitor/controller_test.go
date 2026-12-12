package monitor

import (
	"path/filepath"
	"testing"
	"time"

	"disk-monitor/internal/etw"
	"disk-monitor/internal/storage"
)

func TestConfigValidate(t *testing.T) {
	valid := Config{
		OutPath:         "disk-activity.jsonl",
		BucketSize:      time.Second,
		FlushInterval:   30 * time.Second,
		FlushMaxRecords: 5000,
		Duration:        0,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}

	bad := valid
	bad.BucketSize = 0
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for zero bucket size")
	}

	bad = valid
	bad.FlushInterval = -time.Second
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for negative flush interval")
	}

	bad = valid
	bad.FlushMaxRecords = -1
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected error for negative max records")
	}
}

func TestLoadHistoryAndCombineDeduplication(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.jsonl")

	w, err := storage.NewJSONLWriter(path)
	if err != nil {
		t.Fatalf("NewJSONLWriter: %v", err)
	}

	tOld := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	tLiveStart := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)

	buf := storage.NewBuffer(time.Second)
	// Past session records
	buf.Add(tOld, "PhysicalDrive1", "C:", 100, "old.exe", etw.DirectionRead, 4096)
	buf.Add(tOld, "PhysicalDrive1", "C:", 100, "old.exe", etw.DirectionRead, 4096)
	// Simulate an already-flushed record from the current session (should not be double-counted when combined)
	buf.Add(tLiveStart.Add(2*time.Second), "PhysicalDrive2", "D:", 200, "live.exe", etw.DirectionWrite, 10000)

	if _, err := w.WriteBatch(buf.DrainAll()); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	hist, err := LoadHistoryFromJSONL(path)
	if err != nil {
		t.Fatalf("LoadHistoryFromJSONL: %v", err)
	}
	if hist.RecordCount != 2 {
		t.Fatalf("expected 2 records in history, got %d", hist.RecordCount)
	}
	if hist.Summary.Total.ReadOps != 2 || hist.Summary.Total.ReadBytes != 8192 {
		t.Fatalf("unexpected history read totals: %+v", hist.Summary.Total)
	}

	// Live session has both the already-flushed record AND a brand new RAM-only record
	liveBuf := storage.NewBuffer(time.Second)
	liveBuf.Add(tLiveStart.Add(2*time.Second), "PhysicalDrive2", "D:", 200, "live.exe", etw.DirectionWrite, 10000)
	liveBuf.Add(tLiveStart.Add(5*time.Second), "PhysicalDrive2", "D:", 200, "live.exe", etw.DirectionWrite, 5000)

	combinedSnap, combinedRecent := CombineHistoryAndLive(hist, tLiveStart, liveBuf.Snapshot())
	if combinedSnap.Total.ReadBytes != 8192 {
		t.Fatalf("expected combined read bytes 8192, got %d", combinedSnap.Total.ReadBytes)
	}
	// Crucial: write bytes must be 15000 (NOT 25000 from double-counting the flushed live record!)
	if combinedSnap.Total.WriteBytes != 15000 || combinedSnap.Total.WriteOps != 2 {
		t.Fatalf("expected deduplicated write totals 15000/2, got %+v", combinedSnap.Total)
	}
	if len(combinedRecent) != 3 {
		t.Fatalf("expected 3 merged recent buckets, got %d", len(combinedRecent))
	}
	if !combinedRecent[0].BucketTimestamp.Equal(tLiveStart.Add(5 * time.Second)) {
		t.Fatalf("expected newest bucket first, got %v", combinedRecent[0].BucketTimestamp)
	}
}
