//go:build windows && amd64

package etw

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// SessionName is a dedicated ETW system logger name that does not conflict with NT Kernel Logger.
	SessionName = "DiskMonitorETW"

	wnodeFlagTracedGUID = 0x00020000

	eventTraceControlStop = 1

	eventTraceRealTimeMode     = 0x00000100
	eventTraceSystemLoggerMode = 0x02000000

	eventTraceFlagProcess = 0x00000001
	eventTraceFlagThread  = 0x00000002
	eventTraceFlagDiskIO  = 0x00000100

	processTraceModeRealTime    = 0x00000100
	processTraceModeEventRecord = 0x10000000

	eventHeaderFlag32BitHeader = 0x0020
	eventHeaderFlag64BitHeader = 0x0040

	invalidProcessTraceHandle = ^uint64(0)

	errAccessDenied        = syscall.Errno(5)
	errAlreadyExists       = syscall.Errno(183)
	errCancelled           = syscall.Errno(1223)
	errNoSystemResources   = syscall.Errno(1450)
	errWMIInstanceNotFound = syscall.Errno(4201)
	errCtxClosePending     = syscall.Errno(7007)

	opcodeThreadStart   = 1
	opcodeThreadDCStart = 3

	opcodeProcessStart   = 1
	opcodeProcessDCStart = 3

	opcodeDiskRead         = 10
	opcodeDiskWrite        = 11
	opcodeDiskOpticalRead  = 55
	opcodeDiskOpticalWrite = 56
)

var (
	advapi32         = windows.NewLazySystemDLL("advapi32.dll")
	procStartTraceW  = advapi32.NewProc("StartTraceW")
	procControlTrace = advapi32.NewProc("ControlTraceW")
	procOpenTraceW   = advapi32.NewProc("OpenTraceW")
	procProcessTrace = advapi32.NewProc("ProcessTrace")
	procCloseTrace   = advapi32.NewProc("CloseTrace")

	// Kernel ETW provider GUIDs (NT Kernel Logger / SystemTraceProvider).
	diskIoGuid  = windows.GUID{Data1: 0x3d6fa8d4, Data2: 0xfe05, Data3: 0x11d0, Data4: [8]byte{0x9d, 0xda, 0x00, 0xc0, 0x4f, 0xd7, 0xba, 0x7c}}
	threadGuid  = windows.GUID{Data1: 0x3d6fa8d1, Data2: 0xfe05, Data3: 0x11d0, Data4: [8]byte{0x9d, 0xda, 0x00, 0xc0, 0x4f, 0xd7, 0xba, 0x7c}}
	processGuid = windows.GUID{Data1: 0x3d6fa8d0, Data2: 0xfe05, Data3: 0x11d0, Data4: [8]byte{0x9d, 0xda, 0x00, 0xc0, 0x4f, 0xd7, 0xba, 0x7c}}
)

// Windows ETW structures for windows/amd64 (MSVC /Zp8 alignment).
type wnodeHeader struct {
	BufferSize        uint32
	ProviderId        uint32
	HistoricalContext uint64
	TimeStamp         int64
	Guid              windows.GUID
	ClientContext     uint32
	Flags             uint32
}

type eventTraceProperties struct {
	Wnode               wnodeHeader
	BufferSize          uint32
	MinimumBuffers      uint32
	MaximumBuffers      uint32
	MaximumFileSize     uint32
	LogFileMode         uint32
	FlushTimer          uint32
	EnableFlags         uint32
	AgeLimit            int32
	NumberOfBuffers     uint32
	FreeBuffers         uint32
	EventsLost          uint32
	BuffersWritten      uint32
	LogBuffersLost      uint32
	RealTimeBuffersLost uint32
	LoggerThreadId      windows.Handle
	LogFileNameOffset   uint32
	LoggerNameOffset    uint32
}

type sessionProperties struct {
	eventTraceProperties
	LoggerName  [256]uint16
	LogFileName [256]uint16
}

type eventTraceHeader struct {
	Size           uint16
	FieldTypeFlags uint16
	Version        uint32
	ThreadId       uint32
	ProcessId      uint32
	TimeStamp      int64
	Guid           windows.GUID
	ProcessorTime  uint64
}

