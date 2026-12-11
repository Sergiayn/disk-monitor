//go:build windows && amd64

package gui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/monitor"
	"disk-monitor/internal/topology"
	"disk-monitor/internal/uac"
)

const (
	// Window styles
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsTabStop          = 0x00010000
	wsGroup            = 0x00020000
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

	// Messages
	wmCreate        = 0x0001
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmSetFont       = 0x0030
	wmCommand       = 0x0111
	wmTimer         = 0x0113

	// Edit & ComboBox messages
	emLineScroll         = 0x00B6
	emGetFirstVisibleLn  = 0x00CE
	emSetLimitText       = 0x00C5
	cbAddString          = 0x0143
	cbGetCurSel          = 0x0147
	cbResetContent       = 0x014B
	cbSetCurSel          = 0x014E
	cbnSelChange         = 1
	bnClicked            = 0

	// Colors, cursors, fonts, message boxes
	colorBtnFace       = 15
	idcArrow           = 32512
	fwNormal           = 400
	fwSemiBold         = 600
	defaultCharset     = 1
	outDefaultPrecis   = 0
	clipDefaultPrecis  = 0
	cleartypeQuality   = 5
	defaultPitch       = 0
	fixedPitch         = 1
	ffDontCare         = 0
	swShow             = 5
	mbOK               = 0x00000000
	mbIconError        = 0x00000010
	mbIconWarning      = 0x00000030
	mbIconInformation  = 0x00000040

	ofnNoChangeDir   = 0x00000008
	ofnPathMustExist = 0x00000800

	imageIcon    = 1
	lrShared     = 0x00008000
	smCxIcon     = 11
	smCyIcon     = 12
	smCxSmIcon   = 49
	smCySmIcon   = 50

	// Timer & Control IDs
	refreshTimerID = 1

	idBtnElevate   = 101
	idEditOutPath  = 102
	idBtnBrowse    = 103
	idBtnOpenDir   = 104
	idComboDisk    = 105
	idBtnRefresh   = 106
	idEditVolumes  = 107
	idEditBucket   = 108
	idEditFlush    = 109
	idEditMaxRec   = 110
	idEditDuration = 111
	idBtnStart     = 112
	idBtnStop      = 113
	idEditOutput   = 114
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
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procUpdateWindow                  = user32.NewProc("UpdateWindow")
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
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procLoadImageW                    = user32.NewProc("LoadImageW")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procSetTimer                      = user32.NewProc("SetTimer")
	procKillTimer                     = user32.NewProc("KillTimer")

	procCreateFontW  = gdi32.NewProc("CreateFontW")
	procDeleteObject = gdi32.NewProc("DeleteObject")

	procGetSaveFileNameW    = comdlg32.NewProc("GetSaveFileNameW")
	procCommDlgExtendedErr  = comdlg32.NewProc("CommDlgExtendedError")
	procInitCommonControls  = comctl32.NewProc("InitCommonControlsEx")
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

// Compile-time Win32 x64 ABI layout assertions.
var (
	_ [80 - unsafe.Sizeof(wndClassExW{})]byte
	_ [unsafe.Sizeof(wndClassExW{}) - 80]byte
	_ [48 - unsafe.Sizeof(winMsg{})]byte
	_ [unsafe.Sizeof(winMsg{}) - 48]byte
	_ [16 - unsafe.Sizeof(rect{})]byte
	_ [unsafe.Sizeof(rect{}) - 16]byte
	_ [40 - unsafe.Sizeof(minMaxInfo{})]byte
	_ [unsafe.Sizeof(minMaxInfo{}) - 40]byte
	_ [152 - unsafe.Sizeof(openFileNameW{})]byte
	_ [unsafe.Sizeof(openFileNameW{}) - 152]byte
)

var activeApp *appWindow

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

	// Controls
	lblStatus   windows.HWND
	lblAdmin    windows.HWND
	btnElevate  windows.HWND
	grpConfig   windows.HWND
	lblOutPath  windows.HWND
	editOutPath windows.HWND
	btnBrowse   windows.HWND
	btnOpenDir  windows.HWND
	lblDisk     windows.HWND
	comboDisk   windows.HWND
	btnRefresh  windows.HWND
	lblVolumes  windows.HWND
	editVolumes windows.HWND
	lblVolHint  windows.HWND
	lblBucket   windows.HWND
	editBucket  windows.HWND
	lblFlush    windows.HWND
	editFlush   windows.HWND
	lblMaxRec   windows.HWND
	editMaxRec  windows.HWND
	lblDuration windows.HWND
	editDur     windows.HWND
	btnStart    windows.HWND
	btnStop     windows.HWND
	lblMetrics  windows.HWND
	grpOutput   windows.HWND
	editOutput  windows.HWND

	diskChoices    []string // index -> "" or "PhysicalDriveN"
	lastOutputText string
	lastRunning    bool
}

