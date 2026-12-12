package monitor

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/storage"
)

// ChartMetric selects whether the Y axis plots byte volume or operation count.
type ChartMetric int

const (
	MetricBytes ChartMetric = iota
	MetricOps
)

// ChartDirection selects which I/O directions are rendered on the chart.
type ChartDirection int

const (
	DirBoth ChartDirection = iota
	DirRead
	DirWrite
)

// DefaultGapThreshold is the idle interval threshold for the "Hide gaps > 60s" mode.
const DefaultGapThreshold = 60 * time.Second

// FilterSelection maintains a checkbox selection set that gracefully handles newly
// appearing items during live telemetry updates.
type FilterSelection struct {
	DefaultExcluded bool
	Overrides       map[string]bool
}

// NewFilterSelection creates a selection with all items included by default.
func NewFilterSelection() *FilterSelection {
	return &FilterSelection{
		Overrides: make(map[string]bool),
	}
}

// IsSelected returns whether key is currently checked/visible.
func (f *FilterSelection) IsSelected(key string) bool {
	if f == nil {
		return true
	}
	if v, ok := f.Overrides[key]; ok {
		return v
	}
	return !f.DefaultExcluded
}

// SetSelected explicitly marks key as checked or unchecked.
func (f *FilterSelection) SetSelected(key string, selected bool) {
	if f == nil {
		return
	}
	if f.Overrides == nil {
		f.Overrides = make(map[string]bool)
	}
	if selected == !f.DefaultExcluded {
		delete(f.Overrides, key)
	} else {
		f.Overrides[key] = selected
	}
}

// SelectAll resets the filter so all current and future items are checked.
func (f *FilterSelection) SelectAll() {
	if f == nil {
		return
	}
	f.DefaultExcluded = false
	f.Overrides = make(map[string]bool)
}

// SelectNone marks all current and future items as unchecked until individually enabled.
func (f *FilterSelection) SelectNone() {
	if f == nil {
		return
	}
	f.DefaultExcluded = true
	f.Overrides = make(map[string]bool)
}

// ChartFilterItem represents an entry in the logical-disk or process checkbox list.
type ChartFilterItem struct {
	Key        string
	Label      string
	TotalBytes uint64
	TotalOps   uint64
}

// VolumeFilterKey returns the normalized filter key for a bucket's logical volume.
func VolumeFilterKey(rec storage.BucketRecord) string {
	v := strings.TrimSpace(rec.LogicalDisk)
	if v == "" {
		return "-"
	}
	return v
}

// ProcessFilterKey returns a stable filter key combining process name and PID.
func ProcessFilterKey(rec storage.BucketRecord) string {
	name := strings.TrimSpace(rec.ProcessName)
	if name == "" {
		name = "unknown"
	}
	if rec.PID == nil {
		return name + "|-"
	}
	return fmt.Sprintf("%s|%d", name, *rec.PID)
}

// ProcessFilterLabel returns a human-readable label for the process filter list.
func ProcessFilterLabel(rec storage.BucketRecord) string {
	name := strings.TrimSpace(rec.ProcessName)
	if name == "" {
		name = "unknown"
	}
	if rec.PID == nil {
		return fmt.Sprintf("%s (PID -)", name)
	}
	return fmt.Sprintf("%s (%d)", name, *rec.PID)
}

// ExtractChartFilters collects distinct logical disks and processes from records,
// sorted by total bytes descending so the most active items appear at the top.
func ExtractChartFilters(records []storage.BucketRecord) (volumes []ChartFilterItem, processes []ChartFilterItem) {
	volMap := make(map[string]*ChartFilterItem)
	procMap := make(map[string]*ChartFilterItem)

	for _, rec := range records {
		vk := VolumeFilterKey(rec)
		vi, ok := volMap[vk]
		if !ok {
			vi = &ChartFilterItem{Key: vk, Label: vk}
			volMap[vk] = vi
		}
		vi.TotalBytes += rec.Bytes
		vi.TotalOps += rec.OpsCount

		pk := ProcessFilterKey(rec)
		pi, ok := procMap[pk]
		if !ok {
			pi = &ChartFilterItem{Key: pk, Label: ProcessFilterLabel(rec)}
			procMap[pk] = pi
		}
		pi.TotalBytes += rec.Bytes
		pi.TotalOps += rec.OpsCount
	}

	volumes = make([]ChartFilterItem, 0, len(volMap))
	for _, v := range volMap {
		volumes = append(volumes, *v)
	}
	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].TotalBytes != volumes[j].TotalBytes {
			return volumes[i].TotalBytes > volumes[j].TotalBytes
		}
		return volumes[i].Label < volumes[j].Label
	})

	processes = make([]ChartFilterItem, 0, len(procMap))
	for _, p := range procMap {
		processes = append(processes, *p)
	}
	sort.Slice(processes, func(i, j int) bool {
		if processes[i].TotalBytes != processes[j].TotalBytes {
			return processes[i].TotalBytes > processes[j].TotalBytes
		}
		if processes[i].TotalOps != processes[j].TotalOps {
			return processes[i].TotalOps > processes[j].TotalOps
		}
		return strings.ToLower(processes[i].Label) < strings.ToLower(processes[j].Label)
	})

	return volumes, processes
}

