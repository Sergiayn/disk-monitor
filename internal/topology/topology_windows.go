//go:build windows

package topology

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// CTL_CODE(IOCTL_VOLUME_BASE ('V' = 0x56), 0x0000, METHOD_BUFFERED, FILE_ANY_ACCESS)
	ioctlVolumeGetVolumeDiskExtents = 0x00560000

	// CTL_CODE(IOCTL_STORAGE_BASE (0x2D), 0x0420, METHOD_BUFFERED, FILE_ANY_ACCESS)
	ioctlStorageGetDeviceNumber = 0x002D1080
)

type storageDeviceNumber struct {
	DeviceType      uint32
	DeviceNumber    uint32
	PartitionNumber uint32
}

type diskExtentRaw struct {
	DiskNumber     uint32
	_              uint32 // 8-byte alignment for LARGE_INTEGER
	StartingOffset int64
	ExtentLength   int64
}

type volumeDiskExtentsRaw struct {
	NumberOfDiskExtents uint32
	_                   uint32
	Extents             [1]diskExtentRaw
}

// Compile-time struct layout assertions matching Windows winioctl.h.
var (
	_ [12 - unsafe.Sizeof(storageDeviceNumber{})]byte
	_ [unsafe.Sizeof(storageDeviceNumber{}) - 12]byte
	_ [24 - unsafe.Sizeof(diskExtentRaw{})]byte
	_ [unsafe.Sizeof(diskExtentRaw{}) - 24]byte
	_ [32 - unsafe.Sizeof(volumeDiskExtentsRaw{})]byte
	_ [unsafe.Sizeof(volumeDiskExtentsRaw{}) - 32]byte
)

