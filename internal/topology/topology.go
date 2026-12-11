package topology

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Extent represents a contiguous byte range on a physical disk belonging to a logical volume.
type Extent struct {
	DiskNumber     uint32
	StartingOffset int64
	ExtentLength   int64
}

// LogicalVolume describes a Windows logical drive and its physical disk mapping.
type LogicalVolume struct {
	Letter          string // Normalized form, e.g. "C:"
	Root            string // Root path, e.g. "C:\"
	DriveType       string
	FileSystem      string
	Label           string
	DiskNumbers     []uint32
	PartitionNumber uint32
	Extents         []Extent
	MappingNote     string
}

// PhysicalDisk groups logical volumes backed by the same physical disk number.
type PhysicalDisk struct {
	Number  uint32
	Name    string // e.g. "PhysicalDrive0"
	Volumes []LogicalVolume
}

// Topology holds the discovered mapping between physical disks and logical volumes.
type Topology struct {
	PhysicalDisks   []PhysicalDisk
	UnmappedVolumes []LogicalVolume

	diskExtents map[uint32][]volumeExtent
	diskSingle  map[uint32]string
	allVolumes  map[string]LogicalVolume
	allDisks    map[uint32]PhysicalDisk
}

type volumeExtent struct {
	letter         string
	startingOffset int64
	endOffset      int64
}

// PhysicalDiskName formats a physical disk number in standard Windows naming.
func PhysicalDiskName(diskNumber uint32) string {
	return fmt.Sprintf("PhysicalDrive%d", diskNumber)
}

// NormalizeVolumeLetter normalizes inputs like "c", "C:", "c:\\" to "C:".
func NormalizeVolumeLetter(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, `\/`)
	s = strings.TrimSuffix(s, ":")
	s = strings.ToUpper(s)
	if len(s) != 1 || s[0] < 'A' || s[0] > 'Z' {
		return "", fmt.Errorf("invalid logical volume %q (expected drive letter like C:)", raw)
	}
	return s + ":", nil
}

