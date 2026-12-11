package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"disk-monitor/internal/sysinfo"
)

var (
	version   = "0.1.0-stage1"
	buildTime = "dev"
)

func main() {
	fmt.Printf("disk-monitor %s\n", version)
	fmt.Printf("Status:     OK (Stage 1 stub - passive read-only mode)\n")
	fmt.Printf("Target:     %s/%s (%s)\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Printf("Build time: %s\n", buildTime)
	fmt.Printf("Started at: %s\n", time.Now().Format(time.RFC3339))

	drives, err := sysinfo.ListLogicalDrives()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Logical drives: error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\nLogical drives (%d):\n", len(drives))
	for _, d := range drives {
		fs := d.FileSystem
		if fs == "" {
			fs = "-"
		}
		label := d.Label
		if label == "" {
			label = "-"
		}
		fmt.Printf("  %-4s  type=%-9s  fs=%-6s  label=%s\n", d.Root, d.DriveType, fs, label)
	}

	fmt.Println("\nDone.")
}
