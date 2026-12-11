package collector

import (
	"testing"

	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
)

func TestAggregatorSnapshotSorting(t *testing.T) {
	agg := NewAggregator()
	agg.Record(0, "C:", 100, "small.exe", etw.DirectionRead, 4096)
	agg.Record(0, "C:", 200, "big.exe", etw.DirectionWrite, 1024*1024)
	agg.Record(0, "C:", 200, "big.exe", etw.DirectionRead, 8192)
	agg.Record(1, "D:", procinfo.UnknownPID, "<unknown>", etw.DirectionWrite, 16384)
	agg.RecordFilteredOut()

	snap := agg.Snapshot()
	if snap.Total.ReadOps != 2 || snap.Total.WriteOps != 2 {
		t.Fatalf("unexpected total ops: %+v", snap.Total)
	}
	if snap.FilteredOut != 1 {
		t.Fatalf("expected 1 filtered out event, got %d", snap.FilteredOut)
	}
	if len(snap.ByDisk) != 2 {
		t.Fatalf("expected 2 disk rows, got %d", len(snap.ByDisk))
	}
	if len(snap.ByProcess) != 3 {
		t.Fatalf("expected 3 process rows, got %d", len(snap.ByProcess))
	}
	if snap.ByProcess[0].ProcessName != "big.exe" {
		t.Fatalf("expected highest-bytes process first, got %s", snap.ByProcess[0].ProcessName)
	}
	if FormatPID(procinfo.UnknownPID) != "-" {
		t.Fatalf("expected '-' for unknown PID")
	}
}