// ParsePhysicalDiskNumber parses "0", "PhysicalDrive0", or "\\.\PhysicalDrive0".
func ParsePhysicalDiskNumber(raw string) (uint32, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("empty physical disk specification")
	}
	lower := strings.ToLower(s)
	lower = strings.TrimPrefix(lower, `\\.\`)
	lower = strings.TrimPrefix(lower, `\\?\`)
	lower = strings.TrimPrefix(lower, "physicaldrive")

	n, err := strconv.ParseUint(lower, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid physical disk %q (expected e.g. PhysicalDrive0 or 0)", raw)
	}
	return uint32(n), nil
}

// BuildTopology builds an indexed Topology from discovered logical volumes.
func BuildTopology(volumes []LogicalVolume) *Topology {
	t := &Topology{
		diskExtents: make(map[uint32][]volumeExtent),
		diskSingle:  make(map[uint32]string),
		allVolumes:  make(map[string]LogicalVolume),
		allDisks:    make(map[uint32]PhysicalDisk),
	}

	diskMap := make(map[uint32][]LogicalVolume)

	for _, vol := range volumes {
		t.allVolumes[vol.Letter] = vol
		if len(vol.DiskNumbers) == 0 {
			t.UnmappedVolumes = append(t.UnmappedVolumes, vol)
			continue
		}

		seenDisk := make(map[uint32]bool)
		for _, dn := range vol.DiskNumbers {
			if seenDisk[dn] {
				continue
			}
			seenDisk[dn] = true
			diskMap[dn] = append(diskMap[dn], vol)
		}

		for _, ext := range vol.Extents {
			if ext.ExtentLength <= 0 {
				continue
			}
			t.diskExtents[ext.DiskNumber] = append(t.diskExtents[ext.DiskNumber], volumeExtent{
				letter:         vol.Letter,
				startingOffset: ext.StartingOffset,
				endOffset:      ext.StartingOffset + ext.ExtentLength,
			})
		}
	}

	diskNums := make([]uint32, 0, len(diskMap))
	for dn := range diskMap {
		diskNums = append(diskNums, dn)
	}
	sort.Slice(diskNums, func(i, j int) bool { return diskNums[i] < diskNums[j] })

	for _, dn := range diskNums {
		vols := diskMap[dn]
		sort.Slice(vols, func(i, j int) bool { return vols[i].Letter < vols[j].Letter })

		pd := PhysicalDisk{
			Number:  dn,
			Name:    PhysicalDiskName(dn),
			Volumes: vols,
		}
		t.PhysicalDisks = append(t.PhysicalDisks, pd)
		t.allDisks[dn] = pd

		if len(t.diskExtents[dn]) > 0 {
			sort.Slice(t.diskExtents[dn], func(i, j int) bool {
				return t.diskExtents[dn][i].startingOffset < t.diskExtents[dn][j].startingOffset
			})
		} else if len(vols) == 1 {
			// Fallback when only IOCTL_STORAGE_GET_DEVICE_NUMBER succeeded without extent offsets.
			t.diskSingle[dn] = vols[0].Letter
		}
	}

	sort.Slice(t.UnmappedVolumes, func(i, j int) bool {
		return t.UnmappedVolumes[i].Letter < t.UnmappedVolumes[j].Letter
	})

	return t
}

// ResolveVolume maps a (PhysicalDiskNumber, ByteOffset) pair from an ETW DiskIo event
// to a logical volume letter (e.g. "C:"), or "<unmapped>" for unmounted/system partitions.
func (t *Topology) ResolveVolume(diskNumber uint32, byteOffset int64) string {
	if t == nil {
		return "<unmapped>"
	}
	if extents := t.diskExtents[diskNumber]; len(extents) > 0 && byteOffset >= 0 {
		for _, ext := range extents {
			if byteOffset >= ext.startingOffset && byteOffset < ext.endOffset {
				return ext.letter
			}
		}
		return "<unmapped>"
	}
	if single, ok := t.diskSingle[diskNumber]; ok {
		return single
	}
	return "<unmapped>"
}

// HasDisk reports whether the given physical disk number was found in the topology.
func (t *Topology) HasDisk(diskNumber uint32) bool {
	if t == nil {
		return false
	}
	_, ok := t.allDisks[diskNumber]
	return ok
}

// VolumeBelongsToDisk reports whether logical volume letter resides on diskNumber.
func (t *Topology) VolumeBelongsToDisk(letter string, diskNumber uint32) bool {
	if t == nil {
		return false
	}
	vol, ok := t.allVolumes[letter]
	if !ok {
		return false
	}
	for _, dn := range vol.DiskNumbers {
		if dn == diskNumber {
			return true
		}
	}
	return false
}

// Filter defines optional physical-disk and logical-volume monitoring filters.
type Filter struct {
	HasDisk    bool
	DiskNumber uint32
	Volumes    map[string]bool
	VolumeList []string
}

// NewFilter parses and validates CLI filter options against the discovered topology.
func NewFilter(diskSpec string, volumesSpec string, topo *Topology) (*Filter, error) {
	f := &Filter{
		Volumes: make(map[string]bool),
	}

	if strings.TrimSpace(diskSpec) != "" {
		dn, err := ParsePhysicalDiskNumber(diskSpec)
		if err != nil {
			return nil, err
		}
		if topo != nil && !topo.HasDisk(dn) {
			return nil, fmt.Errorf("physical disk %s not found in current topology", PhysicalDiskName(dn))
		}
		f.HasDisk = true
		f.DiskNumber = dn
	}

	if strings.TrimSpace(volumesSpec) != "" {
		parts := strings.Split(volumesSpec, ",")
		for _, raw := range parts {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			letter, err := NormalizeVolumeLetter(raw)
			if err != nil {
				return nil, err
			}
			if topo != nil {
				if _, exists := topo.allVolumes[letter]; !exists {
					return nil, fmt.Errorf("logical volume %s not found on this host", letter)
				}
				if f.HasDisk && !topo.VolumeBelongsToDisk(letter, f.DiskNumber) {
					return nil, fmt.Errorf("logical volume %s does not belong to %s", letter, PhysicalDiskName(f.DiskNumber))
				}
			}
			if !f.Volumes[letter] {
				f.Volumes[letter] = true
				f.VolumeList = append(f.VolumeList, letter)
			}
		}
		sort.Strings(f.VolumeList)
	}

	return f, nil
}

// Matches reports whether a disk event on (diskNumber, volume) passes the filter.
func (f *Filter) Matches(diskNumber uint32, volume string) bool {
	if f == nil {
		return true
	}
	if f.HasDisk && diskNumber != f.DiskNumber {
		return false
	}
	if len(f.Volumes) > 0 && !f.Volumes[volume] {
		return false
	}
	return true
}

// Description returns a human-readable summary of the active filter.
func (f *Filter) Description() string {
	if f == nil || (!f.HasDisk && len(f.VolumeList) == 0) {
		return "all physical disks and logical volumes"
	}
	var parts []string
	if f.HasDisk {
		parts = append(parts, PhysicalDiskName(f.DiskNumber))
	}
	if len(f.VolumeList) > 0 {
		parts = append(parts, "volumes ["+strings.Join(f.VolumeList, ", ")+"]")
	}
	return strings.Join(parts, ", ")
}
