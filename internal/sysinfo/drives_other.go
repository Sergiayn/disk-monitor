//go:build !windows

package sysinfo

import "errors"

// ListLogicalDrives is only supported on Windows.
func ListLogicalDrives() ([]LogicalDrive, error) {
	return nil, errors.New("logical drive enumeration is only supported on Windows")
}
