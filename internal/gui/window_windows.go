//go:build windows && amd64

package gui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/monitor"
	"disk-monitor/internal/procinfo"
	"disk-monitor/internal/storage"
	"disk-monitor/internal/topology"
	"disk-monitor/internal/uac"
)

const (
	// Window styles
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsClipSiblings     = 0x04000000
	wsTabStop          = 0x00010000
	wsVScroll          = 0x00200000
	wsHScroll          = 0x00100000
	wsBorder           = 0x00800000

	wsExClientEdge = 0x00000200

	// Button / Edit / ComboBox / Static styles
	bsPushButton    = 0x00000000
	bsDefPushButton = 0x00000001
	bsGroupBox      = 0x00000007

	esAutoHScroll = 0x0080
	esAutoVScroll = 0x0040
	esMultiline   = 0x0004
	esReadOnly    = 0x0800

	cbsDropDownList = 0x0003
	ssLeft          = 0x0000
	ssRight         = 0x0002

	// ListView styles & extended styles
	lvsReport        = 0x0001
	lvsSingleSel     = 0x0004
	lvsShowSelAlways = 0x0008

	lvsExGridLines    = 0x0001
	lvsExFullRowSel   = 0x0020
	lvsExDoubleBuffer = 0x00010000

	// Messages
	wmCreate        = 0x0001
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmSetRedraw     = 0x000B
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmGetMinMaxInfo = 0x0024
	wmSetFont       = 0x0030
	wmNotify        = 0x004E
	wmKeyDown       = 0x0100
	wmCommand       = 0x0111
	wmTimer         = 0x0113
	wmMouseMove     = 0x0200
	wmLButtonDown   = 0x0201
	wmMouseLeave    = 0x02A3

	// Edit & ComboBox messages / notifications
	emLineScroll        = 0x00B6
	emGetFirstVisibleLn = 0x00CE
	emSetLimitText      = 0x00C5
	enChange            = 0x0300

	cbAddString    = 0x0143
	cbGetCurSel    = 0x0147
	cbResetContent = 0x014B
	cbSetCurSel    = 0x014E
	cbnSelChange   = 1
	bnClicked      = 0

	// ListView messages, masks & notifications
	lvmDeleteAllItems         = 0x1009
	lvmEnsureVisible          = 0x1013
	lvmGetTopIndex            = 0x1027
	lvmSetExtendedListViewSty = 0x1036
	lvmInsertItemW            = 0x104D
	lvmInsertColumnW          = 0x1061
	lvmSetItemTextW           = 0x1074

	lvcfFmt     = 0x0001
	lvcfWidth   = 0x0002
	lvcfText    = 0x0004
	lvcfSubItem = 0x0008
	lvcfmtLeft  = 0x0000
	lvcfmtRight = 0x0001
	lvifText    = 0x0001

	lvnColumnClick = ^uint32(108 - 1) // (uint32)(-108)

	// Drawing, Z-order, mouse tracking, virtual keys
	hwndBottom    = 1
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010

	dtCenter     = 0x00000001
	dtVCenter    = 0x00000004
	dtSingleLine = 0x00000020
	dtNoPrefix   = 0x00000800
	bkTransparent = 1
	srcCopy      = 0x00CC0020
	tmeLeave     = 0x00000002
	vkLeft       = 0x25
	vkRight      = 0x27

	// Colors, cursors, fonts, icons, show states, message boxes
	colorBtnFace      = 15
	idcArrow          = 32512
	idcHand           = 32649
	fwNormal          = 400
	fwSemiBold        = 600
	defaultCharset    = 1
	outDefaultPrecis  = 0
	clipDefaultPrecis = 0
	cleartypeQuality  = 5
	defaultPitch      = 0
	fixedPitch        = 1
	ffDontCare        = 0
	swHide            = 0
	swShow            = 5
	mbOK              = 0x00000000
	mbIconError       = 0x00000010
	mbIconWarning     = 0x00000030
	mbIconInformation = 0x00000040

	ofnNoChangeDir   = 0x00000008
	ofnPathMustExist = 0x00000800
	ofnFileMustExist = 0x00001000

	imageIcon  = 1
	lrShared   = 0x00008000
	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50

	// Timer & Tab indices
	refreshTimerID = 1

	tabParams = 0
	tabData   = 1
	tabChart  = 2

	// Control IDs
	idBtnStart     = 100
	idBtnStop      = 101
	idBtnElevate   = 102
	idTabControl   = 103
	idEditOutPath  = 110
	idBtnBrowse    = 111
	idBtnOpenDir   = 112
	idComboDisk    = 113
	idBtnRefresh   = 114
	idEditVolumes  = 115
	idEditBucket   = 116
	idEditFlush    = 117
	idEditMaxRec   = 118
	idEditDuration = 119
	idEditParamLog = 120

	idComboDataSource = 200
	idBtnLoadJSONL    = 201
	idBtnPickJSONL    = 202
	idEditDataFilter  = 203
	idLvProcesses     = 204
	idLvRecent        = 205

	idEditChartPlaceholder = 300
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	comdlg32 = windows.NewLazySystemDLL("comdlg32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetSysColor                   = user32.NewProc("GetSysColor")
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procUpdateWindow                  = user32.NewProc("UpdateWindow")
	procInvalidateRect                = user32.NewProc("InvalidateRect")
	procBeginPaint                    = user32.NewProc("BeginPaint")
	procEndPaint                      = user32.NewProc("EndPaint")
	procFillRect                      = user32.NewProc("FillRect")
	procFrameRect                     = user32.NewProc("FrameRect")
	procDrawTextW                     = user32.NewProc("DrawTextW")
	procTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	procSetFocus                      = user32.NewProc("SetFocus")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procIsDialogMessageW              = user32.NewProc("IsDialogMessageW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW                = user32.NewProc("GetWindowTextW")
	procEnableWindow                  = user32.NewProc("EnableWindow")
	procMoveWindow                    = user32.NewProc("MoveWindow")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procLoadImageW                    = user32.NewProc("LoadImageW")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procSetTimer                      = user32.NewProc("SetTimer")
	procKillTimer                     = user32.NewProc("KillTimer")

	procCreateFontW            = gdi32.NewProc("CreateFontW")
	procCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procSetBkMode              = gdi32.NewProc("SetBkMode")
	procSetTextColor           = gdi32.NewProc("SetTextColor")

	procGetSaveFileNameW   = comdlg32.NewProc("GetSaveFileNameW")
	procGetOpenFileNameW   = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedErr = comdlg32.NewProc("CommDlgExtendedError")
	procInitCommonControls = comctl32.NewProc("InitCommonControlsEx")
)

type initCommonControlsEx struct {
	Size uint32
	ICC  uint32
}

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type point struct {
	X, Y int32
}

type winMsg struct {
	Hwnd    windows.HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type paintStruct struct {
	HDC         windows.Handle
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   windows.HWND
	DwHoverTime uint32
}

type minMaxInfo struct {
	Reserved     point
	MaxSize      point
	MaxPosition  point
	MinTrackSize point
	MaxTrackSize point
}

type openFileNameW struct {
	LStructSize       uint32
	HwndOwner         windows.HWND
	HInstance         windows.Handle
	LpstrFilter       *uint16
	LpstrCustomFilter *uint16
	NMaxCustFilter    uint32
	NFilterIndex      uint32
	LpstrFile         *uint16
	NMaxFile          uint32
	LpstrFileTitle    *uint16
	NMaxFileTitle     uint32
	LpstrInitialDir   *uint16
	LpstrTitle        *uint16
	Flags             uint32
	NFileOffset       uint16
	NFileExtension    uint16
	LpstrDefExt       *uint16
	LCustData         uintptr
	LpfnHook          uintptr
	LpTemplateName    *uint16
	PvReserved        unsafe.Pointer
	DwReserved        uint32
	FlagsEx           uint32
}

type lvColumnW struct {
	Mask       uint32
	Fmt        int32
	Cx         int32
	PszText    *uint16
	CchTextMax int32
	ISubItem   int32
	IImage     int32
	IOrder     int32
	CxMin      int32
	CxDefault  int32
	CxIdeal    int32
}

type lvItemW struct {
	Mask       uint32
	IItem      int32
	ISubItem   int32
	State      uint32
	StateMask  uint32
	PszText    *uint16
	CchTextMax int32
	IImage     int32
	LParam     uintptr
	IIndent    int32
	IGroupId   int32
	CColumns   uint32
	PuColumns  *uint32
	PiColFmt   *int32
	IGroup     int32
}

type nmHdr struct {
	HwndFrom uintptr
	IdFrom   uintptr
	Code     uint32
}

type nmListView struct {
	Hdr       nmHdr
	IItem     int32
	ISubItem  int32
	UNewState uint32
	UOldState uint32
	UChanged  uint32
	PtAction  point
	LParam    uintptr
}

// Compile-time Win32 x64 ABI layout assertions.
var (
	_ [80 - unsafe.Sizeof(wndClassExW{})]byte
	_ [unsafe.Sizeof(wndClassExW{}) - 80]byte
	_ [48 - unsafe.Sizeof(winMsg{})]byte
	_ [unsafe.Sizeof(winMsg{}) - 48]byte
	_ [16 - unsafe.Sizeof(rect{})]byte
	_ [unsafe.Sizeof(rect{}) - 16]byte
	_ [72 - unsafe.Sizeof(paintStruct{})]byte
	_ [unsafe.Sizeof(paintStruct{}) - 72]byte
	_ [24 - unsafe.Sizeof(trackMouseEventStruct{})]byte
	_ [unsafe.Sizeof(trackMouseEventStruct{}) - 24]byte
	_ [40 - unsafe.Sizeof(minMaxInfo{})]byte
	_ [unsafe.Sizeof(minMaxInfo{}) - 40]byte
	_ [152 - unsafe.Sizeof(openFileNameW{})]byte
	_ [unsafe.Sizeof(openFileNameW{}) - 152]byte
	_ [56 - unsafe.Sizeof(lvColumnW{})]byte
	_ [unsafe.Sizeof(lvColumnW{}) - 56]byte
	_ [88 - unsafe.Sizeof(lvItemW{})]byte
	_ [unsafe.Sizeof(lvItemW{}) - 88]byte
	_ [24 - unsafe.Sizeof(nmHdr{})]byte
	_ [unsafe.Sizeof(nmHdr{}) - 24]byte
	_ [64 - unsafe.Sizeof(nmListView{})]byte
	_ [unsafe.Sizeof(nmListView{}) - 64]byte
)

var activeApp *appWindow

var tabTitles = [3]string{"Параметры", "Данные", "График"}

type appWindow struct {
	ctrl       *monitor.Controller
	initialCfg monitor.Config
	version    string
	buildTime  string
	isElevated bool
	dpi        int32

	hInstance windows.Handle
	hwnd      windows.HWND

	fontUI   windows.Handle
	fontBold windows.Handle
	fontMono windows.Handle

	// Persistent top bar (visible on all 3 tabs)
	btnStart   windows.HWND
	btnStop    windows.HWND
	lblStatus  windows.HWND
	btnElevate windows.HWND
	lblMetrics windows.HWND
	lblAdmin   windows.HWND

	// Custom high-contrast tab strip
	tabBar        windows.HWND
	activeTab     int
	hoverTab      int
	trackingMouse bool

	// Tab 0: Параметры
	grpConfig    windows.HWND
	lblOutPath   windows.HWND
	editOutPath  windows.HWND
	btnBrowse    windows.HWND
	btnOpenDir   windows.HWND
	lblDisk      windows.HWND
	comboDisk    windows.HWND
	btnRefresh   windows.HWND
	lblVolumes   windows.HWND
	editVolumes  windows.HWND
	lblVolHint   windows.HWND
	lblBucket    windows.HWND
	editBucket   windows.HWND
	lblFlush     windows.HWND
	editFlush    windows.HWND
	lblMaxRec    windows.HWND
	editMaxRec   windows.HWND
	lblDuration  windows.HWND
	editDur      windows.HWND
	grpParamLog  windows.HWND
	editParamLog windows.HWND

	// Tab 1: Данные
	lblDataSource   windows.HWND
	comboDataSource windows.HWND
	btnLoadJSONL    windows.HWND
	btnPickJSONL    windows.HWND
	lblDataFilter   windows.HWND
	editDataFilter  windows.HWND
	lblDataSummary  windows.HWND
	grpProcesses    windows.HWND
	lvProcesses     windows.HWND
	grpRecent       windows.HWND
	lvRecent        windows.HWND

	// Tab 2: График (Stage 5 placeholder)
	grpChart             windows.HWND
	editChartPlaceholder windows.HWND

	// Tab control groups for instant show/hide switching
	tab0Controls []windows.HWND
	tab1Controls []windows.HWND
	tab2Controls []windows.HWND

	// UI state
	diskChoices    []string
	lastParamLog   string
	lastChartText  string
	lastDataKey    string
	lastRunning    bool
	dataSource     monitor.DataSource
	loadedHistory  *monitor.LoadedHistory
	lastHistoryDir string
	procSortCol    int32
	procSortAsc    bool
}

// Run launches the native Win32 desktop GUI window without a console window.
func Run(initialCfg monitor.Config, version, buildTime string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	initCommonControls()

	ctrl, topoErr := monitor.NewController()

	app := &appWindow{
		ctrl:        ctrl,
		initialCfg:  initialCfg,
		version:     version,
		buildTime:   buildTime,
		isElevated:  uac.IsElevated(),
		dpi:         getSystemDPI(),
		activeTab:   tabParams,
		hoverTab:    -1,
		dataSource:  monitor.SourceLive,
		procSortCol: 8, // Default sort by "Всего (байт)" descending
		procSortAsc: false,
	}
	activeApp = app
	defer func() { activeApp = nil }()

	var hMod windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &hMod)
	app.hInstance = hMod

	className := mustUTF16Ptr("DiskMonitorMainWindow")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	iconLarge, iconSmall := loadAppIcons(app.hInstance)

	wc := wndClassExW{
		Size:       uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:    syscall.NewCallback(mainWndProc),
		Instance:   app.hInstance,
		Icon:       iconLarge,
		IconSm:     iconSmall,
		Cursor:     windows.Handle(cursor),
		Background: windows.Handle(colorBtnFace + 1),
		ClassName:  className,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW failed: %w", err)
	}

	handCursor, _, _ := procLoadCursorW.Call(0, idcHand)
	if handCursor == 0 {
		handCursor = cursor
	}
	tabBarClass := mustUTF16Ptr("DiskMonitorTabBar")
	wcTab := wndClassExW{
		Size:       uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:    syscall.NewCallback(tabBarWndProc),
		Instance:   app.hInstance,
		Cursor:     windows.Handle(handCursor),
		Background: windows.Handle(colorBtnFace + 1),
		ClassName:  tabBarClass,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcTab))); r == 0 {
		return fmt.Errorf("RegisterClassExW(DiskMonitorTabBar) failed: %w", err)
	}

	title := fmt.Sprintf("Disk Monitor %s — Пассивный монитор дисков", version)
	winW := app.scale(1020)
	winH := app.scale(760)

	hwndRaw, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(mustUTF16Ptr(title))),
		wsOverlappedWindow|wsVisible,
		0x80000000, // CW_USEDEFAULT
		0x80000000,
		uintptr(winW),
		uintptr(winH),
		0, 0,
		uintptr(app.hInstance),
		0,
	)
	if hwndRaw == 0 {
		return fmt.Errorf("CreateWindowExW failed: %w", err)
	}
	app.hwnd = windows.HWND(hwndRaw)

	procShowWindow.Call(uintptr(app.hwnd), swShow)
	procUpdateWindow.Call(uintptr(app.hwnd))

	if topoErr != nil {
		app.showMessage("Предупреждение", fmt.Sprintf("Не удалось прочитать топологию дисков:\n%v", topoErr), mbOK|mbIconWarning)
	}

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		handled, _, _ := procIsDialogMessageW.Call(uintptr(app.hwnd), uintptr(unsafe.Pointer(&msg)))
		if handled == 0 {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}

	return nil
}

func mainWndProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	app := activeApp
	if app == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return r
	}

	switch msg {
	case wmCreate:
		app.hwnd = hwnd
		app.onCreate()
		return 0

	case wmSize:
		app.layout()
		return 0

	case wmGetMinMaxInfo:
		mmi := *(**minMaxInfo)(unsafe.Pointer(&lParam))
		if mmi != nil {
			mmi.MinTrackSize.X = app.scale(860)
			mmi.MinTrackSize.Y = app.scale(600)
		}
		return 0

	case wmCommand:
		id := uint16(wParam & 0xFFFF)
		notify := uint16((wParam >> 16) & 0xFFFF)
		app.onCommand(id, notify)
		return 0

	case wmNotify:
		nm := *(**nmHdr)(unsafe.Pointer(&lParam))
		if nm != nil {
			app.onNotify(nm, lParam)
		}
		return 0

	case wmTimer:
		if wParam == refreshTimerID {
			app.refreshUI(false)
		}
		return 0

	case wmClose:
		app.onClose()
		return 0

	case wmDestroy:
		procKillTimer.Call(uintptr(hwnd), refreshTimerID)
		app.cleanupFonts()
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

func tabBarWndProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	app := activeApp
	if app == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return r
	}

	switch msg {
	case wmEraseBkgnd:
		return 1

	case wmPaint:
		app.paintTabBar(hwnd)
		return 0

	case wmMouseMove:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		if !app.trackingMouse {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			app.trackingMouse = true
		}
		idx := app.tabIndexAt(hwnd, x, y)
		if idx != app.hoverTab {
			app.hoverTab = idx
			procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		}
		return 0

	case wmMouseLeave:
		app.trackingMouse = false
		if app.hoverTab != -1 {
			app.hoverTab = -1
			procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		}
		return 0

	case wmLButtonDown:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		procSetFocus.Call(uintptr(hwnd))
		idx := app.tabIndexAt(hwnd, x, y)
		if idx >= 0 {
			app.selectTab(idx)
		}
		return 0

	case wmKeyDown:
		switch wParam {
		case vkLeft:
			if app.activeTab > tabParams {
				app.selectTab(app.activeTab - 1)
			}
			return 0
		case vkRight:
			if app.activeTab < tabChart {
				app.selectTab(app.activeTab + 1)
			}
			return 0
		}
	}

	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

func (a *appWindow) tabItemRect(index int, totalH int32) rect {
	s := a.scale
	tabW := s(142)
	gap := s(6)
	accentH := s(3)
	left := int32(index) * (tabW + gap)
	top := s(4)
	if index == a.activeTab {
		top = 0
	}
	return rect{
		Left:   left,
		Top:    top,
		Right:  left + tabW,
		Bottom: totalH - accentH,
	}
}

func (a *appWindow) tabIndexAt(hwnd windows.HWND, x, y int32) int {
	var cr rect
	procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&cr)))
	h := cr.Bottom - cr.Top
	for i := 0; i < len(tabTitles); i++ {
		tr := a.tabItemRect(i, h)
		if x >= tr.Left && x < tr.Right && y >= 0 && y < h {
			return i
		}
	}
	return -1
}

func (a *appWindow) selectTab(idx int) {
	if idx < tabParams || idx > tabChart || idx == a.activeTab {
		return
	}
	a.activeTab = idx
	if a.tabBar != 0 {
		procInvalidateRect.Call(uintptr(a.tabBar), 0, 0)
	}
	a.applyTabVisibility()
	a.refreshUI(true)
}