type etwBufferContext struct {
	ProcessorIndex uint16
	LoggerId       uint16
}

type eventTrace struct {
	Header           eventTraceHeader
	InstanceId       uint32
	ParentInstanceId uint32
	ParentGuid       windows.GUID
	MofData          uintptr
	MofLength        uint32
	BufferContext    etwBufferContext
}

type traceLogfileHeader struct {
	BufferSize         uint32
	Version            uint32
	ProviderVersion    uint32
	NumberOfProcessors uint32
	EndTime            int64
	TimerResolution    uint32
	MaximumFileSize    uint32
	LogFileMode        uint32
	BuffersWritten     uint32
	LogInstanceGuid    windows.GUID
	LoggerName         *uint16
	LogFileName        *uint16
	TimeZone           windows.Timezoneinformation
	BootTime           int64
	PerfFreq           int64
	StartTime          int64
	ReservedFlags      uint32
	BuffersLost        uint32
}

type eventTraceLogfile struct {
	LogFileName      *uint16
	LoggerName       *uint16
	CurrentTime      int64
	BuffersRead      uint32
	ProcessTraceMode uint32
	CurrentEvent     eventTrace
	LogfileHeader    traceLogfileHeader
	BufferCallback   uintptr
	BufferSize       uint32
	Filled           uint32
	EventsLost       uint32
	EventCallback    uintptr
	IsKernelTrace    uint32
	Context          uintptr
}

type eventDescriptor struct {
	Id      uint16
	Version uint8
	Channel uint8
	Level   uint8
	Opcode  uint8
	Task    uint16
	Keyword uint64
}

type eventHeader struct {
	Size            uint16
	HeaderType      uint16
	Flags           uint16
	EventProperty   uint16
	ThreadId        uint32
	ProcessId       uint32
	TimeStamp       int64
	ProviderId      windows.GUID
	EventDescriptor eventDescriptor
	ProcessorTime   uint64
	ActivityId      windows.GUID
}

type eventHeaderExtendedDataItem struct {
	Reserved1 uint16
	ExtType   uint16
	Linkage   uint16
	DataSize  uint16
	DataPtr   uint64
}

type eventRecord struct {
	EventHeader       eventHeader
	BufferContext     etwBufferContext
	ExtendedDataCount uint16
	UserDataLength    uint16
	ExtendedData      *eventHeaderExtendedDataItem
	UserData          *byte
	UserContext       uintptr
}

// Compile-time layout assertions matching Windows SDK x64 headers.
var (
	_ [48 - unsafe.Sizeof(wnodeHeader{})]byte
	_ [unsafe.Sizeof(wnodeHeader{}) - 48]byte
	_ [120 - unsafe.Sizeof(eventTraceProperties{})]byte
	_ [unsafe.Sizeof(eventTraceProperties{}) - 120]byte
	_ [48 - unsafe.Sizeof(eventTraceHeader{})]byte
	_ [unsafe.Sizeof(eventTraceHeader{}) - 48]byte
	_ [88 - unsafe.Sizeof(eventTrace{})]byte
	_ [unsafe.Sizeof(eventTrace{}) - 88]byte
	_ [280 - unsafe.Sizeof(traceLogfileHeader{})]byte
	_ [unsafe.Sizeof(traceLogfileHeader{}) - 280]byte
	_ [448 - unsafe.Sizeof(eventTraceLogfile{})]byte
	_ [unsafe.Sizeof(eventTraceLogfile{}) - 448]byte
	_ [80 - unsafe.Sizeof(eventHeader{})]byte
	_ [unsafe.Sizeof(eventHeader{}) - 80]byte
	_ [112 - unsafe.Sizeof(eventRecord{})]byte
	_ [unsafe.Sizeof(eventRecord{}) - 112]byte
)

var (
	activeSessions sync.Map // map[uintptr]*Session
	nextSessionID  atomic.Uintptr

	sharedEventCallback  = syscall.NewCallback(etwEventRecordCallback)
	sharedBufferCallback = syscall.NewCallback(etwBufferCallback)
)

