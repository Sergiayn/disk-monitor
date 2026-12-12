package monitor

import (
	"testing"
	"time"

	"disk-monitor/internal/storage"
)

func TestBuildChartSeriesLinearAndGapCompression(t *testing.T) {
	pid1 := uint32(100)
	pid2 := uint32(200)
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	records := []storage.BucketRecord{
		{BucketTimestamp: base, PhysicalDisk: "PhysicalDrive1", LogicalDisk: "C:", PID: &pid1, ProcessName: "app.exe", Direction: "read", Bytes: 1000, OpsCount: 2},
		{BucketTimestamp: base, PhysicalDisk: "PhysicalDrive1", LogicalDisk: "C:", PID: &pid2, ProcessName: "db.exe", Direction: "write", Bytes: 2000, OpsCount: 5},
		{BucketTimestamp: base.Add(10 * time.Second), PhysicalDisk: "PhysicalDrive2", LogicalDisk: "D:", PID: &pid1, ProcessName: "app.exe", Direction: "read", Bytes: 500, OpsCount: 1},
		// 5-minute idle gap (> 60s)
		{BucketTimestamp: base.Add(5*time.Minute + 10*time.Second), PhysicalDisk: "PhysicalDrive2", LogicalDisk: "D:", PID: &pid2, ProcessName: "db.exe", Direction: "write", Bytes: 4096, OpsCount: 8},
	}

	vols, procs := ExtractChartFilters(records)
	if len(vols) != 2 || len(procs) != 2 {
		t.Fatalf("expected 2 volumes and 2 processes, got %d / %d", len(vols), len(procs))
	}

	// 1. Linear timeline (no gap compression)
	lin := BuildChartSeries(records, NewFilterSelection(), NewFilterSelection(), false, DefaultGapThreshold)
	if len(lin.Points) != 3 {
		t.Fatalf("expected 3 unique timestamps, got %d", len(lin.Points))
	}
	if len(lin.Gaps) != 0 {
		t.Fatalf("expected 0 gaps in linear mode, got %d", len(lin.Gaps))
	}
	if lin.MaxAxisX != 310.0 {
		t.Fatalf("expected linear MaxAxisX=310.0, got %.2f", lin.MaxAxisX)
	}
	if lin.Points[0].ReadBytes != 1000 || lin.Points[0].WriteBytes != 2000 {
		t.Fatalf("unexpected bucket 0 totals: %+v", lin.Points[0])
	}

	// 2. Compressed timeline (> 60s gap collapsed)
	comp := BuildChartSeries(records, NewFilterSelection(), NewFilterSelection(), true, DefaultGapThreshold)
	if len(comp.Gaps) != 1 {
		t.Fatalf("expected 1 compressed gap, got %d", len(comp.Gaps))
	}
	if comp.Gaps[0].Duration != 5*time.Minute {
		t.Fatalf("expected gap duration 5m, got %v", comp.Gaps[0].Duration)
	}
	if comp.MaxAxisX >= 100.0 {
		t.Fatalf("expected compressed MaxAxisX to be much shorter than 310s, got %.2f", comp.MaxAxisX)
	}
	if got := comp.AxisXToTime(comp.Points[2].AxisX); !got.Equal(base.Add(5*time.Minute + 10*time.Second)) {
		t.Fatalf("AxisXToTime mismatch: got %v", got)
	}

	// 3. Filter exclusion: exclude volume D:
	volSel := NewFilterSelection()
	volSel.SetSelected("D:", false)
	filtered := BuildChartSeries(records, volSel, NewFilterSelection(), false, DefaultGapThreshold)
	if len(filtered.Points) != 1 {
		t.Fatalf("expected 1 point after excluding D:, got %d", len(filtered.Points))
	}

	// 4. SelectNone + re-enable only db.exe
	procSel := NewFilterSelection()
	procSel.SelectNone()
	procSel.SetSelected("db.exe|200", true)
	onlyDB := BuildChartSeries(records, NewFilterSelection(), procSel, false, DefaultGapThreshold)
	if onlyDB.TotalReadBytes != 0 || onlyDB.TotalWriteBytes != 6096 {
		t.Fatalf("expected only db.exe writes (6096 B), got R=%d W=%d", onlyDB.TotalReadBytes, onlyDB.TotalWriteBytes)
	}
}

func TestChartViewportZoomAndPan(t *testing.T) {
	pid := uint32(42)
	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var records []storage.BucketRecord
	for i := 0; i <= 100; i += 10 {
		records = append(records, storage.BucketRecord{
			BucketTimestamp: base.Add(time.Duration(i) * time.Second),
			PhysicalDisk:    "PhysicalDrive1",
			LogicalDisk:     "C:",
			PID:             &pid,
			ProcessName:     "worker.exe",
			Direction:       "write",
			Bytes:           1024,
			OpsCount:        1,
		})
	}

	series := BuildChartSeries(records, NewFilterSelection(), NewFilterSelection(), false, DefaultGapThreshold)
	vp := NewChartViewport()

	s0, e0 := vp.EffectiveRange(series)
	if s0 != 0 || e0 != 100 {
		t.Fatalf("expected [0, 100], got [%.1f, %.1f]", s0, e0)
	}

	vp.ZoomAt(series, 0.5, 0.5)
	s1, e1 := vp.EffectiveRange(series)
	if s1 != 25 || e1 != 75 {
		t.Fatalf("expected [25, 75] after 2x zoom at center, got [%.1f, %.1f]", s1, e1)
	}
	if vp.ZoomPercent(series) != 200 {
		t.Fatalf("expected 200%% zoom, got %d%%", vp.ZoomPercent(series))
	}

	vp.PanBy(series, 1.0) // Pan right by full viewport width -> clamped to [50, 100]
	s2, e2 := vp.EffectiveRange(series)
	if s2 != 50 || e2 != 100 {
		t.Fatalf("expected clamped [50, 100], got [%.1f, %.1f]", s2, e2)
	}

	vp.Reset()
	if !vp.AutoFit || vp.ZoomPercent(series) != 100 {
		t.Fatalf("expected Reset() to restore AutoFit and 100%% zoom")
	}
}