func (a *appWindow) paintTabBar(hwnd windows.HWND) {
	var ps paintStruct
	hdcRaw, _, _ := procBeginPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdcRaw == 0 {
		return
	}
	defer procEndPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))

	var cr rect
	procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&cr)))
	w := cr.Right - cr.Left
	h := cr.Bottom - cr.Top
	if w <= 0 || h <= 0 {
		return
	}

	// Double-buffer into a memory DC to eliminate any flicker on hover or resize.
	memDC, _, _ := procCreateCompatibleDC.Call(hdcRaw)
	memBmp, _, _ := procCreateCompatibleBitmap.Call(hdcRaw, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)
	defer func() {
		procSelectObject.Call(memDC, oldBmp)
		procDeleteObject.Call(memBmp)
		procDeleteDC.Call(memDC)
	}()

	bgColor, _, _ := procGetSysColor.Call(colorBtnFace)
	brBg, _, _ := procCreateSolidBrush.Call(bgColor)
	brActiveFill, _, _ := procCreateSolidBrush.Call(uintptr(rgb(0, 103, 192)))   // #0067C0 Windows accent blue
	brActiveBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(0, 78, 148)))  // #004E94 darker accent border
	brInactiveFill, _, _ := procCreateSolidBrush.Call(uintptr(rgb(225, 229, 235))) // #E1E5EB muted gray
	brInactiveBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(184, 192, 202))) // #B8C0CA clear border
	brHoverFill, _, _ := procCreateSolidBrush.Call(uintptr(rgb(211, 229, 248)))  // #D3E5F8 soft accent hover
	brHoverBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(96, 152, 212))) // #6098D4 hover border
	defer func() {
		procDeleteObject.Call(brBg)
		procDeleteObject.Call(brActiveFill)
		procDeleteObject.Call(brActiveBorder)
		procDeleteObject.Call(brInactiveFill)
		procDeleteObject.Call(brInactiveBorder)
		procDeleteObject.Call(brHoverFill)
		procDeleteObject.Call(brHoverBorder)
	}()

	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), brBg)
	procSetBkMode.Call(memDC, bkTransparent)

	accentH := a.scale(3)
	for i, title := range tabTitles {
		tr := a.tabItemRect(i, h)
		var fillBrush, borderBrush uintptr
		var textColor uint32
		font := a.fontUI

		switch {
		case i == a.activeTab:
			fillBrush = brActiveFill
			borderBrush = brActiveBorder
			textColor = rgb(255, 255, 255)
			font = a.fontBold
		case i == a.hoverTab:
			fillBrush = brHoverFill
			borderBrush = brHoverBorder
			textColor = rgb(0, 72, 134)
		default:
			fillBrush = brInactiveFill
			borderBrush = brInactiveBorder
			textColor = rgb(44, 50, 58)
		}

		procFillRect.Call(memDC, uintptr(unsafe.Pointer(&tr)), fillBrush)
		procFrameRect.Call(memDC, uintptr(unsafe.Pointer(&tr)), borderBrush)

		oldFont, _, _ := procSelectObject.Call(memDC, uintptr(font))
		procSetTextColor.Call(memDC, uintptr(textColor))
		labelPtr := mustUTF16Ptr(title)
		textRect := tr
		procDrawTextW.Call(memDC, uintptr(unsafe.Pointer(labelPtr)), ^uintptr(0), uintptr(unsafe.Pointer(&textRect)), dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
		runtime.KeepAlive(labelPtr)
		procSelectObject.Call(memDC, oldFont)
	}

	// Full-width bottom accent rule connecting the active tab cleanly to the page below.
	baseLine := rect{Left: 0, Top: h - accentH, Right: w, Bottom: h}
	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&baseLine)), brActiveFill)

	procBitBlt.Call(hdcRaw, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}

