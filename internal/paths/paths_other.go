//go:build !windows

package paths

import (
	"os"
	"path/filepath"
)

// DefaultLogPath returns "<Home>/Documents/disk-activity.jsonl" on non-Windows platforms.
func DefaultLogPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Documents", "disk-activity.jsonl")
	}
	return "disk-activity.jsonl"
}
