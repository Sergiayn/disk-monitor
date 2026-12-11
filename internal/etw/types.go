package etw

import (
	"encoding/binary"
	"time"
)

// Direction indicates whether a disk I/O operation was a read or a write.
type Direction uint8

const (
	DirectionRead Direction = iota + 1
	DirectionWrite
)

func (d Direction) String() string {
	switch d {
	case DirectionRead:
		return "READ"
	case DirectionWrite:
		return "WRITE"
	default:
		return "UNKNOWN"
	}
}

// DiskEvent represents a parsed kernel DiskIo read/write completion event.
type DiskEvent struct {
	Timestamp    time.Time
	Direction    Direction
	DiskNumber   uint32
	ByteOffset   int64
	TransferSize uint32
	IssuingTID   uint32
	HeaderPID    uint32
}

// Handlers receives parsed passive ETW telemetry events.
type Handlers struct {
	OnDisk    func(DiskEvent)
	OnThread  func(tid, pid uint32)
	OnProcess func(pid uint32, imageName string)
}

// ParseDiskIoTypeGroup1 parses raw ETW DiskIo_TypeGroup1 UserData bytes (V2/V3, 32-bit or 64-bit).
func ParseDiskIoTypeGroup1(data []byte, version uint8, ptrSize int) (diskNumber uint32, transferSize uint32, byteOffset int64, issuingTID uint32, ok bool) {
	if ptrSize != 4 && ptrSize != 8 {
		return 0, 0, 0, 0, false
	}
	// Minimum layout up to HighResResponseTime:
	// DiskNumber(4) + IrpFlags(4) + TransferSize(4) + Reserved(4) + ByteOffset(8) = 24 bytes
	// + FileObject(ptrSize) + Irp(ptrSize) + HighResResponseTime(8)
	minLen := 24 + 2*ptrSize + 8
	if len(data) < minLen {
		return 0, 0, 0, 0, false
	}

	diskNumber = binary.LittleEndian.Uint32(data[0:4])
	transferSize = binary.LittleEndian.Uint32(data[8:12])
	byteOffset = int64(binary.LittleEndian.Uint64(data[16:24]))

	// IssuingThreadId is present in EventVersion >= 3 (Windows 8+).
	tidOffset := minLen
	if version >= 3 && len(data) >= tidOffset+4 {
		issuingTID = binary.LittleEndian.Uint32(data[tidOffset : tidOffset+4])
	}

	return diskNumber, transferSize, byteOffset, issuingTID, true
}

// ParseThreadTypeGroup1 parses ProcessId and TThreadId from ETW Thread_TypeGroup1 UserData bytes.
func ParseThreadTypeGroup1(data []byte, version uint8) (pid uint32, tid uint32, ok bool) {
	if len(data) < 8 {
		return 0, 0, false
	}
	if version == 0 {
		// Legacy Win2000 order: TThreadId at +0, ProcessId at +4.
		tid = binary.LittleEndian.Uint32(data[0:4])
		pid = binary.LittleEndian.Uint32(data[4:8])
		return pid, tid, true
	}
	pid = binary.LittleEndian.Uint32(data[0:4])
	tid = binary.LittleEndian.Uint32(data[4:8])
	return pid, tid, true
}

// ParseProcessTypeGroup1 parses ProcessId and ANSI ImageFileName from ETW Process V3/V4 UserData bytes.
func ParseProcessTypeGroup1(data []byte, version uint8, ptrSize int) (pid uint32, imageName string, ok bool) {
	if ptrSize != 4 && ptrSize != 8 {
		return 0, "", false
	}
	if version < 3 {
		return 0, "", false
	}

	// UniqueProcessKey(ptrSize) + ProcessId(4) + ParentId(4) + SessionId(4) + ExitStatus(4) + DirectoryTableBase(ptrSize)
	pidOffset := ptrSize
	sidOffset := 2*ptrSize + 16
	if version >= 4 {
		// Process_V4 inserts 4-byte Flags before UserSID.
		sidOffset += 4
	}
	if len(data) < sidOffset+4 {
		return 0, "", false
	}

	pid = binary.LittleEndian.Uint32(data[pidOffset : pidOffset+4])

	var imgOffset int
	firstSidWord := binary.LittleEndian.Uint32(data[sidOffset : sidOffset+4])
	if firstSidWord == 0 {
		// Null WBEM SID occupies 4 zero bytes.
		imgOffset = sidOffset + 4
	} else {
		// Non-null WBEM SID = TOKEN_USER header (2*ptrSize) + SID (8 + 4*SubAuthorityCount).
		rawSid := sidOffset + 2*ptrSize
		if rawSid+2 > len(data) {
			return pid, "", false
		}
		subAuthCount := int(data[rawSid+1])
		sidLen := 8 + 4*subAuthCount
		imgOffset = rawSid + sidLen
	}

	if imgOffset >= len(data) {
		return pid, "", false
	}

	end := imgOffset
	for end < len(data) && data[end] != 0 {
		end++
	}
	if end == imgOffset {
		return pid, "", false
	}

	return pid, string(data[imgOffset:end]), true
}