func (a *appWindow) onCreate() {
	a.fontUI = createFont("Segoe UI", a.scale(15), fwNormal, defaultPitch)
	a.fontBold = createFont("Segoe UI", a.scale(15), fwSemiBold, defaultPitch)
	a.fontMono = createFont("Consolas", a.scale(14), fwNormal, fixedPitch)

	// --- Persistent Top Header Bar (visible across all tabs) ---
	a.btnStart = a.createControl("BUTTON", "▶  Старт", wsChild|wsVisible|wsTabStop|bsDefPushButton, 0, idBtnStart, a.fontBold)
	a.btnStop = a.createControl("BUTTON", "■  Стоп", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnStop, a.fontBold)
	enableControl(a.btnStop, false)

	a.lblStatus = a.createControl("STATIC", "Статус: Остановлен (нажмите «Старт»)", wsChild|wsVisible|ssLeft, 0, 0, a.fontBold)
	a.btnElevate = a.createControl("BUTTON", "Перезапустить от имени администратора", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnElevate, a.fontUI)
	if a.isElevated {
		enableControl(a.btnElevate, false)
	}

	a.lblMetrics = a.createControl("STATIC", "Чтение: 0 ops (0 B)  |  Запись: 0 ops (0 B)  |  RAM: 0  |  В файле: 0 зап. (0 сбр.)", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	adminText := "Права: Администратор (ETW доступен)"
	if !a.isElevated {
		adminText = "Права: Пользователь (нужен Админ)"
	}
	a.lblAdmin = a.createControl("STATIC", adminText, wsChild|wsVisible|ssRight, 0, 0, a.fontUI)

	// --- Custom High-Contrast Tab Strip (only occupies the header row, never overlaps tab pages) ---
	a.tabBar = a.createControl("DiskMonitorTabBar", "", wsChild|wsVisible|wsTabStop, 0, idTabControl, a.fontBold)

	// --- Tab 0: Параметры (all settings from Stage 3 + topology/event log) ---
	a.lblOutPath = a.createControl("STATIC", "Файл лога (JSONL):", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editOutPath = a.createControl("EDIT", a.initialCfg.OutPath, wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditOutPath, a.fontUI)
	a.btnBrowse = a.createControl("BUTTON", "Обзор...", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnBrowse, a.fontUI)
	a.btnOpenDir = a.createControl("BUTTON", "Папка", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnOpenDir, a.fontUI)

	a.lblDisk = a.createControl("STATIC", "Физический диск:", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.comboDisk = a.createControl("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, idComboDisk, a.fontUI)
	a.btnRefresh = a.createControl("BUTTON", "Обновить диски", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnRefresh, a.fontUI)

	a.lblVolumes = a.createControl("STATIC", "Логические тома:", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editVolumes = a.createControl("EDIT", a.initialCfg.VolumesFilter, wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditVolumes, a.fontUI)
	a.lblVolHint = a.createControl("STATIC", "", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)

	bucketSec := int64(a.initialCfg.BucketSize / time.Second)
	if bucketSec <= 0 {
		bucketSec = 1
	}
	flushSec := int64(a.initialCfg.FlushInterval / time.Second)
	if flushSec <= 0 {
		flushSec = 30
	}
	durSec := int64(a.initialCfg.Duration / time.Second)
	if durSec < 0 {
		durSec = 0
	}

	a.lblBucket = a.createControl("STATIC", "Корзина (сек):", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editBucket = a.createControl("EDIT", strconv.FormatInt(bucketSec, 10), wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditBucket, a.fontUI)

	a.lblFlush = a.createControl("STATIC", "Сброс (сек):", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editFlush = a.createControl("EDIT", strconv.FormatInt(flushSec, 10), wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditFlush, a.fontUI)

	a.lblMaxRec = a.createControl("STATIC", "Порог буфера:", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editMaxRec = a.createControl("EDIT", strconv.Itoa(a.initialCfg.FlushMaxRecords), wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditMaxRec, a.fontUI)

	a.lblDuration = a.createControl("STATIC", "Лимит (сек, 0=нет):", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.editDur = a.createControl("EDIT", strconv.FormatInt(durSec, 10), wsChild|wsVisible|wsTabStop|esAutoHScroll, wsExClientEdge, idEditDuration, a.fontUI)

	a.editParamLog = a.createControl("EDIT", "", wsChild|wsVisible|wsVScroll|wsHScroll|esMultiline|esReadOnly|esAutoVScroll, wsExClientEdge, idEditParamLog, a.fontMono)
	procSendMessageW.Call(uintptr(a.editParamLog), emSetLimitText, 256*1024, 0)

	// GroupBoxes created after their inner controls and explicitly placed at HWND_BOTTOM
	a.grpConfig = a.createControl("BUTTON", "Параметры мониторинга и буферизации", wsChild|wsVisible|bsGroupBox, 0, 0, a.fontBold)
	a.grpParamLog = a.createControl("BUTTON", "Топология дисков и журнал событий / сбросов", wsChild|wsVisible|bsGroupBox, 0, 0, a.fontBold)

	a.tab0Controls = []windows.HWND{
		a.grpConfig, a.lblOutPath, a.editOutPath, a.btnBrowse, a.btnOpenDir,
		a.lblDisk, a.comboDisk, a.btnRefresh, a.lblVolumes, a.editVolumes, a.lblVolHint,
		a.lblBucket, a.editBucket, a.lblFlush, a.editFlush, a.lblMaxRec, a.editMaxRec,
		a.lblDuration, a.editDur, a.grpParamLog, a.editParamLog,
	}

	// --- Tab 1: Данные ---
	a.lblDataSource = a.createControl("STATIC", "Источник:", wsChild|ssLeft, 0, 0, a.fontUI)
	a.comboDataSource = a.createControl("COMBOBOX", "", wsChild|wsTabStop|wsVScroll|cbsDropDownList, 0, idComboDataSource, a.fontUI)
	comboAdd(a.comboDataSource, "Текущий сеанс (Live)")
	comboAdd(a.comboDataSource, "История из JSONL")
	comboAdd(a.comboDataSource, "Файл + текущий сеанс")
	procSendMessageW.Call(uintptr(a.comboDataSource), cbSetCurSel, uintptr(a.dataSource), 0)

	a.btnLoadJSONL = a.createControl("BUTTON", "Загрузить JSONL", wsChild|wsTabStop|bsPushButton, 0, idBtnLoadJSONL, a.fontUI)
	a.btnPickJSONL = a.createControl("BUTTON", "Выбрать файл...", wsChild|wsTabStop|bsPushButton, 0, idBtnPickJSONL, a.fontUI)

	a.lblDataFilter = a.createControl("STATIC", "Фильтр:", wsChild|ssLeft, 0, 0, a.fontUI)
	a.editDataFilter = a.createControl("EDIT", "", wsChild|wsTabStop|esAutoHScroll, wsExClientEdge, idEditDataFilter, a.fontUI)

	a.lblDataSummary = a.createControl("STATIC", "", wsChild|ssLeft, 0, 0, a.fontUI)

	a.lvProcesses = a.createControl("SysListView32", "", wsChild|wsTabStop|wsBorder|lvsReport|lvsSingleSel|lvsShowSelAlways, 0, idLvProcesses, a.fontUI)
	lvSetExtendedStyle(a.lvProcesses, lvsExFullRowSel|lvsExGridLines|lvsExDoubleBuffer)
	a.initProcessColumns()

	a.lvRecent = a.createControl("SysListView32", "", wsChild|wsTabStop|wsBorder|lvsReport|lvsSingleSel|lvsShowSelAlways, 0, idLvRecent, a.fontUI)
	lvSetExtendedStyle(a.lvRecent, lvsExFullRowSel|lvsExGridLines|lvsExDoubleBuffer)
	a.initRecentColumns()

	a.grpProcesses = a.createControl("BUTTON", "Суммарно по процессам и дискам (клик по заголовку — сортировка)", wsChild|bsGroupBox, 0, 0, a.fontBold)
	a.grpRecent = a.createControl("BUTTON", "Текущие данные — последние агрегированные корзины (новые сверху)", wsChild|bsGroupBox, 0, 0, a.fontBold)

	a.tab1Controls = []windows.HWND{
		a.lblDataSource, a.comboDataSource, a.btnLoadJSONL, a.btnPickJSONL,
		a.lblDataFilter, a.editDataFilter, a.lblDataSummary,
		a.grpProcesses, a.lvProcesses, a.grpRecent, a.lvRecent,
	}

	// --- Tab 2: График (каркас для Этапа 5) ---
	a.editChartPlaceholder = a.createControl("EDIT", "", wsChild|wsVScroll|esMultiline|esReadOnly|esAutoVScroll, wsExClientEdge, idEditChartPlaceholder, a.fontMono)
	a.grpChart = a.createControl("BUTTON", "График дисковой активности (каркас для Этапа 5 — GDI)", wsChild|bsGroupBox, 0, 0, a.fontBold)

	a.tab2Controls = []windows.HWND{
		a.grpChart, a.editChartPlaceholder,
	}

	// Ensure all GroupBoxes sit strictly behind their inner controls in Win32 Z-order.
	for _, grp := range []windows.HWND{a.grpConfig, a.grpParamLog, a.grpProcesses, a.grpRecent, a.grpChart} {
		sendToBottom(grp)
	}

	a.populateDiskCombo(a.initialCfg.DiskFilter)
	a.applyTabVisibility()
	a.layout()
	a.refreshUI(true)

	procSetTimer.Call(uintptr(a.hwnd), refreshTimerID, 1000, 0)
}

func (a *appWindow) initProcessColumns() {
	s := a.scale
	cols := []struct {
		title string
		width int32
		fmt   int32
	}{
		{"PID", s(64), lvcfmtRight},
		{"Процесс", s(170), lvcfmtLeft},
		{"Физ. диск", s(106), lvcfmtLeft},
		{"Том", s(70), lvcfmtLeft},
		{"Чтение (ops)", s(88), lvcfmtRight},
		{"Чтение (байт)", s(96), lvcfmtRight},
		{"Запись (ops)", s(88), lvcfmtRight},
		{"Запись (байт)", s(96), lvcfmtRight},
		{"Всего (байт) ▼", s(104), lvcfmtRight},
	}
	for i, c := range cols {
		lvInsertColumn(a.lvProcesses, int32(i), c.title, c.width, c.fmt)
	}
}

func (a *appWindow) initRecentColumns() {
	s := a.scale
	cols := []struct {
		title string
		width int32
		fmt   int32
	}{
		{"Время", s(138), lvcfmtLeft},
		{"Физ. диск", s(106), lvcfmtLeft},
		{"Том", s(70), lvcfmtLeft},
		{"PID", s(64), lvcfmtRight},
		{"Процесс", s(178), lvcfmtLeft},
		{"Направление", s(96), lvcfmtLeft},
		{"Операций", s(82), lvcfmtRight},
		{"Объём", s(100), lvcfmtRight},
	}
	for i, c := range cols {
		lvInsertColumn(a.lvRecent, int32(i), c.title, c.width, c.fmt)
	}
}

func (a *appWindow) layout() {
	var cr rect
	procGetClientRect.Call(uintptr(a.hwnd), uintptr(unsafe.Pointer(&cr)))
	w := cr.Right - cr.Left
	h := cr.Bottom - cr.Top
	if w <= 0 || h <= 0 {
		return
	}

	s := a.scale
	pad := s(10)
	y := pad

	// --- Persistent Top Header Bar ---
	startW := s(108)
	stopW := s(98)
	elevW := s(296)
	btnH := s(30)

	moveControl(a.btnStart, pad, y, startW, btnH)
	moveControl(a.btnStop, pad+startW+s(8), y, stopW, btnH)
	statusX := pad + startW + s(8) + stopW + s(12)
	statusW := w - pad - elevW - s(10) - statusX
	moveControl(a.lblStatus, statusX, y+s(6), statusW, s(20))
	moveControl(a.btnElevate, w-pad-elevW, y, elevW, btnH)
	y += btnH + s(6)

	adminW := s(275)
	moveControl(a.lblMetrics, pad, y, w-pad*2-adminW-s(10), s(20))
	moveControl(a.lblAdmin, w-pad-adminW, y, adminW, s(20))
	y += s(26)

	// --- High-Contrast Tab Strip ---
	tabBarH := s(36)
	moveControl(a.tabBar, pad, y, w-pad*2, tabBarH)
	y += tabBarH + s(10)

	// --- Active Tab Content Area (cleanly below tabBar, zero overlap) ---
	px := pad
	py := y
	pw := w - pad*2
	ph := h - y - pad
	if pw < s(200) || ph < s(150) {
		return
	}

	a.layoutParamsTab(px, py, pw, ph)
	a.layoutDataTab(px, py, pw, ph)
	a.layoutChartTab(px, py, pw, ph)
}

func (a *appWindow) layoutParamsTab(x, y, w, h int32) {
	s := a.scale
	grpH := s(172)
	moveControl(a.grpConfig, x, y, w, grpH)

	gx := x + s(12)
	gw := w - s(24)
	gy := y + s(24)
	lblW := s(132)
	rowH := s(26)
	gap := s(8)

	// Row 1: OutPath + Browse + Open folder
	btnBrowseW := s(82)
	btnOpenW := s(72)
	editOutW := gw - lblW - btnBrowseW - btnOpenW - gap*3
	moveControl(a.lblOutPath, gx, gy+s(4), lblW, s(20))
	moveControl(a.editOutPath, gx+lblW+gap, gy, editOutW, rowH)
	moveControl(a.btnBrowse, gx+lblW+gap+editOutW+gap, gy, btnBrowseW, rowH)
	moveControl(a.btnOpenDir, gx+lblW+gap+editOutW+gap+btnBrowseW+gap, gy, btnOpenW, rowH)
	gy += rowH + s(10)

	// Row 2: Physical Disk Combo + Refresh button
	btnRefW := s(130)
	comboW := gw - lblW - btnRefW - gap*2
	moveControl(a.lblDisk, gx, gy+s(4), lblW, s(20))
	moveControl(a.comboDisk, gx+lblW+gap, gy, comboW, s(200))
	moveControl(a.btnRefresh, gx+lblW+gap+comboW+gap, gy, btnRefW, rowH)
	gy += rowH + s(10)

	// Row 3: Logical Volumes + Hint
	volEditW := s(170)
	hintX := gx + lblW + gap + volEditW + s(12)
	moveControl(a.lblVolumes, gx, gy+s(4), lblW, s(20))
	moveControl(a.editVolumes, gx+lblW+gap, gy, volEditW, rowH)
	moveControl(a.lblVolHint, hintX, gy+s(4), (gx+gw)-hintX, s(20))
	gy += rowH + s(12)

	// Row 4: 4 numeric fields with label-aware widths so "Лимит (сек, 0=нет):" never clips
	numFields := []struct {
		lbl   windows.HWND
		edit  windows.HWND
		lblW  int32
		editW int32
	}{
		{a.lblBucket, a.editBucket, s(104), s(62)},
		{a.lblFlush, a.editFlush, s(92), s(62)},
		{a.lblMaxRec, a.editMaxRec, s(106), s(70)},
		{a.lblDuration, a.editDur, s(142), s(66)},
	}
	usedW := int32(0)
	for _, nf := range numFields {
		usedW += nf.lblW + s(4) + nf.editW
	}
	fieldGap := (gw - usedW) / int32(len(numFields)-1)
	if fieldGap < s(8) {
		fieldGap = s(8)
	}
	cx := gx
	for _, nf := range numFields {
		moveControl(nf.lbl, cx, gy+s(4), nf.lblW, s(20))
		moveControl(nf.edit, cx+nf.lblW+s(4), gy, nf.editW, rowH)
		cx += nf.lblW + s(4) + nf.editW + fieldGap
	}

	// Bottom GroupBox: Topology & Event/Flush log
	logY := y + grpH + s(10)
	logH := h - grpH - s(10)
	if logH < s(100) {
		logH = s(100)
	}
	moveControl(a.grpParamLog, x, logY, w, logH)
	moveControl(a.editParamLog, x+s(10), logY+s(22), w-s(20), logH-s(32))
}

func (a *appWindow) layoutDataTab(x, y, w, h int32) {
	s := a.scale
	rowH := s(26)
	gap := s(8)
	cy := y

	// Toolbar row: Source dropdown + Load JSONL + Pick file + Filter box
	lblSrcW := s(68)
	comboSrcW := s(195)
	btnLoadW := s(122)
	btnPickW := s(116)
	lblFiltW := s(54)

	cx := x
	moveControl(a.lblDataSource, cx, cy+s(4), lblSrcW, s(20))
	cx += lblSrcW + s(4)
	moveControl(a.comboDataSource, cx, cy, comboSrcW, s(140))
	cx += comboSrcW + gap
	moveControl(a.btnLoadJSONL, cx, cy, btnLoadW, rowH)
	cx += btnLoadW + gap
	moveControl(a.btnPickJSONL, cx, cy, btnPickW, rowH)
	cx += btnPickW + s(14)
	moveControl(a.lblDataFilter, cx, cy+s(4), lblFiltW, s(20))
	cx += lblFiltW + s(4)
	filtW := (x + w) - cx
	if filtW < s(80) {
		filtW = s(80)
	}
	moveControl(a.editDataFilter, cx, cy, filtW, rowH)
	cy += rowH + s(6)

	// Source summary banner
	moveControl(a.lblDataSummary, x, cy, w, s(20))
	cy += s(24)

	// Split remaining height: 55% cumulative processes table, 45% recent buckets table
	remH := (y + h) - cy
	if remH < s(180) {
		remH = s(180)
	}
	procH := (remH * 55) / 100
	recentY := cy + procH + s(8)
	recentH := (y + h) - recentY

	moveControl(a.grpProcesses, x, cy, w, procH)
	moveControl(a.lvProcesses, x+s(10), cy+s(22), w-s(20), procH-s(32))

	moveControl(a.grpRecent, x, recentY, w, recentH)
	moveControl(a.lvRecent, x+s(10), recentY+s(22), w-s(20), recentH-s(32))
}

func (a *appWindow) layoutChartTab(x, y, w, h int32) {
	s := a.scale
	moveControl(a.grpChart, x, y, w, h)
	moveControl(a.editChartPlaceholder, x+s(12), y+s(24), w-s(24), h-s(36))
}

func (a *appWindow) applyTabVisibility() {
	setVisible := func(ctrls []windows.HWND, visible bool) {
		cmd := uintptr(swHide)
		if visible {
			cmd = uintptr(swShow)
		}
		for _, h := range ctrls {
			if h != 0 {
				procShowWindow.Call(uintptr(h), cmd)
			}
		}
	}

	setVisible(a.tab0Controls, a.activeTab == tabParams)
	setVisible(a.tab1Controls, a.activeTab == tabData)
	setVisible(a.tab2Controls, a.activeTab == tabChart)
	procInvalidateRect.Call(uintptr(a.hwnd), 0, 1)
}

func (a *appWindow) onNotify(nm *nmHdr, lParam uintptr) {
	switch nm.IdFrom {
	case idLvProcesses:
		if nm.Code == lvnColumnClick {
			nmlv := *(**nmListView)(unsafe.Pointer(&lParam))
			if nmlv != nil {
				col := nmlv.ISubItem
				if col == a.procSortCol {
					a.procSortAsc = !a.procSortAsc
				} else {
					a.procSortCol = col
					// Numeric columns default descending; text columns default ascending.
					a.procSortAsc = col == 1 || col == 2 || col == 3
				}
				a.updateProcessSortHeaders()
				a.refreshUI(true)
			}
		}
	}
}

func (a *appWindow) updateProcessSortHeaders() {
	baseTitles := []string{
		"PID", "Процесс", "Физ. диск", "Том",
		"Чтение (ops)", "Чтение (байт)", "Запись (ops)", "Запись (байт)", "Всего (байт)",
	}
	for i, base := range baseTitles {
		title := base
		if int32(i) == a.procSortCol {
			if a.procSortAsc {
				title += " ▲"
			} else {
				title += " ▼"
			}
		}
		lvSetColumnText(a.lvProcesses, int32(i), title)
	}
}

func (a *appWindow) onCommand(id, notify uint16) {
	switch id {
	case idBtnElevate:
		if notify == bnClicked {
			a.handleElevate()
		}
	case idBtnBrowse:
		if notify == bnClicked {
			a.handleBrowse()
		}
	case idBtnOpenDir:
		if notify == bnClicked {
			a.handleOpenDir()
		}
	case idBtnRefresh:
		if notify == bnClicked {
			a.handleRefreshDisks()
		}
	case idComboDisk:
		if notify == cbnSelChange {
			a.updateVolumeHint()
		}
	case idBtnStart:
		if notify == bnClicked {
			a.handleStart()
		}
	case idBtnStop:
		if notify == bnClicked {
			a.handleStop()
		}
	case idComboDataSource:
		if notify == cbnSelChange {
			sel, _, _ := procSendMessageW.Call(uintptr(a.comboDataSource), cbGetCurSel, 0, 0)
			a.dataSource = monitor.DataSource(int32(sel))
			if (a.dataSource == monitor.SourceFile || a.dataSource == monitor.SourceCombined) && a.loadedHistory == nil {
				// Auto-load configured JSONL if it exists when user switches to a history mode.
				a.tryLoadHistory(strings.TrimSpace(getWindowText(a.editOutPath)), true)
			}
			a.refreshUI(true)
		}
	case idBtnLoadJSONL:
		if notify == bnClicked {
			path := strings.TrimSpace(getWindowText(a.editOutPath))
			if a.loadedHistory != nil && a.dataSource == monitor.SourceFile && a.loadedHistory.Path != "" {
				// Reload current output path from Параметры (or last picked file if outPath is empty)
				if path == "" {
					path = a.loadedHistory.Path
				}
			}
			a.handleLoadJSONL(path)
		}
	case idBtnPickJSONL:
		if notify == bnClicked {
			a.handlePickJSONL()
		}
	case idEditDataFilter:
		if notify == enChange {
			a.refreshUI(true)
		}
	}
}

func (a *appWindow) handleLoadJSONL(path string) {
	if a.tryLoadHistory(path, false) {
		// If currently on Live and not recording, switch to History mode automatically so loaded data is visible immediately.
		if a.dataSource == monitor.SourceLive && !a.ctrl.Status().Running {
			a.dataSource = monitor.SourceFile
			procSendMessageW.Call(uintptr(a.comboDataSource), cbSetCurSel, uintptr(a.dataSource), 0)
		}
		a.refreshUI(true)
	}
}

func (a *appWindow) handlePickJSONL() {
	initDir := a.lastHistoryDir
	if initDir == "" {
		if out := strings.TrimSpace(getWindowText(a.editOutPath)); out != "" {
			initDir = filepath.Dir(out)
		}
	}
	chosen, ok, err := openFileDialog(a.hwnd, initDir)
	if err != nil {
		a.showMessage("Ошибка выбора файла", err.Error(), mbOK|mbIconError)
		return
	}
	if !ok || chosen == "" {
		return
	}
	a.lastHistoryDir = filepath.Dir(chosen)
	if a.tryLoadHistory(chosen, false) {
		if a.dataSource == monitor.SourceLive {
			a.dataSource = monitor.SourceFile
			procSendMessageW.Call(uintptr(a.comboDataSource), cbSetCurSel, uintptr(a.dataSource), 0)
		}
		a.refreshUI(true)
	}
}

func (a *appWindow) tryLoadHistory(path string, silent bool) bool {
	hist, err := monitor.LoadHistoryFromJSONL(path)
	if err != nil {
		if !silent {
			a.showMessage("Не удалось загрузить JSONL", fmt.Sprintf("Файл: %s\n\n%v", path, err), mbOK|mbIconWarning)
		}
		return false
	}
	a.loadedHistory = hist
	a.lastHistoryDir = filepath.Dir(hist.Path)
	return true
}

func (a *appWindow) handleElevate() {
	if a.ctrl.Status().Running {
		a.showMessage("Мониторинг активен", "Сначала нажмите «Стоп», чтобы остановить текущий сбор и сбросить буфер.", mbOK|mbIconWarning)
		return
	}
	launched, err := uac.RelaunchAsAdmin(uintptr(a.hwnd))
	if err != nil {
		a.showMessage("Ошибка повышения прав", err.Error(), mbOK|mbIconError)
		return
	}
	if launched {
		procDestroyWindow.Call(uintptr(a.hwnd))
	}
}

func (a *appWindow) handleBrowse() {
	current := strings.TrimSpace(getWindowText(a.editOutPath))
	chosen, ok, err := saveFileDialog(a.hwnd, current)
	if err != nil {
		a.showMessage("Ошибка выбора файла", err.Error(), mbOK|mbIconError)
		return
	}
	if ok && chosen != "" {
		setWindowText(a.editOutPath, chosen)
	}
}

func (a *appWindow) handleOpenDir() {
	current := strings.TrimSpace(getWindowText(a.editOutPath))
	if current == "" {
		a.showMessage("Путь не задан", "Укажите путь к JSONL-файлу.", mbOK|mbIconInformation)
		return
	}
	dir := filepath.Dir(current)
	if err := uac.OpenFolder(uintptr(a.hwnd), dir); err != nil {
		a.showMessage("Не удалось открыть папку", err.Error(), mbOK|mbIconError)
	}
}

func (a *appWindow) handleRefreshDisks() {
	if a.ctrl.Status().Running {
		return
	}
	prevDisk := a.selectedDisk()
	if _, err := a.ctrl.RefreshTopology(); err != nil {
		a.showMessage("Ошибка обновления дисков", err.Error(), mbOK|mbIconError)
		return
	}
	a.populateDiskCombo(prevDisk)
	a.refreshUI(true)
}

func (a *appWindow) handleStart() {
	cfg, err := a.readConfigFromUI()
	if err != nil {
		a.showMessage("Некорректные параметры", err.Error(), mbOK|mbIconWarning)
		return
	}

	if err := a.ctrl.Start(cfg); err != nil {
		msg := err.Error()
		if !a.isElevated {
			msg += "\n\nНажмите кнопку «Перезапустить от имени администратора» в правом верхнем углу окна."
		}
		a.showMessage("Не удалось запустить мониторинг", msg, mbOK|mbIconError)
		a.refreshUI(true)
		return
	}

	a.setRunningControls(true)
	a.refreshUI(true)
}

func (a *appWindow) handleStop() {
	enableControl(a.btnStop, false)
	setWindowText(a.lblStatus, "Статус: Остановка ETW и сброс буфера RAM на диск...")
	procUpdateWindow.Call(uintptr(a.hwnd))

	if err := a.ctrl.Stop(); err != nil {
		a.showMessage("Предупреждение при остановке", err.Error(), mbOK|mbIconWarning)
	}
	a.setRunningControls(false)
	a.refreshUI(true)
}

func (a *appWindow) onClose() {
	if a.ctrl.Status().Running {
		setWindowText(a.lblStatus, "Статус: Остановка ETW и сброс буфера перед выходом...")
		procUpdateWindow.Call(uintptr(a.hwnd))
		_ = a.ctrl.Stop()
	}
	procDestroyWindow.Call(uintptr(a.hwnd))
}

func (a *appWindow) setRunningControls(running bool) {
	a.lastRunning = running
	enableControl(a.btnStart, !running)
	enableControl(a.btnStop, running)
	enableControl(a.editOutPath, !running)
	enableControl(a.btnBrowse, !running)
	enableControl(a.comboDisk, !running)
	enableControl(a.btnRefresh, !running)
	enableControl(a.editVolumes, !running)
	enableControl(a.editBucket, !running)
	enableControl(a.editFlush, !running)
	enableControl(a.editMaxRec, !running)
	enableControl(a.editDur, !running)
	if !a.isElevated {
		enableControl(a.btnElevate, !running)
	}
}

func (a *appWindow) readConfigFromUI() (monitor.Config, error) {
	bucketSec, err := parsePositiveInt(getWindowText(a.editBucket), "Шаг корзины (сек)")
	if err != nil {
		return monitor.Config{}, err
	}
	flushSec, err := parsePositiveInt(getWindowText(a.editFlush), "Интервал сброса (сек)")
	if err != nil {
		return monitor.Config{}, err
	}
	maxRec, err := parseNonNegativeInt(getWindowText(a.editMaxRec), "Порог буфера")
	if err != nil {
		return monitor.Config{}, err
	}
	durSec, err := parseNonNegativeInt(getWindowText(a.editDur), "Лимит времени (сек)")
	if err != nil {
		return monitor.Config{}, err
	}

	return monitor.Config{
		OutPath:         strings.TrimSpace(getWindowText(a.editOutPath)),
		DiskFilter:      a.selectedDisk(),
		VolumesFilter:   strings.TrimSpace(getWindowText(a.editVolumes)),
		BucketSize:      time.Duration(bucketSec) * time.Second,
		FlushInterval:   time.Duration(flushSec) * time.Second,
		FlushMaxRecords: maxRec,
		Duration:        time.Duration(durSec) * time.Second,
	}, nil
}

func (a *appWindow) populateDiskCombo(selectDisk string) {
	procSendMessageW.Call(uintptr(a.comboDisk), cbResetContent, 0, 0)
	a.diskChoices = []string{""}
	comboAdd(a.comboDisk, "Все физические диски")

	snap := a.ctrl.Status()
	selectedIdx := 0
	targetNorm := strings.ToLower(strings.TrimSpace(selectDisk))

	if snap.Topology != nil {
		for _, pd := range snap.Topology.PhysicalDisks {
			var letters []string
			for _, v := range pd.Volumes {
				letters = append(letters, v.Letter)
			}
			label := fmt.Sprintf("%s (%s)", pd.Name, strings.Join(letters, ", "))
			a.diskChoices = append(a.diskChoices, pd.Name)
			comboAdd(a.comboDisk, label)

			if targetNorm != "" && (strings.ToLower(pd.Name) == targetNorm || strconv.FormatUint(uint64(pd.Number), 10) == targetNorm) {
				selectedIdx = len(a.diskChoices) - 1
			}
		}
	}

	procSendMessageW.Call(uintptr(a.comboDisk), cbSetCurSel, uintptr(selectedIdx), 0)
	a.updateVolumeHint()
}

func (a *appWindow) selectedDisk() string {
	idx, _, _ := procSendMessageW.Call(uintptr(a.comboDisk), cbGetCurSel, 0, 0)
	i := int(int32(idx))
	if i < 0 || i >= len(a.diskChoices) {
		return ""
	}
	return a.diskChoices[i]
}

func (a *appWindow) updateVolumeHint() {
	snap := a.ctrl.Status()
	if snap.Topology == nil {
		setWindowText(a.lblVolHint, "пусто = все тома")
		return
	}
	sel := a.selectedDisk()
	var vols []string
	for _, pd := range snap.Topology.PhysicalDisks {
		if sel != "" && pd.Name != sel {
			continue
		}
		for _, v := range pd.Volumes {
			vols = append(vols, v.Letter)
		}
	}
	if len(vols) == 0 {
		setWindowText(a.lblVolHint, "пусто = все тома")
		return
	}
	setWindowText(a.lblVolHint, fmt.Sprintf("пусто = все; через запятую (доступно: %s)", strings.Join(vols, ", ")))
}

func (a *appWindow) refreshUI(force bool) {
	snap := a.ctrl.Status()

	if snap.Running != a.lastRunning {
		a.setRunningControls(snap.Running)
	}

	// 1. Always refresh persistent top bar
	if snap.Running {
		setWindowText(a.lblStatus, fmt.Sprintf("Статус: Идёт сбор — %s (%s)", formatDuration(snap.Elapsed), snap.FilterDesc))
	} else if !snap.StartedAt.IsZero() {
		setWindowText(a.lblStatus, fmt.Sprintf("Статус: Остановлен (последний сеанс: %s)", formatDuration(snap.Elapsed)))
	} else {
		setWindowText(a.lblStatus, "Статус: Остановлен (нажмите «Старт»)")
	}

	metrics := fmt.Sprintf("Чтение: %d ops (%s)  |  Запись: %d ops (%s)  |  RAM: %d  |  В файле: %d зап. (%d сбр.)",
		snap.Summary.Total.ReadOps, collector.FormatBytes(snap.Summary.Total.ReadBytes),
		snap.Summary.Total.WriteOps, collector.FormatBytes(snap.Summary.Total.WriteBytes),
		snap.FlushStats.PendingInRAM, snap.FlushStats.Records, snap.FlushStats.Flushes,
	)
	setWindowText(a.lblMetrics, metrics)

	// 2. Refresh only the active tab's body for minimal CPU usage and zero flicker
	switch a.activeTab {
	case tabParams:
		a.refreshParamsTab(snap)
	case tabData:
		a.refreshDataTab(snap, force)
	case tabChart:
		a.refreshChartTab(snap)
	}
}

func (a *appWindow) refreshParamsTab(snap monitor.StatusSnapshot) {
	rendered := formatParamLog(snap)
	if rendered != a.lastParamLog {
		a.lastParamLog = rendered
		firstLine, _, _ := procSendMessageW.Call(uintptr(a.editParamLog), emGetFirstVisibleLn, 0, 0)
		setWindowText(a.editParamLog, rendered)
		if firstLine > 0 {
			procSendMessageW.Call(uintptr(a.editParamLog), emLineScroll, 0, firstLine)
		}
	}
}

func (a *appWindow) refreshDataTab(snap monitor.StatusSnapshot, force bool) {
	filterText := strings.ToLower(strings.TrimSpace(getWindowText(a.editDataFilter)))

	var histStamp int64
	var histCount int
	if a.loadedHistory != nil {
		histStamp = a.loadedHistory.LoadedAt.UnixNano()
		histCount = a.loadedHistory.RecordCount
	}

	dataKey := fmt.Sprintf("src=%d|r=%d/%d|w=%d/%d|live=%d|h=%d/%d|f=%s|sc=%d|sa=%v",
		a.dataSource,
		snap.Summary.Total.ReadOps, snap.Summary.Total.ReadBytes,
		snap.Summary.Total.WriteOps, snap.Summary.Total.WriteBytes,
		len(snap.LiveBuckets),
		histStamp, histCount,
		filterText, a.procSortCol, a.procSortAsc,
	)
	if !force && dataKey == a.lastDataKey {
		return
	}
	a.lastDataKey = dataKey

	var viewSnap collector.Snapshot
	var recent []storage.BucketRecord
	var summaryLine string

	switch a.dataSource {
	case monitor.SourceLive:
		viewSnap = snap.Summary
		recent = snap.RecentBuckets
		summaryLine = fmt.Sprintf("Текущий сеанс (Live): %d процессов/дисков, %d корзин в RAM | Чтение: %d ops (%s) | Запись: %d ops (%s)",
			len(viewSnap.ByProcess), len(snap.LiveBuckets),
			viewSnap.Total.ReadOps, collector.FormatBytes(viewSnap.Total.ReadBytes),
			viewSnap.Total.WriteOps, collector.FormatBytes(viewSnap.Total.WriteBytes),
		)

	case monitor.SourceFile:
		if a.loadedHistory == nil {
			summaryLine = "История из JSONL не загружена. Нажмите «Загрузить JSONL» или «Выбрать файл...»."
		} else {
			viewSnap = a.loadedHistory.Summary
			recent = a.loadedHistory.Recent
			timeRange := "пусто"
			if a.loadedHistory.RecordCount > 0 {
				timeRange = fmt.Sprintf("%s — %s",
					a.loadedHistory.MinTime.Local().Format("2006-01-02 15:04:05"),
					a.loadedHistory.MaxTime.Local().Format("2006-01-02 15:04:05"),
				)
			}
			summaryLine = fmt.Sprintf("Файл %s (%d корзин, %s) | Чтение: %d ops (%s) | Запись: %d ops (%s)",
				filepath.Base(a.loadedHistory.Path), a.loadedHistory.RecordCount, timeRange,
				viewSnap.Total.ReadOps, collector.FormatBytes(viewSnap.Total.ReadBytes),
				viewSnap.Total.WriteOps, collector.FormatBytes(viewSnap.Total.WriteBytes),
			)
		}

	case monitor.SourceCombined:
		viewSnap, recent = monitor.CombineHistoryAndLive(a.loadedHistory, snap.StartedAt, snap.LiveBuckets)
		histLabel := "файл не загружен"
		if a.loadedHistory != nil {
			histLabel = fmt.Sprintf("%s (%d корзин)", filepath.Base(a.loadedHistory.Path), a.loadedHistory.RecordCount)
		}
		summaryLine = fmt.Sprintf("Объединённый [%s + Live %d корзин] | Чтение: %d ops (%s) | Запись: %d ops (%s)",
			histLabel, len(snap.LiveBuckets),
			viewSnap.Total.ReadOps, collector.FormatBytes(viewSnap.Total.ReadBytes),
			viewSnap.Total.WriteOps, collector.FormatBytes(viewSnap.Total.WriteBytes),
		)
	}

	setWindowText(a.lblDataSummary, summaryLine)

	// Filter & sort cumulative process stats
	procs := make([]collector.ProcessDiskStat, 0, len(viewSnap.ByProcess))
	for _, p := range viewSnap.ByProcess {
		if filterText != "" && !matchesProcFilter(p, filterText) {
			continue
		}
		procs = append(procs, p)
	}
	sortProcessRows(procs, a.procSortCol, a.procSortAsc)

	// Filter recent bucket rows
	filteredRecent := make([]storage.BucketRecord, 0, len(recent))
	for _, rec := range recent {
		if filterText != "" && !matchesBucketFilter(rec, filterText) {
			continue
		}
		filteredRecent = append(filteredRecent, rec)
		if len(filteredRecent) >= 200 {
			break
		}
	}

	populateProcessListView(a.lvProcesses, procs)
	populateRecentListView(a.lvRecent, filteredRecent)
}

func (a *appWindow) refreshChartTab(snap monitor.StatusSnapshot) {
	var b bytes.Buffer
	b.WriteString("Контейнер вкладки «График» готов к Этапу 5 (отрисовка на нативном Windows GDI).\r\n\r\n")
	b.WriteString("Доступные данные для построения графика:\r\n")
	fmt.Fprintf(&b, "  • Текущий сеанс (Live): %d временных корзин в оперативной памяти\r\n", len(snap.LiveBuckets))
	if a.loadedHistory != nil {
		fmt.Fprintf(&b, "  • Загруженная история JSONL (%s): %d временных корзин",
			a.loadedHistory.Path, a.loadedHistory.RecordCount)
		if a.loadedHistory.RecordCount > 0 {
			fmt.Fprintf(&b, " (%s — %s)",
				a.loadedHistory.MinTime.Local().Format("2006-01-02 15:04:05"),
				a.loadedHistory.MaxTime.Local().Format("2006-01-02 15:04:05"),
			)
		}
		b.WriteString("\r\n")
	} else {
		b.WriteString("  • История JSONL: не загружена (можно загрузить на вкладке «Данные»)\r\n")
	}
	b.WriteString("\r\nНа Этапе 5 здесь будут добавлены:\r\n")
	b.WriteString("  - график чтения/записи (байт/сек и IOPS) на чистом GDI с двойной буферизацией;\r\n")
	b.WriteString("  - фильтры по дискам, томам и процессам;\r\n")
	b.WriteString("  - масштабирование временной шкалы и сжатие больших интервалов простоя.\r\n")

	text := b.String()
	if text != a.lastChartText {
		a.lastChartText = text
		setWindowText(a.editChartPlaceholder, text)
	}
}

func formatParamLog(snap monitor.StatusSnapshot) string {
	var b bytes.Buffer

	b.WriteString("=== Топология дисков (Физический -> Логические) ===\r\n")
	if snap.Topology == nil || len(snap.Topology.PhysicalDisks) == 0 {
		b.WriteString("  (физические диски не обнаружены)\r\n")
	} else {
		for _, pd := range snap.Topology.PhysicalDisks {
			var parts []string
			for _, v := range pd.Volumes {
				fs := v.FileSystem
				if fs == "" {
					fs = "-"
				}
				desc := fmt.Sprintf("%s [%s, %s", v.Letter, v.DriveType, fs)
				if v.Label != "" {
					desc += fmt.Sprintf(", %q", v.Label)
				}
				desc += "]"
				parts = append(parts, desc)
			}
			fmt.Fprintf(&b, "  %-15s -> %s\r\n", pd.Name, strings.Join(parts, ", "))
		}
	}
	if snap.Topology != nil && len(snap.Topology.UnmappedVolumes) > 0 {
		for _, v := range snap.Topology.UnmappedVolumes {
			fmt.Fprintf(&b, "  %-15s -> %s (%s: %s)\r\n", "(не привязан)", v.Letter, v.DriveType, v.MappingNote)
		}
	}

	if len(snap.Logs) > 0 {
		b.WriteString("\r\n=== Журнал событий и сбросов ===\r\n")
		for i := len(snap.Logs) - 1; i >= 0; i-- {
			b.WriteString("  " + snap.Logs[i] + "\r\n")
		}
	}

	return b.String()
}

func matchesProcFilter(p collector.ProcessDiskStat, q string) bool {
	if strings.Contains(strings.ToLower(p.ProcessName), q) {
		return true
	}
	if strings.Contains(strings.ToLower(p.PhysicalDisk), q) {
		return true
	}
	if strings.Contains(strings.ToLower(p.LogicalVolume), q) {
		return true
	}
	if strings.Contains(strings.ToLower(collector.FormatPID(p.PID)), q) {
		return true
	}
	return false
}

func matchesBucketFilter(rec storage.BucketRecord, q string) bool {
	if strings.Contains(strings.ToLower(rec.ProcessName), q) {
		return true
	}
	if strings.Contains(strings.ToLower(rec.PhysicalDisk), q) {
		return true
	}
	if strings.Contains(strings.ToLower(rec.LogicalDisk), q) {
		return true
	}
	if rec.PID != nil && strings.Contains(strconv.FormatUint(uint64(*rec.PID), 10), q) {
		return true
	}
	return false
}

func sortProcessRows(rows []collector.ProcessDiskStat, col int32, asc bool) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		var less bool
		switch col {
		case 0:
			less = a.PID < b.PID
		case 1:
			less = strings.ToLower(a.ProcessName) < strings.ToLower(b.ProcessName)
		case 2:
			if a.DiskNumber != b.DiskNumber {
				less = a.DiskNumber < b.DiskNumber
			} else {
				less = a.LogicalVolume < b.LogicalVolume
			}
		case 3:
			less = a.LogicalVolume < b.LogicalVolume
		case 4:
			less = a.ReadOps < b.ReadOps
		case 5:
			less = a.ReadBytes < b.ReadBytes
		case 6:
			less = a.WriteOps < b.WriteOps
		case 7:
			less = a.WriteBytes < b.WriteBytes
		case 8:
			fallthrough
		default:
			if a.TotalBytes() != b.TotalBytes() {
				less = a.TotalBytes() < b.TotalBytes()
			} else {
				less = a.TotalOps() < b.TotalOps()
			}
		}
		if asc {
			return less
		}
		return !less
	})
}

func populateProcessListView(lv windows.HWND, rows []collector.ProcessDiskStat) {
	topIdx, _, _ := procSendMessageW.Call(uintptr(lv), lvmGetTopIndex, 0, 0)
	procSendMessageW.Call(uintptr(lv), wmSetRedraw, 0, 0)
	procSendMessageW.Call(uintptr(lv), lvmDeleteAllItems, 0, 0)

	const maxDisplay = 500
	limit := len(rows)
	if limit > maxDisplay {
		limit = maxDisplay
	}

	for i := 0; i < limit; i++ {
		p := rows[i]
		idx := lvInsertRow(lv, int32(i), collector.FormatPID(p.PID))
		lvSetSubItem(lv, idx, 1, p.ProcessName)
		lvSetSubItem(lv, idx, 2, p.PhysicalDisk)
		lvSetSubItem(lv, idx, 3, p.LogicalVolume)
		lvSetSubItem(lv, idx, 4, strconv.FormatUint(p.ReadOps, 10))
		lvSetSubItem(lv, idx, 5, collector.FormatBytes(p.ReadBytes))
		lvSetSubItem(lv, idx, 6, strconv.FormatUint(p.WriteOps, 10))
		lvSetSubItem(lv, idx, 7, collector.FormatBytes(p.WriteBytes))
		lvSetSubItem(lv, idx, 8, collector.FormatBytes(p.TotalBytes()))
	}

	if int(topIdx) > 0 && int(topIdx) < limit {
		procSendMessageW.Call(uintptr(lv), lvmEnsureVisible, topIdx, 0)
	}
	procSendMessageW.Call(uintptr(lv), wmSetRedraw, 1, 0)
	procInvalidateRect.Call(uintptr(lv), 0, 0)
}

func populateRecentListView(lv windows.HWND, rows []storage.BucketRecord) {
	topIdx, _, _ := procSendMessageW.Call(uintptr(lv), lvmGetTopIndex, 0, 0)
	procSendMessageW.Call(uintptr(lv), wmSetRedraw, 0, 0)
	procSendMessageW.Call(uintptr(lv), lvmDeleteAllItems, 0, 0)

	for i, rec := range rows {
		tsStr := rec.BucketTimestamp.Local().Format("2006-01-02 15:04:05")
		pidVal := procinfo.UnknownPID
		if rec.PID != nil {
			pidVal = *rec.PID
		}
		dirLabel := rec.Direction
		switch strings.ToLower(rec.Direction) {
		case "read":
			dirLabel = "Чтение"
		case "write":
			dirLabel = "Запись"
		}

		idx := lvInsertRow(lv, int32(i), tsStr)
		lvSetSubItem(lv, idx, 1, rec.PhysicalDisk)
		lvSetSubItem(lv, idx, 2, rec.LogicalDisk)
		lvSetSubItem(lv, idx, 3, collector.FormatPID(pidVal))
		lvSetSubItem(lv, idx, 4, rec.ProcessName)
		lvSetSubItem(lv, idx, 5, dirLabel)
		lvSetSubItem(lv, idx, 6, strconv.FormatUint(rec.OpsCount, 10))
		lvSetSubItem(lv, idx, 7, collector.FormatBytes(rec.Bytes))
	}

	if int(topIdx) > 0 && int(topIdx) < len(rows) {
		procSendMessageW.Call(uintptr(lv), lvmEnsureVisible, topIdx, 0)
	}
	procSendMessageW.Call(uintptr(lv), wmSetRedraw, 1, 0)
	procInvalidateRect.Call(uintptr(lv), 0, 0)
}

func (a *appWindow) createControl(className, text string, style, exStyle uint32, id uintptr, font windows.Handle) windows.HWND {
	hRaw, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(mustUTF16Ptr(className))),
		uintptr(unsafe.Pointer(mustUTF16Ptr(text))),
		uintptr(style),
		0, 0, 10, 10,
		uintptr(a.hwnd),
		id,
		uintptr(a.hInstance),
		0,
	)
	h := windows.HWND(hRaw)
	if font != 0 {
		procSendMessageW.Call(uintptr(h), wmSetFont, uintptr(font), 1)
	}
	return h
}

func (a *appWindow) cleanupFonts() {
	for _, f := range []windows.Handle{a.fontUI, a.fontBold, a.fontMono} {
		if f != 0 {
			procDeleteObject.Call(uintptr(f))
		}
	}
}

func (a *appWindow) scale(px int32) int32 {
	return (px * a.dpi) / 96
}

func (a *appWindow) showMessage(title, text string, flags uint32) {
	procMessageBoxW.Call(
		uintptr(a.hwnd),
		uintptr(unsafe.Pointer(mustUTF16Ptr(text))),
		uintptr(unsafe.Pointer(mustUTF16Ptr(title))),
		uintptr(flags),
	)
}

func saveFileDialog(owner windows.HWND, currentPath string) (string, bool, error) {
	filter := utf16.Encode([]rune("JSON Lines (*.jsonl)\x00*.jsonl\x00All Files (*.*)\x00*.*\x00\x00"))
	titlePtr := mustUTF16Ptr("Выберите файл для сохранения лога активности (JSONL)")
	defExtPtr := mustUTF16Ptr("jsonl")

	fileBuf := make([]uint16, 4096)
	var initDirPtr *uint16
	if currentPath != "" {
		base := filepath.Base(currentPath)
		if u, err := windows.UTF16FromString(base); err == nil && len(u) <= len(fileBuf) {
			copy(fileBuf, u)
		}
		dir := filepath.Dir(currentPath)
		if dir != "" && dir != "." {
			initDirPtr, _ = windows.UTF16PtrFromString(dir)
		}
	}

	ofn := openFileNameW{
		LStructSize:     uint32(unsafe.Sizeof(openFileNameW{})),
		HwndOwner:       owner,
		LpstrFilter:     &filter[0],
		NFilterIndex:    1,
		LpstrFile:       &fileBuf[0],
		NMaxFile:        uint32(len(fileBuf)),
		LpstrInitialDir: initDirPtr,
		LpstrTitle:      titlePtr,
		Flags:           ofnPathMustExist | ofnNoChangeDir,
		LpstrDefExt:     defExtPtr,
	}

	ret, _, _ := procGetSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(filter)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(defExtPtr)
	runtime.KeepAlive(initDirPtr)
	runtime.KeepAlive(fileBuf)
	runtime.KeepAlive(&ofn)

	if ret == 0 {
		extErr, _, _ := procCommDlgExtendedErr.Call()
		if extErr == 0 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("GetSaveFileNameW error 0x%04x", extErr)
	}
	return windows.UTF16ToString(fileBuf), true, nil
}

func openFileDialog(owner windows.HWND, initialDir string) (string, bool, error) {
	filter := utf16.Encode([]rune("JSON Lines (*.jsonl)\x00*.jsonl\x00All Files (*.*)\x00*.*\x00\x00"))
	titlePtr := mustUTF16Ptr("Открыть файл истории активности (JSONL)")

	fileBuf := make([]uint16, 4096)
	var initDirPtr *uint16
	if initialDir != "" && initialDir != "." {
		initDirPtr, _ = windows.UTF16PtrFromString(initialDir)
	}

	ofn := openFileNameW{
		LStructSize:     uint32(unsafe.Sizeof(openFileNameW{})),
		HwndOwner:       owner,
		LpstrFilter:     &filter[0],
		NFilterIndex:    1,
		LpstrFile:       &fileBuf[0],
		NMaxFile:        uint32(len(fileBuf)),
		LpstrInitialDir: initDirPtr,
		LpstrTitle:      titlePtr,
		Flags:           ofnFileMustExist | ofnPathMustExist | ofnNoChangeDir,
	}

	ret, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(filter)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(initDirPtr)
	runtime.KeepAlive(fileBuf)
	runtime.KeepAlive(&ofn)

	if ret == 0 {
		extErr, _, _ := procCommDlgExtendedErr.Call()
		if extErr == 0 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("GetOpenFileNameW error 0x%04x", extErr)
	}
	return windows.UTF16ToString(fileBuf), true, nil
}

func rgb(r, g, b uint8) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

func sendToBottom(h windows.HWND) {
	if h == 0 {
		return
	}
	procSetWindowPos.Call(uintptr(h), hwndBottom, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
}

func lvSetExtendedStyle(lv windows.HWND, style uintptr) {
	procSendMessageW.Call(uintptr(lv), lvmSetExtendedListViewSty, style, style)
}

func lvInsertColumn(lv windows.HWND, index int32, title string, width, format int32) {
	textPtr := mustUTF16Ptr(title)
	col := lvColumnW{
		Mask:     lvcfFmt | lvcfWidth | lvcfText | lvcfSubItem,
		Fmt:      format,
		Cx:       width,
		PszText:  textPtr,
		ISubItem: index,
	}
	procSendMessageW.Call(uintptr(lv), lvmInsertColumnW, uintptr(index), uintptr(unsafe.Pointer(&col)))
	runtime.KeepAlive(textPtr)
}

func lvSetColumnText(lv windows.HWND, index int32, title string) {
	const lvmSetColumnW = 0x1060
	textPtr := mustUTF16Ptr(title)
	col := lvColumnW{
		Mask:    lvcfText,
		PszText: textPtr,
	}
	procSendMessageW.Call(uintptr(lv), lvmSetColumnW, uintptr(index), uintptr(unsafe.Pointer(&col)))
	runtime.KeepAlive(textPtr)
}

func lvInsertRow(lv windows.HWND, row int32, text string) int32 {
	textPtr := mustUTF16Ptr(text)
	item := lvItemW{
		Mask:    lvifText,
		IItem:   row,
		PszText: textPtr,
	}
	idx, _, _ := procSendMessageW.Call(uintptr(lv), lvmInsertItemW, 0, uintptr(unsafe.Pointer(&item)))
	runtime.KeepAlive(textPtr)
	return int32(idx)
}

func lvSetSubItem(lv windows.HWND, row, subItem int32, text string) {
	textPtr := mustUTF16Ptr(text)
	item := lvItemW{
		ISubItem: subItem,
		PszText:  textPtr,
	}
	procSendMessageW.Call(uintptr(lv), lvmSetItemTextW, uintptr(row), uintptr(unsafe.Pointer(&item)))
	runtime.KeepAlive(textPtr)
}

func enableDPIAwareness() {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		r, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3))
		if r != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

func initCommonControls() {
	if procInitCommonControls.Find() == nil {
		icc := initCommonControlsEx{
			Size: uint32(unsafe.Sizeof(initCommonControlsEx{})),
			ICC:  0x00004000 | 0x000000FF, // ICC_STANDARD_CLASSES | ICC_WIN95_CLASSES (includes Tab & ListView)
		}
		procInitCommonControls.Call(uintptr(unsafe.Pointer(&icc)))
	}
}

func getSystemDPI() int32 {
	if procGetDpiForSystem.Find() == nil {
		dpi, _, _ := procGetDpiForSystem.Call()
		if dpi >= 96 && dpi <= 480 {
			return int32(dpi)
		}
	}
	return 96
}

func createFont(face string, height int32, weight int32, pitch uint32) windows.Handle {
	h, _, _ := procCreateFontW.Call(
		uintptr(int32(-height)),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultCharset,
		outDefaultPrecis,
		clipDefaultPrecis,
		cleartypeQuality,
		uintptr(pitch|ffDontCare),
		uintptr(unsafe.Pointer(mustUTF16Ptr(face))),
	)
	return windows.Handle(h)
}

func moveControl(h windows.HWND, x, y, w, height int32) {
	if h == 0 {
		return
	}
	if w < 1 {
		w = 1
	}
	if height < 1 {
		height = 1
	}
	procMoveWindow.Call(uintptr(h), uintptr(x), uintptr(y), uintptr(w), uintptr(height), 1)
}

func enableControl(h windows.HWND, enabled bool) {
	if h == 0 {
		return
	}
	v := uintptr(0)
	if enabled {
		v = 1
	}
	procEnableWindow.Call(uintptr(h), v)
}

func setWindowText(h windows.HWND, text string) {
	if h == 0 {
		return
	}
	procSetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(mustUTF16Ptr(text))))
}

func getWindowText(h windows.HWND) string {
	if h == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLengthW.Call(uintptr(h))
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func comboAdd(h windows.HWND, text string) {
	procSendMessageW.Call(uintptr(h), cbAddString, 0, uintptr(unsafe.Pointer(mustUTF16Ptr(text))))
}

func mustUTF16Ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

func parsePositiveInt(raw, field string) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("поле %q должно быть целым числом больше 0", field)
	}
	return v, nil
}

func parseNonNegativeInt(raw, field string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("поле %q должно быть целым числом >= 0", field)
	}
	return v, nil
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, sec)
}

func loadAppIcons(hInst windows.Handle) (large windows.Handle, small windows.Handle) {
	cxLarge, _, _ := procGetSystemMetrics.Call(smCxIcon)
	cyLarge, _, _ := procGetSystemMetrics.Call(smCyIcon)
	cxSmall, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cySmall, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if cxLarge == 0 {
		cxLarge, cyLarge = 32, 32
	}
	if cxSmall == 0 {
		cxSmall, cySmall = 16, 16
	}

	for _, id := range []uintptr{2, 1} {
		if large == 0 {
			h, _, _ := procLoadImageW.Call(uintptr(hInst), id, imageIcon, cxLarge, cyLarge, lrShared)
			if h != 0 {
				large = windows.Handle(h)
			}
		}
		if small == 0 {
			h, _, _ := procLoadImageW.Call(uintptr(hInst), id, imageIcon, cxSmall, cySmall, lrShared)
			if h != 0 {
				small = windows.Handle(h)
			}
		}
		if large != 0 && small != 0 {
			break
		}
	}
	return large, small
}

var _ *topology.Topology