// Discover enumerates Windows logical volumes and maps them to physical disks
// strictly in read-only mode via Windows API / IOCTL.
func Discover() (*Topology, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("GetLogicalDrives failed: %w", err)
	}

	var volumes []LogicalVolume
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}

		letter := fmt.Sprintf("%c:", 'A'+i)
		root := letter + `\`
		driveTypeCode := getDriveTypeCode(root)
		driveType := driveTypeName(driveTypeCode)

		vol := LogicalVolume{
			Letter:    letter,
			Root:      root,
			DriveType: driveType,
		}

		// Avoid blocking on disconnected network shares.
		if driveTypeCode == windows.DRIVE_REMOTE {
			vol.MappingNote = "network drive"
			volumes = append(volumes, vol)
			continue
		}

		vol.Label, vol.FileSystem = getVolumeInfo(root)

		if driveTypeCode == windows.DRIVE_CDROM || driveTypeCode == windows.DRIVE_NO_ROOT_DIR {
			vol.MappingNote = "non-disk volume"
			volumes = append(volumes, vol)
			continue
		}

		populatePhysicalMapping(&vol)
		volumes = append(volumes, vol)
	}

	return BuildTopology(volumes), nil
}

func getDriveTypeCode(root string) uint32 {
	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(rootPtr)
}

func driveTypeName(code uint32) string {
	switch code {
	case windows.DRIVE_NO_ROOT_DIR:
		return "NoRootDir"
	case windows.DRIVE_REMOVABLE:
		return "Removable"
	case windows.DRIVE_FIXED:
		return "Fixed"
	case windows.DRIVE_REMOTE:
		return "Network"
	case windows.DRIVE_CDROM:
		return "CDROM"
	case windows.DRIVE_RAMDISK:
		return "RAMDisk"
	default:
		return "Unknown"
	}
}

func getVolumeInfo(root string) (label string, fileSystem string) {
	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return "", ""
	}
	volBuf := make([]uint16, windows.MAX_PATH+1)
	fsBuf := make([]uint16, windows.MAX_PATH+1)
	err = windows.GetVolumeInformation(
		rootPtr,
		&volBuf[0],
		uint32(len(volBuf)),
		nil,
		nil,
		nil,
		&fsBuf[0],
		uint32(len(fsBuf)),
	)
	if err != nil {
		return "", ""
	}
	return windows.UTF16ToString(volBuf), windows.UTF16ToString(fsBuf)
}

func openVolumeReadOnly(letter string) (windows.Handle, error) {
	devicePath := `\\.\` + letter
	pathPtr, err := windows.UTF16PtrFromString(devicePath)
	if err != nil {
		return windows.InvalidHandle, err
	}

	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)

	// First try metadata-only access (desiredAccess = 0) which needs no write/read data permissions.
	h, err := windows.CreateFile(
		pathPtr,
		0,
		shareMode,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err == nil {
		return h, nil
	}

	// Fallback to read-only GENERIC_READ if metadata-only open was denied.
	return windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ,
		shareMode,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
}

func populatePhysicalMapping(vol *LogicalVolume) {
	h, err := openVolumeReadOnly(vol.Letter)
	if err != nil {
		vol.MappingNote = fmt.Sprintf("open failed: %v", err)
		return
	}
	defer windows.CloseHandle(h)

	// 1. Primary: IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS (supports multi-disk volumes & provides byte offsets).
	extents, extErr := queryVolumeDiskExtents(h)
	if extErr == nil && len(extents) > 0 {
		vol.Extents = extents
		seen := make(map[uint32]bool)
		for _, ext := range extents {
			if !seen[ext.DiskNumber] {
				seen[ext.DiskNumber] = true
				vol.DiskNumbers = append(vol.DiskNumbers, ext.DiskNumber)
			}
		}
	}

	// 2. Supplement / fallback: IOCTL_STORAGE_GET_DEVICE_NUMBER.
	sdn, sdnErr := queryStorageDeviceNumber(h)
	if sdnErr == nil {
		vol.PartitionNumber = sdn.PartitionNumber
		if len(vol.DiskNumbers) == 0 {
			vol.DiskNumbers = []uint32{sdn.DeviceNumber}
		}
	}

	if len(vol.DiskNumbers) == 0 {
		if extErr != nil && sdnErr != nil {
			vol.MappingNote = fmt.Sprintf("extents=%v; devnum=%v", extErr, sdnErr)
		} else if extErr != nil {
			vol.MappingNote = extErr.Error()
		} else if sdnErr != nil {
			vol.MappingNote = sdnErr.Error()
		}
	}
}

func queryVolumeDiskExtents(h windows.Handle) ([]Extent, error) {
	buf := make([]byte, unsafe.Sizeof(volumeDiskExtentsRaw{}))
	var bytesReturned uint32

	err := windows.DeviceIoControl(
		h,
		ioctlVolumeGetVolumeDiskExtents,
		nil, 0,
		&buf[0], uint32(len(buf)),
		&bytesReturned,
		nil,
	)
	if err == windows.ERROR_MORE_DATA {
		vde := (*volumeDiskExtentsRaw)(unsafe.Pointer(&buf[0]))
		needed := unsafe.Offsetof(vde.Extents) + uintptr(vde.NumberOfDiskExtents)*unsafe.Sizeof(diskExtentRaw{})
		buf = make([]byte, needed)
		err = windows.DeviceIoControl(
			h,
			ioctlVolumeGetVolumeDiskExtents,
			nil, 0,
			&buf[0], uint32(len(buf)),
			&bytesReturned,
			nil,
		)
	}
	if err != nil {
		return nil, err
	}

	vde := (*volumeDiskExtentsRaw)(unsafe.Pointer(&buf[0]))
	if vde.NumberOfDiskExtents == 0 {
		return nil, nil
	}

	rawExtents := unsafe.Slice(&vde.Extents[0], vde.NumberOfDiskExtents)
	out := make([]Extent, len(rawExtents))
	for i, re := range rawExtents {
		out[i] = Extent{
			DiskNumber:     re.DiskNumber,
			StartingOffset: re.StartingOffset,
			ExtentLength:   re.ExtentLength,
		}
	}
	return out, nil
}

func queryStorageDeviceNumber(h windows.Handle) (storageDeviceNumber, error) {
	var sdn storageDeviceNumber
	var bytesReturned uint32

	err := windows.DeviceIoControl(
		h,
		ioctlStorageGetDeviceNumber,
		nil, 0,
		(*byte)(unsafe.Pointer(&sdn)), uint32(unsafe.Sizeof(sdn)),
		&bytesReturned,
		nil,
	)
	return sdn, err
}
