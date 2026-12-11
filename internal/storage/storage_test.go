package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
)

func TestBufferAggregationAndCompletedDrain(t *testing.T) {
	buf := NewBuffer(time.Second)

	t1 := time.Date(2026, 12, 12, 10, 0, 1, 200_000_000, time.UTC)
	t1b := time.Date(2026, 12, 12, 10, 0, 1, 800_000_000, time.UTC)
	t2 := time.Date(2026, 12, 12, 10, 0, 2, 100_000_000, time.UTC)

	buf.Add(t1, "PhysicalDrive1", "C:", 1234, "app.exe", etw.DirectionRead, 4096)
	buf.Add(t1b, "PhysicalDrive1", "C:", 1234, "app.exe", etw.DirectionRead, 8192)
	buf.Add(t1, "PhysicalDrive1", "C:", procinfo.UnknownPID, "<unknown>", etw.DirectionWrite, 1024)
	buf.Add(t2, "PhysicalDrive2", "D:", 5678, "writer.exe", etw.DirectionWrite, 65536)

	// At 10:00:02.500, only the 10:00:01 bucket is completed; 10:00:02 stays in RAM.
	completed := buf.DrainCompleted(time.Date(2026, 12, 12, 10, 0, 2, 500_000_000, time.UTC))
	if len(completed) != 2 {
		t.Fatalf("expected 2 completed records, got %d", len(completed))
	}
	if buf.PendingCount() != 1 {
		t.Fatalf("expected 1 active record left in RAM, got %d", buf.PendingCount())
	}

	if completed[0].Bytes != 12288 || completed[0].OpsCount != 2 || completed[0].Direction != "read" {
		t.Fatalf("unexpected aggregated read bucket: %+v", completed[0])
	}
	if completed[0].PID == nil || *completed[0].PID != 1234 {
		t.Fatalf("expected PID 1234, got %v", completed[0].PID)
	}
	if completed[1].PID != nil || completed[1].ProcessName != "<unknown>" {
		t.Fatalf("expected nil PID for unknown process, got %+v", completed[1])
	}

	// DrainAll flushes the remaining active bucket.
	rest := buf.DrainAll()
	if len(rest) != 1 || rest[0].PhysicalDisk != "PhysicalDrive2" || rest[0].Bytes != 65536 {
		t.Fatalf("unexpected remaining record: %+v", rest)
	}
	if buf.PendingCount() != 0 {
		t.Fatalf("expected empty buffer after DrainAll")
	}
}

func TestJSONLWriterRoundTripAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "disk-activity.jsonl")

	w, err := NewJSONLWriter(path)
	if err != nil {
		t.Fatalf("NewJSONLWriter failed: %v", err)
	}

	buf := NewBuffer(time.Second)
	ts := time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC)
	buf.Add(ts, "PhysicalDrive1", "C:", 42, "test.exe", etw.DirectionRead, 4096)

	if _, err := w.WriteBatch(buf.DrainAll()); err != nil {
		t.Fatalf("WriteBatch failed: %v", err)
	}

	// Simulate an abrupt power loss leaving an incomplete trailing line without newline.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open for corruption test: %v", err)
	}
	_, _ = f.WriteString(`{"bucket_timestamp":"2026-12-12T10:05:01Z","partial":tr`)
	_ = f.Close()

	// Reopening NewJSONLWriter should repair the incomplete tail without losing batch 1.
	w2, err := NewJSONLWriter(path)
	if err != nil {
		t.Fatalf("reopen NewJSONLWriter failed: %v", err)
	}
	buf.Add(ts.Add(time.Second), "PhysicalDrive2", "D:", 99, "second.exe", etw.DirectionWrite, 8192)
	if _, err := w2.WriteBatch(buf.DrainAll()); err != nil {
		t.Fatalf("second WriteBatch failed: %v", err)
	}

	records, err := ReadRecords(path)
	if err != nil {
		t.Fatalf("ReadRecords failed: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected 2 valid records after tail recovery, got %d", len(records))
	}
	if records[0].ProcessName != "test.exe" || records[1].ProcessName != "second.exe" {
		t.Fatalf("unexpected records: %+v", records)
	}
}

func TestFlusherThresholdAndShutdownFlush(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flusher.jsonl")

	w, err := NewJSONLWriter(path)
	if err != nil {
		t.Fatalf("NewJSONLWriter failed: %v", err)
	}

	flusher := NewFlusher(w, FlusherConfig{
		BucketSize:    time.Second,
		FlushInterval: 10 * time.Minute, // High timer so threshold & shutdown paths are exercised.
		MaxRecords:    2,
	})

	past := time.Now().Add(-5 * time.Second)
	flusher.Add(past, "PhysicalDrive1", "C:", 10, "a.exe", etw.DirectionRead, 100)
	flusher.Add(past, "PhysicalDrive1", "C:", 11, "b.exe", etw.DirectionWrite, 200)

	// Wait briefly for threshold flush to commit completed past buckets.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if flusher.Stats().Records >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if flusher.Stats().Records < 2 {
		t.Fatalf("expected threshold flush to write 2 records, stats=%+v", flusher.Stats())
	}

	// Add one active-second record and close to verify shutdown flush writes it.
	flusher.Add(time.Now(), "PhysicalDrive2", "E:", 12, "c.exe", etw.DirectionRead, 300)
	if err := flusher.Close(); err != nil {
		t.Fatalf("flusher.Close failed: %v", err)
	}

	records, err := ReadRecords(path)
	if err != nil {
		t.Fatalf("ReadRecords failed: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 total flushed records, got %d", len(records))
	}
}