// Run launches the native Win32 desktop GUI window without a console window.
func Run(initialCfg monitor.Config, version, buildTime string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	initCommonControls()

	ctrl, topoErr := monitor.NewController()

	app := &appWindow{
		ctrl:       ctrl,
		initialCfg: initialCfg,
		version:    version,
		buildTime:  buildTime,
		isElevated: uac.IsElevated(),
		dpi:        getSystemDPI(),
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

	title := fmt.Sprintf("Disk Monitor %s — Пассивный монитор дисков", version)
	winW := app.scale(920)
	winH := app.scale(720)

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
		// Enable Tab navigation between controls.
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
			mmi.MinTrackSize.X = app.scale(780)
			mmi.MinTrackSize.Y = app.scale(560)
		}
		return 0

	case wmCommand:
		id := uint16(wParam & 0xFFFF)
		notify := uint16((wParam >> 16) & 0xFFFF)
		app.onCommand(id, notify)
		return 0

	case wmTimer:
		if wParam == refreshTimerID {
			app.refreshUI()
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

func (a *appWindow) onCreate() {
	a.fontUI = createFont("Segoe UI", a.scale(15), fwNormal, defaultPitch)
	a.fontBold = createFont("Segoe UI", a.scale(15), fwSemiBold, defaultPitch)
	a.fontMono = createFont("Consolas", a.scale(14), fwNormal, fixedPitch)

	// Header labels & elevation button
	a.lblStatus = a.createControl("STATIC", "Статус: Остановлен (ожидание нажатия «Старт»)", wsChild|wsVisible|ssLeft, 0, 0, a.fontBold)
	adminText := "Права: Администратор (ETW доступен)"
	if !a.isElevated {
		adminText = "Права: Обычный пользователь (для ETW требуются права администратора)"
	}
	a.lblAdmin = a.createControl("STATIC", adminText, wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)
	a.btnElevate = a.createControl("BUTTON", "Перезапустить от имени администратора", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnElevate, a.fontUI)
	if a.isElevated {
		enableControl(a.btnElevate, false)
	}

	// Configuration GroupBox & controls
	a.grpConfig = a.createControl("BUTTON", "Параметры мониторинга и буферизации", wsChild|wsVisible|bsGroupBox, 0, 0, a.fontBold)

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

	// Action buttons & live metrics strip
	a.btnStart = a.createControl("BUTTON", "▶  Старт", wsChild|wsVisible|wsTabStop|bsDefPushButton, 0, idBtnStart, a.fontBold)
	a.btnStop = a.createControl("BUTTON", "■  Стоп", wsChild|wsVisible|wsTabStop|bsPushButton, 0, idBtnStop, a.fontBold)
	enableControl(a.btnStop, false)

	a.lblMetrics = a.createControl("STATIC", "Чтение: 0 ops (0 B)  |  Запись: 0 ops (0 B)  |  RAM-буфер: 0  |  В файле: 0 зап. (0 сбросов)", wsChild|wsVisible|ssLeft, 0, 0, a.fontUI)

	// Output panel
	a.grpOutput = a.createControl("BUTTON", "Топология дисков, живая статистика и журнал сбросов", wsChild|wsVisible|bsGroupBox, 0, 0, a.fontBold)
	a.editOutput = a.createControl("EDIT", "", wsChild|wsVisible|wsVScroll|wsHScroll|esMultiline|esReadOnly|esAutoVScroll, wsExClientEdge, idEditOutput, a.fontMono)
	procSendMessageW.Call(uintptr(a.editOutput), emSetLimitText, 512*1024, 0)

	a.populateDiskCombo(a.initialCfg.DiskFilter)
	a.layout()
	a.refreshUI()

	procSetTimer.Call(uintptr(a.hwnd), refreshTimerID, 1000, 0)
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
	pad := s(12)
	y := pad

	// Header row 1: Status + Elevate button
	btnElevW := s(280)
	btnH := s(28)
	moveControl(a.lblStatus, pad, y+s(4), w-pad*3-btnElevW, s(22))
	moveControl(a.btnElevate, w-pad-btnElevW, y, btnElevW, btnH)
	y += s(30)

	// Header row 2: Admin status
	moveControl(a.lblAdmin, pad, y, w-pad*2, s(20))
	y += s(26)

	// Settings GroupBox
	grpH := s(172)
	moveControl(a.grpConfig, pad, y, w-pad*2, grpH)

	gx := pad + s(12)
	gw := w - pad*2 - s(24)
	gy := y + s(24)
	lblW := s(130)
	rowH := s(26)
	gap := s(8)

	// Row 1: OutPath + Browse + Open folder
	btnBrowseW := s(82)
	btnOpenW := s(70)
	editOutW := gw - lblW - btnBrowseW - btnOpenW - gap*3
	moveControl(a.lblOutPath, gx, gy+s(4), lblW, s(20))
	moveControl(a.editOutPath, gx+lblW+gap, gy, editOutW, rowH)
	moveControl(a.btnBrowse, gx+lblW+gap+editOutW+gap, gy, btnBrowseW, rowH)
	moveControl(a.btnOpenDir, gx+lblW+gap+editOutW+gap+btnBrowseW+gap, gy, btnOpenW, rowH)
	gy += rowH + s(10)

	// Row 2: Physical Disk Combo + Refresh button
	btnRefW := s(126)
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

	// Row 4: 4 numeric fields across width
	colW := (gw - gap*3) / 4
	numEditW := s(64)
	placeNum := func(idx int32, lbl, edit windows.HWND) {
		cx := gx + idx*(colW+gap)
		lw := colW - numEditW - s(4)
		moveControl(lbl, cx, gy+s(4), lw, s(20))
		moveControl(edit, cx+lw+s(4), gy, numEditW, rowH)
	}
	placeNum(0, a.lblBucket, a.editBucket)
	placeNum(1, a.lblFlush, a.editFlush)
	placeNum(2, a.lblMaxRec, a.editMaxRec)
	placeNum(3, a.lblDuration, a.editDur)

	y += grpH + s(10)

	// Action buttons row
	actionBtnW := s(140)
	actionBtnH := s(34)
	moveControl(a.btnStart, pad, y, actionBtnW, actionBtnH)
	moveControl(a.btnStop, pad+actionBtnW+s(10), y, actionBtnW, actionBtnH)

	metricsX := pad + actionBtnW*2 + s(24)
	moveControl(a.lblMetrics, metricsX, y+s(8), w-pad-metricsX, s(22))
	y += actionBtnH + s(10)

	// Output GroupBox fills remaining vertical space
	outGrpH := h - y - pad
	if outGrpH < s(120) {
		outGrpH = s(120)
	}
	moveControl(a.grpOutput, pad, y, w-pad*2, outGrpH)
	moveControl(a.editOutput, pad+s(10), y+s(22), w-pad*2-s(20), outGrpH-s(32))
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
	}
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
	a.refreshUI()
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
		a.refreshUI()
		return
	}

	a.setRunningControls(true)
	a.refreshUI()
}

