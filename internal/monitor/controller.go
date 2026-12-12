package monitor

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
	"disk-monitor/internal/storage"
	"disk-monitor/internal/topology"
)

// Config holds user-configurable parameters for a monitoring session.
type Config struct {
	OutPath         string
	DiskFilter      string
	VolumesFilter   string
	BucketSize      time.Duration
	FlushInterval   time.Duration
	FlushMaxRecords int
	Duration        time.Duration
}

// Validate checks Config values before starting a monitoring session.
func (c Config) Validate() error {
	if c.BucketSize <= 0 {
		return errors.New("шаг корзины (bucket) должен быть больше 0")
	}
	if c.FlushInterval <= 0 {
		return errors.New("интервал сброса (flush-interval) должен быть больше 0")
	}
	if c.FlushMaxRecords < 0 {
		return errors.New("порог буфера (flush-max-records) не может быть отрицательным")
	}
	if c.Duration < 0 {
		return errors.New("лимит времени (duration) не может быть отрицательным")
	}
	return nil
}

// StatusSnapshot is a thread-safe view of the controller's live or last-completed run.
type StatusSnapshot struct {
	Running       bool
	StartedAt     time.Time
	Elapsed       time.Duration
	FilterDesc    string
	OutPath       string
	Summary       collector.Snapshot
	LiveBuckets   []storage.BucketRecord // chronological live session buckets
	RecentBuckets []storage.BucketRecord // newest-first slice for live Data table
	FlushStats    storage.FlusherStats
	DroppedEvents uint64
	Logs          []string
	Topology      *topology.Topology
}

// Controller manages start/stop lifecycle of passive ETW monitoring and buffered JSONL flushing.
type Controller struct {
	mu sync.Mutex

	topo          *topology.Topology
	running       bool
	startedAt     time.Time
	stoppedAt     time.Time
	filterDesc    string
	outPath       string
	session       *etw.Session
	flusher       *storage.Flusher
	agg           *collector.Aggregator
	liveBuf       *storage.Buffer
	autoStopTimer *time.Timer
	logs          []string
}

// NewController creates a Controller in stopped state and discovers disk topology (read-only).
func NewController() (*Controller, error) {
	c := &Controller{}
	topo, err := topology.Discover()
	if err != nil {
		return c, err
	}
	c.topo = topo
	c.appendLogLocked("Готов к работе. Настройте параметры и нажмите «Старт».")
	return c, nil
}

// RefreshTopology re-scans physical and logical drives while stopped.
func (c *Controller) RefreshTopology() (*topology.Topology, error) {
	topo, err := topology.Discover()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.topo = topo
	c.appendLogLocked(fmt.Sprintf("Топология дисков обновлена (%d физ. дисков).", len(topo.PhysicalDisks)))
	c.mu.Unlock()
	return topo, nil
}

