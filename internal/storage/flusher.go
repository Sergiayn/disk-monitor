package storage

import (
	"sync"
	"time"

	"disk-monitor/internal/etw"
)

// FlushResult describes one completed flush attempt from RAM buffer to disk.
type FlushResult struct {
	Reason       string
	Records      int
	BytesWritten int64
	At           time.Time
	Err          error
}

// FlusherStats summarizes persistence activity over a run.
type FlusherStats struct {
	Flushes       int
	Records       uint64
	BytesWritten  int64
	Errors        int
	LastFlushAt   time.Time
	PendingInRAM  int
}

// FlusherConfig configures RAM aggregation and infrequent batched disk flushes.
type FlusherConfig struct {
	BucketSize    time.Duration
	FlushInterval time.Duration
	MaxRecords    int
	OnFlush       func(FlushResult)
}

// Flusher owns a RAM Buffer and flushes batches to a JSONLWriter by timer, threshold, and on Close.
type Flusher struct {
	buf           *Buffer
	writer        *JSONLWriter
	flushInterval time.Duration
	maxRecords    int
	onFlush       func(FlushResult)

	thresholdCh chan struct{}
	stopCh      chan struct{}
	doneCh      chan struct{}
	closeOnce   sync.Once

	statsMu sync.Mutex
	stats   FlusherStats
}

// NewFlusher starts background timer/threshold flushing for the given JSONLWriter.
func NewFlusher(writer *JSONLWriter, cfg FlusherConfig) *Flusher {
	if cfg.BucketSize <= 0 {
		cfg.BucketSize = time.Second
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 30 * time.Second
	}

	f := &Flusher{
		buf:           NewBuffer(cfg.BucketSize),
		writer:        writer,
		flushInterval: cfg.FlushInterval,
		maxRecords:    cfg.MaxRecords,
		onFlush:       cfg.OnFlush,
		thresholdCh:   make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}

	go f.loop()
	return f
}

// Add appends a disk event into the RAM time-bucket buffer without performing disk I/O.
func (f *Flusher) Add(ts time.Time, physicalDisk, logicalDisk string, pid uint32, processName string, dir etw.Direction, bytes uint64) {
	if f == nil {
		return
	}
	pending := f.buf.Add(ts, physicalDisk, logicalDisk, pid, processName, dir, bytes)
	if f.maxRecords > 0 && pending >= f.maxRecords {
		select {
		case f.thresholdCh <- struct{}{}:
		default:
		}
	}
}

// Stats returns a snapshot of flush counts and currently buffered RAM records.
func (f *Flusher) Stats() FlusherStats {
	if f == nil {
		return FlusherStats{}
	}
	f.statsMu.Lock()
	s := f.stats
	f.statsMu.Unlock()
	s.PendingInRAM = f.buf.PendingCount()
	return s
}

// Close stops the periodic flusher goroutine and performs a final flush of all remaining RAM records.
func (f *Flusher) Close() error {
	if f == nil {
		return nil
	}
	var finalErr error
	f.closeOnce.Do(func() {
		close(f.stopCh)
		<-f.doneCh
		finalErr = f.flush("shutdown", true)
	})
	return finalErr
}

func (f *Flusher) loop() {
	defer close(f.doneCh)

	ticker := time.NewTicker(f.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-f.stopCh:
			return
		case <-ticker.C:
			_ = f.flush("timer", false)
		case <-f.thresholdCh:
			// Prefer draining completed buckets; if the active second itself exceeded maxRecords, drain all.
			if err := f.flush("buffer-threshold", false); err == nil && f.maxRecords > 0 && f.buf.PendingCount() >= f.maxRecords {
				_ = f.flush("buffer-threshold", true)
			}
		}
	}
}

func (f *Flusher) flush(reason string, drainAll bool) error {
	var records []BucketRecord
	if drainAll {
		records = f.buf.DrainAll()
	} else {
		records = f.buf.DrainCompleted(time.Now())
	}
	if len(records) == 0 {
		return nil
	}

	written, err := f.writer.WriteBatch(records)
	now := time.Now()
	if err != nil {
		// Preserve data in RAM so the next flush or shutdown can retry.
		f.buf.Requeue(records)
		f.statsMu.Lock()
		f.stats.Errors++
		f.statsMu.Unlock()
		if f.onFlush != nil {
			f.onFlush(FlushResult{
				Reason:  reason,
				Records: len(records),
				At:      now,
				Err:     err,
			})
		}
		return err
	}

	f.statsMu.Lock()
	f.stats.Flushes++
	f.stats.Records += uint64(len(records))
	f.stats.BytesWritten += written
	f.stats.LastFlushAt = now
	f.statsMu.Unlock()

	if f.onFlush != nil {
		f.onFlush(FlushResult{
			Reason:       reason,
			Records:      len(records),
			BytesWritten: written,
			At:           now,
		})
	}
	return nil
}