// ChartPoint holds aggregated read/write telemetry for a single timestamp bucket.
type ChartPoint struct {
	Time       time.Time
	AxisX      float64
	ReadBytes  uint64
	WriteBytes uint64
	ReadOps    uint64
	WriteOps   uint64
	TopProcs   []string
}

// ReadValue returns the read value for the chosen metric.
func (p ChartPoint) ReadValue(m ChartMetric) float64 {
	if m == MetricOps {
		return float64(p.ReadOps)
	}
	return float64(p.ReadBytes)
}

// WriteValue returns the write value for the chosen metric.
func (p ChartPoint) WriteValue(m ChartMetric) float64 {
	if m == MetricOps {
		return float64(p.WriteOps)
	}
	return float64(p.WriteBytes)
}

// ChartGap describes a collapsed idle interval (> gapThreshold) on the compressed time axis.
type ChartGap struct {
	StartAxisX float64
	EndAxisX   float64
	FromTime   time.Time
	ToTime     time.Time
	Duration   time.Duration
}

// ChartSeries holds the complete processed time series ready for Win32 GDI rendering.
type ChartSeries struct {
	Points          []ChartPoint
	Gaps            []ChartGap
	MinAxisX        float64
	MaxAxisX        float64
	MinTime         time.Time
	MaxTime         time.Time
	MaxReadBytes    uint64
	MaxWriteBytes   uint64
	MaxReadOps      uint64
	MaxWriteOps     uint64
	TotalReadBytes  uint64
	TotalWriteBytes uint64
	TotalReadOps    uint64
	TotalWriteOps   uint64
	CompressGaps    bool
	GapThreshold    time.Duration
	BucketsIncluded int
}

