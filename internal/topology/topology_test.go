package topology

import "testing"

func TestTopologyResolveAndFilter(t *testing.T) {
	topo := BuildTopology([]LogicalVolume{
		{
			Letter:      "C:",
			Root:        `C:\`,
			DriveType:   "Fixed",
			FileSystem:  "NTFS",
			DiskNumbers: []uint32{0},
			Extents: []Extent{
				{DiskNumber: 0, StartingOffset: 1000, ExtentLength: 5000},
			},
		},
		{
			Letter:      "D:",
			Root:        `D:\`,
			DriveType:   "Fixed",
			FileSystem:  "NTFS",
			DiskNumbers: []uint32{0},
			Extents: []Extent{
				{DiskNumber: 0, StartingOffset: 6000, ExtentLength: 4000},
			},
		},
		{
			Letter:      "E:",
			Root:        `E:\`,
			DriveType:   "Fixed",
			FileSystem:  "exFAT",
			DiskNumbers: []uint32{1},
			// Simulate fallback when only IOCTL_STORAGE_GET_DEVICE_NUMBER succeeded.
		},
		{
			Letter:      "Z:",
			Root:        `Z:\`,
			DriveType:   "Network",
			MappingNote: "network drive",
		},
	})

	if len(topo.PhysicalDisks) != 2 {
		t.Fatalf("expected 2 physical disks, got %d", len(topo.PhysicalDisks))
	}
	if len(topo.UnmappedVolumes) != 1 || topo.UnmappedVolumes[0].Letter != "Z:" {
		t.Fatalf("expected 1 unmapped volume Z:, got %+v", topo.UnmappedVolumes)
	}

	if got := topo.ResolveVolume(0, 1500); got != "C:" {
		t.Fatalf("expected C: for offset 1500 on disk 0, got %s", got)
	}
	if got := topo.ResolveVolume(0, 6000); got != "D:" {
		t.Fatalf("expected D: for offset 6000 on disk 0, got %s", got)
	}
	if got := topo.ResolveVolume(0, 500); got != "<unmapped>" {
		t.Fatalf("expected <unmapped> for offset 500 on disk 0, got %s", got)
	}
	if got := topo.ResolveVolume(1, 123456); got != "E:" {
		t.Fatalf("expected E: via single-volume fallback on disk 1, got %s", got)
	}

	f, err := NewFilter("PhysicalDrive0", "d,C:", topo)
	if err != nil {
		t.Fatalf("unexpected filter error: %v", err)
	}
	if !f.Matches(0, "C:") || !f.Matches(0, "D:") {
		t.Fatalf("expected C: and D: on disk 0 to match")
	}
	if f.Matches(0, "<unmapped>") || f.Matches(1, "E:") {
		t.Fatalf("expected unmapped/other disk not to match")
	}

	if _, err := NewFilter("PhysicalDrive0", "E:", topo); err == nil {
		t.Fatalf("expected error when volume E: is not on PhysicalDrive0")
	}
}