// Session manages a real-time read-only Windows ETW system logger session.
type Session struct {
	id            uintptr
	name          string
	nameUTF16     []uint16
	sessionHandle uint64
	traceHandle   uint64
	logfile       *eventTraceLogfile

	handlers Handlers
	diskCh   chan DiskEvent
	dropped  atomic.Uint64
	stopping atomic.Bool

	processDone chan error
	workerDone  chan struct{}
	stopOnce    sync.Once
}

// Start creates and opens a dedicated real-time ETW system logger session for DiskIo events.
func Start(handlers Handlers) (*Session, error) {
	nameUTF16, err := windows.UTF16FromString(SessionName)
	if err != nil {
		return nil, fmt.Errorf("encode session name: %w", err)
	}

	// Best-effort cleanup of any orphaned session with the same name from an abrupt exit.
	stopSessionByName(nameUTF16)

	props, err := buildStartProperties()
	if err != nil {
		return nil, err
	}

	var sessionHandle uint64
	r1, _, _ := procStartTraceW.Call(
		uintptr(unsafe.Pointer(&sessionHandle)),
		uintptr(unsafe.Pointer(&nameUTF16[0])),
		uintptr(unsafe.Pointer(props)),
	)
	if r1 != 0 {
		return nil, formatStartError(syscall.Errno(r1))
	}

	s := &Session{
		id:            nextSessionID.Add(1),
		name:          SessionName,
		nameUTF16:     nameUTF16,
		sessionHandle: sessionHandle,
		traceHandle:   invalidProcessTraceHandle,
		handlers:      handlers,
		diskCh:        make(chan DiskEvent, 16384),
		processDone:   make(chan error, 1),
		workerDone:    make(chan struct{}),
	}

	activeSessions.Store(s.id, s)

	s.logfile = &eventTraceLogfile{
		LoggerName:       &s.nameUTF16[0],
		ProcessTraceMode: processTraceModeRealTime | processTraceModeEventRecord,
		BufferCallback:   sharedBufferCallback,
		EventCallback:    sharedEventCallback,
		Context:          s.id,
	}

	traceHandle, _, lastErr := procOpenTraceW.Call(uintptr(unsafe.Pointer(s.logfile)))
	if uint64(traceHandle) == invalidProcessTraceHandle {
		activeSessions.Delete(s.id)
		stopSessionByHandle(sessionHandle, nameUTF16)
		return nil, fmt.Errorf("OpenTraceW failed: %w", lastErr)
	}
	s.traceHandle = uint64(traceHandle)

	// Start async worker to process DiskIo events without blocking the ETW callback thread.
	go s.runWorker()

	// Start ProcessTrace on a dedicated OS thread.
	go s.runProcessTrace()

	return s, nil
}

// DroppedEvents returns the number of DiskIo events dropped due to channel saturation.
func (s *Session) DroppedEvents() uint64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

// Stop cleanly shuts down the ETW session, stops ProcessTrace, and drains queued events.
func (s *Session) Stop() error {
	if s == nil {
		return nil
	}

	var stopErr error
	s.stopOnce.Do(func() {
		s.stopping.Store(true)

		// Stop kernel session first so ETW flushes remaining buffers and releases the system logger slot.
		if err := stopSessionByHandle(s.sessionHandle, s.nameUTF16); err != nil {
			stopErr = err
		}

		// CloseTrace unblocks ProcessTrace promptly (ERROR_CTX_CLOSE_PENDING is expected while running).
		if s.traceHandle != invalidProcessTraceHandle {
			r1, _, _ := procCloseTrace.Call(uintptr(s.traceHandle))
			if r1 != 0 && syscall.Errno(r1) != errCtxClosePending {
				if stopErr == nil {
					stopErr = fmt.Errorf("CloseTrace failed: %w", syscall.Errno(r1))
				}
			}
		}

		// Wait for ProcessTrace goroutine to exit before closing the channel and unregistering.
		select {
		case procErr := <-s.processDone:
			if procErr != nil && stopErr == nil {
				stopErr = procErr
			}
		case <-time.After(5 * time.Second):
			if stopErr == nil {
				stopErr = errors.New("timed out waiting for ETW ProcessTrace to exit")
			}
		}

		activeSessions.Delete(s.id)
		close(s.diskCh)
		<-s.workerDone
	})

	return stopErr
}