// BuildChartSeries filters records by logical volume and process selections, aggregates them
// per timestamp bucket, and optionally compresses idle gaps longer than gapThreshold.
func BuildChartSeries(
	records []storage.BucketRecord,
	volSel *FilterSelection,
	procSel *FilterSelection,
	compressGaps bool,
	gapThreshold time.Duration,
) ChartSeries {
	if gapThreshold <= 0 {
		gapThreshold = DefaultGapThreshold
	}

	type procContrib struct {
		label string
		bytes uint64
		ops   uint64
	}
	type tsAccum struct {
		ts         time.Time
		readBytes  uint64
		writeBytes uint64
		readOps    uint64
		writeOps   uint64
		procs      map[string]*procContrib
	}

	byTS := make(map[int64]*tsAccum)
	included := 0

	for _, rec := range records {
		if !volSel.IsSelected(VolumeFilterKey(rec)) {
			continue
		}
		if !procSel.IsSelected(ProcessFilterKey(rec)) {
			continue
		}

		ts := rec.BucketTimestamp.UTC().Truncate(time.Second)
		key := ts.Unix()
		acc, ok := byTS[key]
		if !ok {
			acc = &tsAccum{
				ts:    ts,
				procs: make(map[string]*procContrib),
			}
			byTS[key] = acc
		}

		switch strings.ToLower(strings.TrimSpace(rec.Direction)) {
		case "read":
			acc.readBytes += rec.Bytes
			acc.readOps += rec.OpsCount
		case "write":
			acc.writeBytes += rec.Bytes
			acc.writeOps += rec.OpsCount
		default:
			continue
		}
		included++

		pk := ProcessFilterKey(rec)
		pc, ok := acc.procs[pk]
		if !ok {
			pc = &procContrib{label: ProcessFilterLabel(rec)}
			acc.procs[pk] = pc
		}
		pc.bytes += rec.Bytes
		pc.ops += rec.OpsCount
	}

	series := ChartSeries{
		CompressGaps:    compressGaps,
		GapThreshold:    gapThreshold,
		BucketsIncluded: included,
	}
	if len(byTS) == 0 {
		return series
	}

	keys := make([]int64, 0, len(byTS))
	for k := range byTS {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	points := make([]ChartPoint, 0, len(keys))
	for _, k := range keys {
		acc := byTS[k]
		contribs := make([]*procContrib, 0, len(acc.procs))
		for _, pc := range acc.procs {
			contribs = append(contribs, pc)
		}
		sort.Slice(contribs, func(i, j int) bool {
			if contribs[i].bytes != contribs[j].bytes {
				return contribs[i].bytes > contribs[j].bytes
			}
			return contribs[i].ops > contribs[j].ops
		})

		topN := len(contribs)
		if topN > 3 {
			topN = 3
		}
		topProcs := make([]string, 0, topN)
		for i := 0; i < topN; i++ {
			c := contribs[i]
			topProcs = append(topProcs, fmt.Sprintf("%s: %s (%d ops)", c.label, collector.FormatBytes(c.bytes), c.ops))
		}

		pt := ChartPoint{
			Time:       acc.ts,
			ReadBytes:  acc.readBytes,
			WriteBytes: acc.writeBytes,
			ReadOps:    acc.readOps,
			WriteOps:   acc.writeOps,
			TopProcs:   topProcs,
		}
		points = append(points, pt)

		if pt.ReadBytes > series.MaxReadBytes {
			series.MaxReadBytes = pt.ReadBytes
		}
		if pt.WriteBytes > series.MaxWriteBytes {
			series.MaxWriteBytes = pt.WriteBytes
		}
		if pt.ReadOps > series.MaxReadOps {
			series.MaxReadOps = pt.ReadOps
		}
		if pt.WriteOps > series.MaxWriteOps {
			series.MaxWriteOps = pt.WriteOps
		}
		series.TotalReadBytes += pt.ReadBytes
		series.TotalWriteBytes += pt.WriteBytes
		series.TotalReadOps += pt.ReadOps
		series.TotalWriteOps += pt.WriteOps
	}

	series.MinTime = points[0].Time
	series.MaxTime = points[len(points)-1].Time

	if !compressGaps {
		origin := points[0].Time
		for i := range points {
			points[i].AxisX = points[i].Time.Sub(origin).Seconds()
		}
	} else {
		// Compute total active span (excluding gaps > gapThreshold) to size collapsed visual gaps cleanly.
		activeSpan := 0.0
		for i := 1; i < len(points); i++ {
			dt := points[i].Time.Sub(points[i-1].Time)
			if dt <= gapThreshold {
				activeSpan += dt.Seconds()
			}
		}
		if activeSpan < 10.0 {
			activeSpan = 10.0
		}
		visualGapSec := activeSpan * 0.05
		if visualGapSec < 2.0 {
			visualGapSec = 2.0
		}
		if visualGapSec > 30.0 {
			visualGapSec = 30.0
		}

		curX := 0.0
		points[0].AxisX = 0.0
		for i := 1; i < len(points); i++ {
			dt := points[i].Time.Sub(points[i-1].Time)
			if dt > gapThreshold {
				startX := curX
				endX := curX + visualGapSec
				series.Gaps = append(series.Gaps, ChartGap{
					StartAxisX: startX,
					EndAxisX:   endX,
					FromTime:   points[i-1].Time,
					ToTime:     points[i].Time,
					Duration:   dt,
				})
				curX = endX
			} else {
				curX += dt.Seconds()
			}
			points[i].AxisX = curX
		}
	}

	series.Points = points
	series.MinAxisX = points[0].AxisX
	series.MaxAxisX = points[len(points)-1].AxisX
	if series.MaxAxisX <= series.MinAxisX {
		series.MaxAxisX = series.MinAxisX + 1.0
	}
	return series
}

// AxisXToTime maps a logical X coordinate back to a wall-clock timestamp for axis tick labels.
func (s ChartSeries) AxisXToTime(axisX float64) time.Time {
	if len(s.Points) == 0 {
		return time.Time{}
	}
	if !s.CompressGaps {
		return s.MinTime.Add(time.Duration(axisX * float64(time.Second)))
	}
	if axisX <= s.Points[0].AxisX {
		return s.Points[0].Time
	}
	last := s.Points[len(s.Points)-1]
	if axisX >= last.AxisX {
		return last.Time
	}
	// Binary search for the right bracket in s.Points.
	idx := sort.Search(len(s.Points), func(i int) bool {
		return s.Points[i].AxisX >= axisX
	})
	if idx <= 0 {
		return s.Points[0].Time
	}
	if idx >= len(s.Points) {
		return last.Time
	}
	p0 := s.Points[idx-1]
	p1 := s.Points[idx]
	span := p1.AxisX - p0.AxisX
	if span <= 0 {
		return p0.Time
	}
	frac := (axisX - p0.AxisX) / span
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	dt := p1.Time.Sub(p0.Time)
	return p0.Time.Add(time.Duration(frac * float64(dt)))
}

// ChartViewport manages zoom and pan state along the logical time axis.
type ChartViewport struct {
	AutoFit   bool
	ViewStart float64
	ViewEnd   float64
}

// NewChartViewport returns a viewport initialized to auto-fit the full series.
func NewChartViewport() ChartViewport {
	return ChartViewport{AutoFit: true}
}

// Reset restores full auto-fit zoom across the entire time range.
func (v *ChartViewport) Reset() {
	v.AutoFit = true
	v.ViewStart = 0
	v.ViewEnd = 0
}

// EffectiveRange returns the active [start, end] logical X window clamped to the series bounds.
func (v *ChartViewport) EffectiveRange(s ChartSeries) (float64, float64) {
	if len(s.Points) == 0 {
		return 0, 1
	}
	domainSpan := s.MaxAxisX - s.MinAxisX
	if domainSpan <= 0 {
		return s.MinAxisX, s.MinAxisX + 1.0
	}
	if v.AutoFit || v.ViewEnd <= v.ViewStart {
		return s.MinAxisX, s.MaxAxisX
	}

	span := v.ViewEnd - v.ViewStart
	if span >= domainSpan {
		v.AutoFit = true
		return s.MinAxisX, s.MaxAxisX
	}
	minSpan := math.Min(domainSpan, 4.0)
	if span < minSpan {
		span = minSpan
	}

	start := v.ViewStart
	end := start + span
	if start < s.MinAxisX {
		start = s.MinAxisX
		end = start + span
	}
	if end > s.MaxAxisX {
		end = s.MaxAxisX
		start = end - span
		if start < s.MinAxisX {
			start = s.MinAxisX
		}
	}
	v.ViewStart = start
	v.ViewEnd = end
	return start, end
}

// ZoomAt scales the visible time window by factor (<1 zooms in, >1 zooms out)
// keeping anchorFrac (0..1) fixed on screen.
func (v *ChartViewport) ZoomAt(s ChartSeries, anchorFrac, factor float64) {
	if len(s.Points) < 2 || factor <= 0 {
		return
	}
	if anchorFrac < 0 {
		anchorFrac = 0
	}
	if anchorFrac > 1 {
		anchorFrac = 1
	}

	curStart, curEnd := v.EffectiveRange(s)
	curSpan := curEnd - curStart
	domainSpan := s.MaxAxisX - s.MinAxisX
	if domainSpan <= 0 {
		return
	}

	newSpan := curSpan * factor
	minSpan := math.Min(domainSpan, 4.0)
	if newSpan < minSpan {
		newSpan = minSpan
	}
	if newSpan >= domainSpan*0.995 {
		v.Reset()
		return
	}

	anchorX := curStart + anchorFrac*curSpan
	newStart := anchorX - anchorFrac*newSpan
	newEnd := newStart + newSpan

	if newStart < s.MinAxisX {
		newStart = s.MinAxisX
		newEnd = newStart + newSpan
	}
	if newEnd > s.MaxAxisX {
		newEnd = s.MaxAxisX
		newStart = newEnd - newSpan
		if newStart < s.MinAxisX {
			newStart = s.MinAxisX
		}
	}

	v.AutoFit = false
	v.ViewStart = newStart
	v.ViewEnd = newEnd
}

// PanBy shifts the visible window by deltaFrac of the current visible width.
func (v *ChartViewport) PanBy(s ChartSeries, deltaFrac float64) {
	if len(s.Points) < 2 || v.AutoFit {
		return
	}
	curStart, curEnd := v.EffectiveRange(s)
	span := curEnd - curStart
	shift := deltaFrac * span
	newStart := curStart + shift
	newEnd := curEnd + shift
	if newStart < s.MinAxisX {
		newStart = s.MinAxisX
		newEnd = newStart + span
	}
	if newEnd > s.MaxAxisX {
		newEnd = s.MaxAxisX
		newStart = newEnd - span
		if newStart < s.MinAxisX {
			newStart = s.MinAxisX
		}
	}
	v.ViewStart = newStart
	v.ViewEnd = newEnd
}

// ZoomPercent returns the zoom level as a percentage (100% = full range).
func (v *ChartViewport) ZoomPercent(s ChartSeries) int {
	if len(s.Points) < 2 || v.AutoFit {
		return 100
	}
	domainSpan := s.MaxAxisX - s.MinAxisX
	curStart, curEnd := v.EffectiveRange(s)
	curSpan := curEnd - curStart
	if domainSpan <= 0 || curSpan <= 0 {
		return 100
	}
	pct := int(math.Round((domainSpan / curSpan) * 100.0))
	if pct < 100 {
		pct = 100
	}
	return pct
}

// FormatGapDuration formats a skipped idle duration compactly (e.g. "2м 15с", "1ч 04м").
func FormatGapDuration(d time.Duration) string {
	sec := int64(d.Round(time.Second) / time.Second)
	if sec < 60 {
		return fmt.Sprintf("%dс", sec)
	}
	if sec < 3600 {
		m := sec / 60
		s := sec % 60
		if s == 0 {
			return fmt.Sprintf("%dм", m)
		}
		return fmt.Sprintf("%dм %dс", m, s)
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	if m == 0 {
		return fmt.Sprintf("%dч", h)
	}
	return fmt.Sprintf("%dч %02dм", h, m)
}
