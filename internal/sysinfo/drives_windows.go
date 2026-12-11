//go:build windows

package sysinfo

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives      = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW         = kernel32.NewProc("GetDriveTypeW")
	procGetVolumeInformationW = kernel32.NewProc("GetVolumeInformationW")
)

const (
	driveUnknown   = 0
	driveNoRootDir = 1
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
	driveCDROM     = 5
	driveRAMDisk   = 6
)

// ListLogicalDrives enumerates currently available Windows logical drives
// using read-only kernel32.dll calls without CGO.
func ListLogicalDrives() ([]LogicalDrive, error) {
	mask, _, callErr := procGetLogicalDrives.Call()
	if mask == 0 {
		return nil, fmt.Errorf("GetLogicalDrives failed: %w", callErr)
	}

	var drives []LogicalDrive
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}

		root := fmt.Sprintf("%c:\\", 'A'+i)
		drive := LogicalDrive{
			Root:      root,
			DriveType: getDriveType(root),
		}

		label, fs := getVolumeInfo(root)
		drive.Label = label
		drive.FileSystem = fs

		drives = append(drives, drive)
	}

	return drives, nil
}

func getDriveType(root string) string {
	rootPtr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return "Unknown"
	}

	r, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
	switch r {
	case driveNoRootDir:
		return "NoRootDir"
	case driveRemovable:
		return "Removable"
	case driveFixed:
		return "Fixed"
	case driveRemote:
		return "Network"
	case driveCDROM:
		return "CDROM"
	case driveRAMDisk:
		return "RAMDisk"
	case driveUnknown:
		fallthrough
	default:
		return "Unknown"
	}
}

func getVolumeInfo(root string) (label string, fileSystem string) {
	rootPtr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return "", ""
	}

	const maxPath = 261
	volNameBuf := make([]uint16, maxPath)
	fsNameBuf := make([]uint16, maxPath)

	r, _, _ := procGetVolumeInformationW.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&volNameBuf[0])),
		uintptr(len(volNameBuf)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&fsNameBuf[0])),
		uintptr(len(fsNameBuf)),
	)
	if r == 0 {
		// Drive may be unready (e.g. empty optical drive or detached media).
		return "", ""
	}

	return syscall.UTF16ToString(volNameBuf), syscall.UTF16ToString(fsNameBuf)
}