func (s *Session) runWorker() {
	defer close(s.workerDone)
	for ev := range s.diskCh {
		if s.handlers.OnDisk != nil {
			s.handlers.OnDisk(ev)
		}
	}
}

func (s *Session) runProcessTrace() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	handles := [1]uint64{s.traceHandle}
	r1, _, _ := procProcessTrace.Call(
		uintptr(unsafe.Pointer(&handles[0])),
		1,
		0,
		0,
	)
	if r1 != 0 {
		errno := syscall.Errno(r1)
		if errno != errCancelled {
			s.processDone <- fmt.Errorf("ProcessTrace exited with error: %w", errno)
			return
		}
	}
	s.processDone <- nil
}

func etwBufferCallback(logfile *eventTraceLogfile) uintptr {
	if logfile == nil {
		return 0
	}
	raw, ok := activeSessions.Load(logfile.Context)
	if !ok {
		return 0
	}
	s := raw.(*Session)
	if s.stopping.Load() {
		return 0 // Return FALSE to ask ProcessTrace to exit cleanly.
	}
	return 1 // Return TRUE to continue processing buffers.
}

func etwEventRecordCallback(rec *eventRecord) uintptr {
	if rec == nil {
		return 0
	}
	raw, ok := activeSessions.Load(rec.UserContext)
	if !ok {
		return 0
	}
	s := raw.(*Session)
	if s.stopping.Load() {
		return 0
	}
	s.handleRecord(rec)
	return 0
}

func (s *Session) handleRecord(rec *eventRecord) {
	if rec.UserData == nil || rec.UserDataLength == 0 {
		return
	}

	hdr := &rec.EventHeader
	ptrSize := 8
	if hdr.Flags&eventHeaderFlag32BitHeader != 0 {
		ptrSize = 4
	} else if hdr.Flags&eventHeaderFlag64BitHeader != 0 {
		ptrSize = 8
	}

	// View UserData safely; slice is never retained past this callback.
	data := unsafe.Slice(rec.UserData, rec.UserDataLength)
	opcode := hdr.EventDescriptor.Opcode
	version := hdr.EventDescriptor.Version

	switch hdr.ProviderId {
	case diskIoGuid:
		var dir Direction
		switch opcode {
		case opcodeDiskRead, opcodeDiskOpticalRead:
			dir = DirectionRead
		case opcodeDiskWrite, opcodeDiskOpticalWrite:
			dir = DirectionWrite
		default:
			return
		}

		diskNum, transferSize, byteOffset, issuingTID, ok := ParseDiskIoTypeGroup1(data, version, ptrSize)
		if !ok {
			return
		}

		ev := DiskEvent{
			Timestamp:    filetimeToTime(hdr.TimeStamp),
			Direction:    dir,
			DiskNumber:   diskNum,
			ByteOffset:   byteOffset,
			TransferSize: transferSize,
			IssuingTID:   issuingTID,
			HeaderPID:    hdr.ProcessId,
		}
		select {
		case s.diskCh <- ev:
		default:
			s.dropped.Add(1)
		}

	case threadGuid:
		if opcode != opcodeThreadStart && opcode != opcodeThreadDCStart {
			return
		}
		if s.handlers.OnThread == nil {
			return
		}
		if pid, tid, ok := ParseThreadTypeGroup1(data, version); ok {
			s.handlers.OnThread(tid, pid)
		}

	case processGuid:
		if opcode != opcodeProcessStart && opcode != opcodeProcessDCStart {
			return
		}
		if s.handlers.OnProcess == nil {
			return
		}
		if pid, name, ok := ParseProcessTypeGroup1(data, version, ptrSize); ok && name != "" {
			s.handlers.OnProcess(pid, name)
		}
	}
}

