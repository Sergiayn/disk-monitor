package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/etw"
	"disk-monitor/internal/procinfo"
	"disk-monitor/internal/topology"
)

var (
	version   = "0.2.0-stage2"
	buildTime = "dev"
)

func main() {
	duration := flag.Duration("duration", 12*time.Second, "Collection duration for live ETW disk monitoring (e.g. 10s, 15s)")
	diskFilter := flag.String("disk", "", "Filter by physical disk (e.g. PhysicalDrive0 or 0)")
	volumesFilter := flag.String("volumes", "", "Filter by comma-separated logical volumes (e.g. C:,D:)")
	topologyOnly := flag.Bool("topology-only", false, "Print physical-to-logical disk topology and exit without starting ETW")
	flag.Parse()

	if *duration <= 0 {
		fmt.Fprintln(os.Stderr, "Error: -duration must be greater than 0")
		os.Exit(2)
	}

	fmt.Printf("disk-monitor %s (passive read-only mode)\n", version)
	fmt.Printf("Target: %s/%s (%s) | Build: %s\n\n", runtime.GOOS, runtime.GOARCH, runtime.Version(), buildTime)

	// 1. Discover and print physical -> logical disk topology.
	topo, err := topology.Discover()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error discovering disk topology: %v\n", err)
		os.Exit(1)
	}
	printTopology(topo)

	if *topologyOnly {
		return
	}

	// 2. Validate physical disk / logical volume filters.
	filter, err := topology.NewFilter(*diskFilter, *volumesFilter, topo)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nFilter error: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("\nMonitoring filter: %s\n", filter.Description())

	// 3. Initialize read-only process/thread resolver and RAM aggregator.
	resolver := procinfo.NewResolver()
	agg := collector.NewAggregator()

	// 4. Start passive real-time ETW session.
	fmt.Printf("Starting ETW session %q for %s (press Ctrl+C to stop early)...\n", etw.SessionName, duration.String())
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
			agg.Record(ev.DiskNumber, vol, pid, procName, ev.Direction, uint64(ev.TransferSize))
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
		os.Exit(1)
	}

	// Guarantee ETW session cleanup on normal exit or signal interruption.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	startedAt := time.Now()
	timer := time.NewTimer(*duration)
	defer timer.Stop()

	progressTicker := time.NewTicker(3 * time.Second)
	defer progressTicker.Stop()

	interrupted := false
collectLoop:
	for {
		select {
		case <-ctx.Done():
			interrupted = true
			fmt.Println("\nInterrupt received, stopping ETW session...")
			break collectLoop
		case <-timer.C:
			break collectLoop
		case <-progressTicker.C:
			elapsed := time.Since(startedAt).Truncate(100 * time.Millisecond)
			snap := agg.Snapshot()
			fmt.Printf("  [%5s] read: %d ops (%s) | write: %d ops (%s)\n",
				elapsed,
				snap.Total.ReadOps, collector.FormatBytes(snap.Total.ReadBytes),
				snap.Total.WriteOps, collector.FormatBytes(snap.Total.WriteBytes),
			)
		}
	}

	elapsed := time.Since(startedAt).Truncate(10 * time.Millisecond)
	if err := session.Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning while stopping ETW session: %v\n", err)
	} else {
		fmt.Printf("ETW session %q stopped cleanly.\n", etw.SessionName)
	}

	snap := agg.Snapshot()
	printReport(snap, elapsed, session.DroppedEvents(), interrupted)
}

func printTopology(topo *topology.Topology) {
	fmt.Println("Disk Topology (Physical -> Logical):")
	if len(topo.PhysicalDisks) == 0 {
		fmt.Println("  (no physical disks mapped)")
	} else {
		for _, pd := range topo.PhysicalDisks {
			var volDescs []string
			for _, v := range pd.Volumes {
				fs := v.FileSystem
				if fs == "" {
					fs = "-"
				}
				meta := fmt.Sprintf("%s, %s", v.DriveType, fs)
				if v.Label != "" {
					meta += fmt.Sprintf(", label=%q", v.Label)
				}
				if len(v.Extents) > 0 {
					meta += fmt.Sprintf(", extents=%d", len(v.Extents))
				}
				volDescs = append(volDescs, fmt.Sprintf("%s [%s]", v.Letter, meta))
			}
			fmt.Printf("  %-15s -> %s\n", pd.Name, strings.Join(volDescs, ", "))
		}
	}

	if len(topo.UnmappedVolumes) > 0 {
		fmt.Println("Unmapped / Non-local Volumes:")
		for _, v := range topo.UnmappedVolumes {
			note := v.MappingNote
			if note == "" {
				note = "unmapped"
			}
			fmt.Printf("  %-4s (%s): %s\n", v.Letter, v.DriveType, note)
		}
	}
}

func printReport(snap collector.Snapshot, elapsed time.Duration, dropped uint64, interrupted bool) {
	status := "completed"
	if interrupted {
		status = "interrupted"
	}

	fmt.Printf("\n=== Disk Activity Summary (%s, elapsed: %s) ===\n", status, elapsed)
	fmt.Printf("Total Read:  %d ops, %s\n", snap.Total.ReadOps, collector.FormatBytes(snap.Total.ReadBytes))
	fmt.Printf("Total Write: %d ops, %s\n", snap.Total.WriteOps, collector.FormatBytes(snap.Total.WriteBytes))
	if snap.FilteredOut > 0 {
		fmt.Printf("Filtered out: %d events outside selected disk/volume filter\n", snap.FilteredOut)
	}
	if dropped > 0 {
		fmt.Printf("Dropped ETW events (channel full): %d\n", dropped)
	}

	if len(snap.ByDisk) == 0 {
		fmt.Println("\nNo matching disk I/O events captured during this interval.")
		return
	}

	fmt.Println("\nBy Physical / Logical Disk:")
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PHYSICAL DISK\tVOLUME\tREAD OPS\tREAD BYTES\tWRITE OPS\tWRITE BYTES")
	for _, d := range snap.ByDisk {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%d\t%s\n",
			d.PhysicalDisk,
			d.LogicalVolume,
			d.ReadOps,
			collector.FormatBytes(d.ReadBytes),
			d.WriteOps,
			collector.FormatBytes(d.WriteBytes),
		)
	}
	_ = w.Flush()

	fmt.Println("\nBy Process and Disk (sorted by total bytes):")
	w = tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tPROCESS\tPHYSICAL DISK\tVOLUME\tREAD OPS\tREAD BYTES\tWRITE OPS\tWRITE BYTES")
	const maxRows = 30
	limit := len(snap.ByProcess)
	if limit > maxRows {
		limit = maxRows
	}
	for _, p := range snap.ByProcess[:limit] {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%d\t%s\n",
			collector.FormatPID(p.PID),
			p.ProcessName,
			p.PhysicalDisk,
			p.LogicalVolume,
			p.ReadOps,
			collector.FormatBytes(p.ReadBytes),
			p.WriteOps,
			collector.FormatBytes(p.WriteBytes),
		)
	}
	_ = w.Flush()
	if len(snap.ByProcess) > maxRows {
		fmt.Printf("... and %d more process/disk entries.\n", len(snap.ByProcess)-maxRows)
	}
}