// Start begins passive ETW collection and buffered JSONL logging using cfg.
func (c *Controller) Start(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}

	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return errors.New("мониторинг уже запущен")
	}
	topo := c.topo
	c.mu.Unlock()

	if topo == nil {
		var err error
		topo, err = topology.Discover()
		if err != nil {
			return fmt.Errorf("не удалось определить топологию дисков: %w", err)
		}
		c.mu.Lock()
		c.topo = topo
		c.mu.Unlock()
	}

	filter, err := topology.NewFilter(cfg.DiskFilter, cfg.VolumesFilter, topo)
	if err != nil {
		return err
	}

	trimmedOut := strings.TrimSpace(cfg.OutPath)
	var flusher *storage.Flusher
	if trimmedOut != "" {
		writer, err := storage.NewJSONLWriter(trimmedOut)
		if err != nil {
			return err
		}
		flusher = storage.NewFlusher(writer, storage.FlusherConfig{
			BucketSize:    cfg.BucketSize,
			FlushInterval: cfg.FlushInterval,
			MaxRecords:    cfg.FlushMaxRecords,
			OnFlush: func(res storage.FlushResult) {
				c.mu.Lock()
				if res.Err != nil {
					c.appendLogLocked(fmt.Sprintf("[flush error] %s: %v (возвращено в RAM)", res.Reason, res.Err))
				} else {
					c.appendLogLocked(fmt.Sprintf("[flush] записано %d корзин (%s) в %s (%s)",
						res.Records, collector.FormatBytes(uint64(res.BytesWritten)), writer.Path(), res.Reason))
				}
				c.mu.Unlock()
			},
		})
	}

	resolver := procinfo.NewResolver()
	agg := collector.NewAggregator()
	liveBuf := storage.NewBuffer(cfg.BucketSize)

	session, err := etw.Start(etw.Handlers{
		OnThread: func(tid, pid uint32) {
			resolver.UpdateThread(tid, pid)
		},
		OnProcess: func(pid uint32, imageName string) {
			resolver.UpdateProcess(pid, imageName)
		},
		OnDisk: func(ev etw.DiskEvent) {
			vol := topo.ResolveVolume(ev.DiskNumber, ev.ByteOffset)
			if !filter.Matches(ev.DiskNumber, vol) {
				agg.RecordFilteredOut()
				return
			}
			pid, procName := resolver.Resolve(ev.IssuingTID, ev.HeaderPID)
			physDisk := topology.PhysicalDiskName(ev.DiskNumber)
			agg.Record(ev.DiskNumber, vol, pid, procName, ev.Direction, uint64(ev.TransferSize))
			if n := liveBuf.Add(ev.Timestamp, physDisk, vol, pid, procName, ev.Direction, uint64(ev.TransferSize)); n > 20000 {
				// Bound live view retention to last 30 minutes under heavy sustained I/O.
				liveBuf.PruneOlderThan(time.Now().Add(-30 * time.Minute))
			}
			if flusher != nil {
				flusher.Add(ev.Timestamp, physDisk, vol, pid, procName, ev.Direction, uint64(ev.TransferSize))
			}
		},
	})
	if err != nil {
		if flusher != nil {
			_ = flusher.Close()
		}
		return err
	}

	c.mu.Lock()
	c.running = true
	c.startedAt = time.Now()
	c.stoppedAt = time.Time{}
	c.filterDesc = filter.Description()
	c.outPath = trimmedOut
	c.session = session
	c.flusher = flusher
	c.agg = agg
	c.liveBuf = liveBuf

	if cfg.Duration > 0 {
		c.autoStopTimer = time.AfterFunc(cfg.Duration, func() {
			c.mu.Lock()
			if c.running {
				c.appendLogLocked(fmt.Sprintf("Достигнут лимит времени (%s), остановка...", cfg.Duration))
			}
			c.mu.Unlock()
			_ = c.Stop()
		})
	}

	logTarget := "без записи в файл"
	if trimmedOut != "" {
		logTarget = fmt.Sprintf("файл %s (корзина %s, сброс %s, порог %d)",
			trimmedOut, cfg.BucketSize, cfg.FlushInterval, cfg.FlushMaxRecords)
	}
	c.appendLogLocked(fmt.Sprintf("Старт ETW-сессии %q | фильтр: %s | %s", etw.SessionName, filter.Description(), logTarget))
	c.mu.Unlock()

	return nil
}

// Stop stops the active ETW session and flushes remaining RAM records to disk.
// Safe to call when already stopped.
func (c *Controller) Stop() error {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return nil
	}
	c.running = false
	c.stoppedAt = time.Now()
	session := c.session
	flusher := c.flusher
	timer := c.autoStopTimer
	c.autoStopTimer = nil
	c.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}

	var stopErr error
	if session != nil {
		if err := session.Stop(); err != nil {
			stopErr = err
		}
	}
	if flusher != nil {
		if err := flusher.Close(); err != nil && stopErr == nil {
			stopErr = err
		}
	}

	c.mu.Lock()
	if stopErr != nil {
		c.appendLogLocked(fmt.Sprintf("Остановлено с предупреждением: %v", stopErr))
	} else {
		c.appendLogLocked(fmt.Sprintf("ETW-сессия %q остановлена, буфер RAM сброшен.", etw.SessionName))
	}
	c.mu.Unlock()

	return stopErr
}

// Status returns a thread-safe snapshot for GUI rendering.
func (c *Controller) Status() StatusSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	snap := StatusSnapshot{
		Running:    c.running,
		StartedAt:  c.startedAt,
		FilterDesc: c.filterDesc,
		OutPath:    c.outPath,
		Topology:   c.topo,
		Logs:       append([]string(nil), c.logs...),
	}

	if !c.startedAt.IsZero() {
		if c.running {
			snap.Elapsed = time.Since(c.startedAt).Truncate(time.Second)
		} else if !c.stoppedAt.IsZero() {
			snap.Elapsed = c.stoppedAt.Sub(c.startedAt).Truncate(time.Second)
		}
	}

	if c.agg != nil {
		snap.Summary = c.agg.Snapshot()
	}
	if c.liveBuf != nil {
		live := c.liveBuf.Snapshot()
		snap.LiveBuckets = live
		snap.RecentBuckets = LatestRecords(live, 250)
	}
	if c.flusher != nil {
		snap.FlushStats = c.flusher.Stats()
	}
	if c.session != nil {
		snap.DroppedEvents = c.session.DroppedEvents()
	}

	return snap
}

func (c *Controller) appendLogLocked(msg string) {
	const maxLogLines = 30
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	c.logs = append(c.logs, line)
	if len(c.logs) > maxLogLines {
		c.logs = c.logs[len(c.logs)-maxLogLines:]
	}
}