func buildStartProperties() (*sessionProperties, error) {
	guid, err := randomGUID()
	if err != nil {
		return nil, fmt.Errorf("generate session GUID: %w", err)
	}

	props := &sessionProperties{}
	props.Wnode.BufferSize = uint32(unsafe.Sizeof(*props))
	props.Wnode.Flags = wnodeFlagTracedGUID
	props.Wnode.ClientContext = 1 // QPC high-resolution timer
	props.Wnode.Guid = guid

	props.BufferSize = 64 // 64 KB buffers
	props.MinimumBuffers = 4
	props.MaximumBuffers = 32
	props.FlushTimer = 1 // Flush real-time buffers every 1 second

	props.LogFileMode = eventTraceRealTimeMode | eventTraceSystemLoggerMode
	props.EnableFlags = eventTraceFlagDiskIO | eventTraceFlagProcess | eventTraceFlagThread
	props.LoggerNameOffset = uint32(unsafe.Offsetof(props.LoggerName))
	props.LogFileNameOffset = 0 // Real-time only, no .etl file written

	return props, nil
}

func stopSessionByName(nameUTF16 []uint16) {
	props := &sessionProperties{}
	props.Wnode.BufferSize = uint32(unsafe.Sizeof(*props))
	props.LoggerNameOffset = uint32(unsafe.Offsetof(props.LoggerName))
	props.LogFileNameOffset = uint32(unsafe.Offsetof(props.LogFileName))

	_, _, _ = procControlTrace.Call(
		0,
		uintptr(unsafe.Pointer(&nameUTF16[0])),
		uintptr(unsafe.Pointer(props)),
		eventTraceControlStop,
	)
}

func stopSessionByHandle(handle uint64, nameUTF16 []uint16) error {
	props := &sessionProperties{}
	props.Wnode.BufferSize = uint32(unsafe.Sizeof(*props))
	props.LoggerNameOffset = uint32(unsafe.Offsetof(props.LoggerName))
	props.LogFileNameOffset = uint32(unsafe.Offsetof(props.LogFileName))

	r1, _, _ := procControlTrace.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&nameUTF16[0])),
		uintptr(unsafe.Pointer(props)),
		eventTraceControlStop,
	)
	if r1 != 0 && syscall.Errno(r1) != errWMIInstanceNotFound {
		return fmt.Errorf("ControlTraceW(STOP) failed: %w", syscall.Errno(r1))
	}
	return nil
}

func randomGUID() (windows.GUID, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return windows.GUID{}, err
	}
	// RFC 4122 version 4 UUID bits.
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	var g windows.GUID
	g.Data1 = binary.LittleEndian.Uint32(b[0:4])
	g.Data2 = binary.LittleEndian.Uint16(b[4:6])
	g.Data3 = binary.LittleEndian.Uint16(b[6:8])
	copy(g.Data4[:], b[8:16])
	return g, nil
}

func formatStartError(errno syscall.Errno) error {
	switch errno {
	case errAccessDenied:
		return fmt.Errorf("access denied starting ETW session %q (code %d): run PowerShell/Terminal as Administrator (or add your account to the 'Performance Log Users' group)", SessionName, errno)
	case errNoSystemResources:
		return fmt.Errorf("insufficient system logger slots for ETW session %q (code %d): Windows allows up to 8 concurrent system loggers; inspect active sessions with 'Get-EtwTraceSession'", SessionName, errno)
	case errAlreadyExists:
		return fmt.Errorf("ETW session %q already exists (code %d)", SessionName, errno)
	default:
		return fmt.Errorf("StartTraceW(%q) failed: %w (code %d)", SessionName, errno, errno)
	}
}

// filetimeToTime converts a Windows FILETIME (100ns ticks since 1601-01-01 UTC) to time.Time.
func filetimeToTime(ft int64) time.Time {
	const epochDiff = 116444736000000000 // 100ns ticks between 1601-01-01 and 1970-01-01
	if ft <= epochDiff {
		return time.Now()
	}
	nsec := (ft - epochDiff) * 100
	return time.Unix(0, nsec)
}
