//go:build windows

package paths

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// DefaultLogPath returns "<CurrentUserDocuments>\disk-activity.jsonl" using Windows Known Folders.
func DefaultLogPath() string {
	if docs, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0); err == nil && docs != "" {
		return filepath.Join(docs, "disk-activity.jsonl")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Documents", "disk-activity.jsonl")
	}
	return "disk-activity.jsonl"
}
