package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"disk-monitor/internal/gui"
	"disk-monitor/internal/monitor"
	"disk-monitor/internal/paths"
)

var (
	version   = "0.4.0-stage4"
	buildTime = "dev"
)

func main() {
	defaultOut := paths.DefaultLogPath()

	outPath := flag.String("out", defaultOut, "Path to unencrypted JSONL output file")
	diskFilter := flag.String("disk", "", "Pre-select physical disk (e.g. PhysicalDrive1 or 1)")
	volumesFilter := flag.String("volumes", "", "Pre-fill logical volumes filter (e.g. C:,D:)")
	bucketSize := flag.Duration("bucket", time.Second, "Time bucket step for RAM aggregation")
	flushInterval := flag.Duration("flush-interval", 30*time.Second, "Interval for batched flush from RAM to disk")
	flushMaxRecords := flag.Int("flush-max-records", 5000, "RAM buffer record threshold for early flush (0 disables threshold)")
	duration := flag.Duration("duration", 0, "Optional auto-stop duration (0 = manual Stop)")
	flag.Parse()

	cfg := monitor.Config{
		OutPath:         *outPath,
		DiskFilter:      *diskFilter,
		VolumesFilter:   *volumesFilter,
		BucketSize:      *bucketSize,
		FlushInterval:   *flushInterval,
		FlushMaxRecords: *flushMaxRecords,
		Duration:        *duration,
	}

	if err := gui.Run(cfg, version, buildTime); err != nil {
		fmt.Fprintf(os.Stderr, "GUI error: %v\n", err)
		os.Exit(1)
	}
}
