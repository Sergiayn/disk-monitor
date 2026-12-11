package etw

import (
	"encoding/binary"
	"testing"
)

func TestParseDiskIoTypeGroup1(t *testing.T) {
	// 64-bit V3 payload (52 bytes)
	buf := make([]byte, 52)
	binary.LittleEndian.PutUint32(buf[0:4], 1)              // DiskNumber
	binary.LittleEndian.PutUint32(buf[8:12], 65536)         // TransferSize
	binary.LittleEndian.PutUint64(buf[16:24], 1048576*100)  // ByteOffset
	binary.LittleEndian.PutUint32(buf[48:52], 4321)         // IssuingThreadId

	disk, size, offset, tid, ok := ParseDiskIoTypeGroup1(buf, 3, 8)
	if !ok {
		t.Fatalf("expected parse success for 64-bit V3")
	}
	if disk != 1 || size != 65536 || offset != 104857600 || tid != 4321 {
		t.Fatalf("unexpected values: disk=%d size=%d offset=%d tid=%d", disk, size, offset, tid)
	}

	// V2 payload (48 bytes, no IssuingThreadId)
	disk, size, offset, tid, ok = ParseDiskIoTypeGroup1(buf[:48], 2, 8)
	if !ok || disk != 1 || size != 65536 || offset != 104857600 || tid != 0 {
		t.Fatalf("unexpected V2 values: ok=%v disk=%d size=%d offset=%d tid=%d", ok, disk, size, offset, tid)
	}

	// Truncated buffer should fail cleanly
	if _, _, _, _, ok := ParseDiskIoTypeGroup1(buf[:20], 3, 8); ok {
		t.Fatalf("expected truncated buffer to fail")
	}
}

func TestParseThreadTypeGroup1(t *testing.T) {
	buf := make([]byte, 16)
	binary.LittleEndian.PutUint32(buf[0:4], 1234)
	binary.LittleEndian.PutUint32(buf[4:8], 5678)

	pid, tid, ok := ParseThreadTypeGroup1(buf, 3)
	if !ok || pid != 1234 || tid != 5678 {
		t.Fatalf("unexpected V3 thread parse: ok=%v pid=%d tid=%d", ok, pid, tid)
	}

	pid, tid, ok = ParseThreadTypeGroup1(buf, 0)
	if !ok || pid != 5678 || tid != 1234 {
		t.Fatalf("unexpected V0 thread parse: ok=%v pid=%d tid=%d", ok, pid, tid)
	}
}

func TestParseProcessTypeGroup1(t *testing.T) {
	// V4, 64-bit, null SID (4 bytes at offset 36), ImageFileName at offset 40
	v4Null := make([]byte, 64)
	binary.LittleEndian.PutUint32(v4Null[8:12], 999)
	copy(v4Null[40:], "notepad.exe\x00")

	pid, name, ok := ParseProcessTypeGroup1(v4Null, 4, 8)
	if !ok || pid != 999 || name != "notepad.exe" {
		t.Fatalf("unexpected V4 null-SID parse: ok=%v pid=%d name=%q", ok, pid, name)
	}

	// V4, 64-bit, non-null WBEM SID:
	// sidOffset=36, TOKEN_USER=16 bytes -> rawSid=52
	// SID: Revision=1, SubAuthorityCount=2 -> sidLen = 8 + 4*2 = 16 -> imgOffset=68
	v4Sid := make([]byte, 96)
	binary.LittleEndian.PutUint32(v4Sid[8:12], 2048)
	binary.LittleEndian.PutUint32(v4Sid[36:40], 1) // non-zero SID marker
	v4Sid[52] = 1                                  // Revision
	v4Sid[53] = 2                                  // SubAuthorityCount
	copy(v4Sid[68:], "chrome.exe\x00")

	pid, name, ok = ParseProcessTypeGroup1(v4Sid, 4, 8)
	if !ok || pid != 2048 || name != "chrome.exe" {
		t.Fatalf("unexpected V4 WBEM-SID parse: ok=%v pid=%d name=%q", ok, pid, name)
	}
}