func (a *appWindow) handleStop() {
	enableControl(a.btnStop, false)
	setWindowText(a.lblStatus, "Статус: Остановка ETW и сброс буфера RAM на диск...")
	procUpdateWindow.Call(uintptr(a.hwnd))

	if err := a.ctrl.Stop(); err != nil {
		a.showMessage("Предупреждение при остановке", err.Error(), mbOK|mbIconWarning)
	}
	a.setRunningControls(false)
	a.refreshUI()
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

func (a *appWindow) refreshUI() {
	snap := a.ctrl.Status()

	// Sync controls if auto-stop duration triggered in background.
	if snap.Running != a.lastRunning {
		a.setRunningControls(snap.Running)
	}

	if snap.Running {
		setWindowText(a.lblStatus, fmt.Sprintf("Статус: Идёт сбор — %s (фильтр: %s)", formatDuration(snap.Elapsed), snap.FilterDesc))
	} else if !snap.StartedAt.IsZero() {
		setWindowText(a.lblStatus, fmt.Sprintf("Статус: Остановлен (последний сеанс: %s)", formatDuration(snap.Elapsed)))
	} else {
		setWindowText(a.lblStatus, "Статус: Остановлен (ожидание нажатия «Старт»)")
	}

	metrics := fmt.Sprintf("Чтение: %d ops (%s)  |  Запись: %d ops (%s)  |  RAM: %d  |  В файле: %d зап. (%d сбр.)",
		snap.Summary.Total.ReadOps, collector.FormatBytes(snap.Summary.Total.ReadBytes),
		snap.Summary.Total.WriteOps, collector.FormatBytes(snap.Summary.Total.WriteBytes),
		snap.FlushStats.PendingInRAM, snap.FlushStats.Records, snap.FlushStats.Flushes,
	)
	setWindowText(a.lblMetrics, metrics)

	rendered := formatOutputPanel(snap)
	if rendered != a.lastOutputText {
		a.lastOutputText = rendered
		firstLine, _, _ := procSendMessageW.Call(uintptr(a.editOutput), emGetFirstVisibleLn, 0, 0)
		setWindowText(a.editOutput, rendered)
		if firstLine > 0 {
			procSendMessageW.Call(uintptr(a.editOutput), emLineScroll, 0, firstLine)
		}
	}
}

func formatOutputPanel(snap monitor.StatusSnapshot) string {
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

	if len(snap.Summary.ByDisk) > 0 {
		b.WriteString("\r\n=== Активность по дискам ===\r\n")
		var tbl bytes.Buffer
		w := tabwriter.NewWriter(&tbl, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "PHYSICAL DISK\tVOLUME\tREAD OPS\tREAD BYTES\tWRITE OPS\tWRITE BYTES")
		for _, d := range snap.Summary.ByDisk {
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%d\t%s\n",
				d.PhysicalDisk, d.LogicalVolume,
				d.ReadOps, collector.FormatBytes(d.ReadBytes),
				d.WriteOps, collector.FormatBytes(d.WriteBytes),
			)
		}
		_ = w.Flush()
		b.WriteString(strings.ReplaceAll(tbl.String(), "\n", "\r\n"))
	}

	if len(snap.Summary.ByProcess) > 0 {
		b.WriteString("\r\n=== Топ процессов по дискам (по объёму байт) ===\r\n")
		var tbl bytes.Buffer
		w := tabwriter.NewWriter(&tbl, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "PID\tPROCESS\tPHYSICAL DISK\tVOLUME\tREAD OPS\tREAD BYTES\tWRITE OPS\tWRITE BYTES")
		limit := len(snap.Summary.ByProcess)
		if limit > 20 {
			limit = 20
		}
		for _, p := range snap.Summary.ByProcess[:limit] {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%d\t%s\n",
				collector.FormatPID(p.PID), p.ProcessName,
				p.PhysicalDisk, p.LogicalVolume,
				p.ReadOps, collector.FormatBytes(p.ReadBytes),
				p.WriteOps, collector.FormatBytes(p.WriteBytes),
			)
		}
		_ = w.Flush()
		b.WriteString(strings.ReplaceAll(tbl.String(), "\n", "\r\n"))
		if len(snap.Summary.ByProcess) > limit {
			fmt.Fprintf(&b, "... и ещё %d записей\r\n", len(snap.Summary.ByProcess)-limit)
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

func enableDPIAwareness() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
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
			ICC:  0x00004000 | 0x000000FF, // ICC_STANDARD_CLASSES | ICC_WIN95_CLASSES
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

	// rsrc assigns ID 2 when a manifest (ID 1) is present, or ID 1 without a manifest.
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

// Keep topology import referenced cleanly.
var _ *topology.Topology
