//go:build windows && amd64

package gui

import (
	"fmt"
	"math"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"disk-monitor/internal/collector"
	"disk-monitor/internal/monitor"
)

const (
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmMouseWheel    = 0x020A

	csDblClks = 0x0008

	psSolid = 0
	psDash  = 1
	psDot   = 2

	dtLeft        = 0x00000000
	dtRight       = 0x00000002
	dtEndEllipsis = 0x00008000
)

var (
	procSetCapture        = user32.NewProc("SetCapture")
	procReleaseCapture    = user32.NewProc("ReleaseCapture")
	procScreenToClient    = user32.NewProc("ScreenToClient")
	procGetWindowRect     = user32.NewProc("GetWindowRect")
	procCreatePen         = gdi32.NewProc("CreatePen")
	procMoveToEx          = gdi32.NewProc("MoveToEx")
	procLineTo            = gdi32.NewProc("LineTo")
	procSaveDC            = gdi32.NewProc("SaveDC")
	procRestoreDC         = gdi32.NewProc("RestoreDC")
	procIntersectClipRect = gdi32.NewProc("IntersectClipRect")
)

type chartHoverState struct {
	active bool
	mouseX int32
	mouseY int32
}

type chartDragState struct {
	dragging   bool
	lastX      int32
	plotWidth  int32
	moved      bool
}

func chartCanvasWndProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	app := activeApp
	if app == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return r
	}

	switch msg {
	case wmEraseBkgnd:
		return 1

	case wmPaint:
		app.paintChartCanvas(hwnd)
		return 0

	case wmLButtonDown:
		x := int32(int16(lParam & 0xFFFF))
		procSetFocus.Call(uintptr(hwnd))
		procSetCapture.Call(uintptr(hwnd))
		var cr rect
		procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&cr)))
		plotW := (cr.Right - cr.Left) - app.scale(96)
		if plotW < 50 {
			plotW = 50
		}
		app.chartDrag = chartDragState{
			dragging:  true,
			lastX:     x,
			plotWidth: plotW,
		}
		return 0

	case wmLButtonUp:
		if app.chartDrag.dragging {
			app.chartDrag.dragging = false
			procReleaseCapture.Call()
		}
		return 0

	case wmLButtonDblClk:
		app.chartViewport.Reset()
		app.updateChartZoomLabel()
		procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		return 0

	case wmMouseMove:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))

		if !app.chartTracking {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			app.chartTracking = true
		}

		if app.chartDrag.dragging {
			dx := x - app.chartDrag.lastX
			if dx != 0 {
				app.chartDrag.lastX = x
				app.chartDrag.moved = true
				deltaFrac := -float64(dx) / float64(app.chartDrag.plotWidth)
				app.chartViewport.PanBy(app.chartSeries, deltaFrac)
				app.updateChartZoomLabel()
				procInvalidateRect.Call(uintptr(hwnd), 0, 0)
			}
			return 0
		}

		app.chartHover = chartHoverState{active: true, mouseX: x, mouseY: y}
		procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		return 0

	case wmMouseLeave:
		app.chartTracking = false
		if app.chartHover.active {
			app.chartHover.active = false
			procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		}
		return 0

	case wmMouseWheel:
		app.handleChartMouseWheel(wParam, lParam)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

func (a *appWindow) handleChartMouseWheel(wParam, lParam uintptr) {
	if a.chartCanvas == 0 || len(a.chartSeries.Points) < 2 {
		return
	}
	delta := int16((wParam >> 16) & 0xFFFF)
	if delta == 0 {
		return
	}

	// Convert screen coordinates in lParam to chartCanvas client coordinates.
	pt := point{
		X: int32(int16(lParam & 0xFFFF)),
		Y: int32(int16((lParam >> 16) & 0xFFFF)),
	}
	procScreenToClient.Call(uintptr(a.chartCanvas), uintptr(unsafe.Pointer(&pt)))

	var cr rect
	procGetClientRect.Call(uintptr(a.chartCanvas), uintptr(unsafe.Pointer(&cr)))
	plot := a.chartPlotRect(cr)
	anchor := 0.5
	if plot.Right > plot.Left {
		anchor = float64(pt.X-plot.Left) / float64(plot.Right-plot.Left)
		if anchor < 0 {
			anchor = 0
		}
		if anchor > 1 {
			anchor = 1
		}
	}

	factor := 0.75
	if delta < 0 {
		factor = 1.35
	}
	a.chartViewport.ZoomAt(a.chartSeries, anchor, factor)
	a.updateChartZoomLabel()
	procInvalidateRect.Call(uintptr(a.chartCanvas), 0, 0)
}

func (a *appWindow) cursorOverChart(lParam uintptr) bool {
	if a.chartCanvas == 0 || a.activeTab != tabChart {
		return false
	}
	var wr rect
	procGetWindowRect.Call(uintptr(a.chartCanvas), uintptr(unsafe.Pointer(&wr)))
	sx := int32(int16(lParam & 0xFFFF))
	sy := int32(int16((lParam >> 16) & 0xFFFF))
	return sx >= wr.Left && sx <= wr.Right && sy >= wr.Top && sy <= wr.Bottom
}

func (a *appWindow) chartPlotRect(cr rect) rect {
	s := a.scale
	return rect{
		Left:   cr.Left + s(78),
		Top:    cr.Top + s(32),
		Right:  cr.Right - s(16),
		Bottom: cr.Bottom - s(36),
	}
}

func (a *appWindow) paintChartCanvas(hwnd windows.HWND) {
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
	if w <= 10 || h <= 10 {
		return
	}

	// Double-buffer for flicker-free GDI rendering.
	memDC, _, _ := procCreateCompatibleDC.Call(hdcRaw)
	memBmp, _, _ := procCreateCompatibleBitmap.Call(hdcRaw, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)
	defer func() {
		procSelectObject.Call(memDC, oldBmp)
		procDeleteObject.Call(memBmp)
		procDeleteDC.Call(memDC)
	}()

	s := a.scale
	brWhite, _, _ := procCreateSolidBrush.Call(uintptr(rgb(255, 255, 255)))
	brBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(194, 202, 212)))
	brRead, _, _ := procCreateSolidBrush.Call(uintptr(rgb(25, 118, 210)))     // #1976D2
	brWrite, _, _ := procCreateSolidBrush.Call(uintptr(rgb(230, 81, 0)))      // #E65100
	brGapBand, _, _ := procCreateSolidBrush.Call(uintptr(rgb(255, 246, 224))) // #FFF6E0
	brGapBadge, _, _ := procCreateSolidBrush.Call(uintptr(rgb(255, 236, 196)))
	brGapBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(206, 146, 52)))
	brTipBg, _, _ := procCreateSolidBrush.Call(uintptr(rgb(252, 253, 255)))
	brTipBorder, _, _ := procCreateSolidBrush.Call(uintptr(rgb(120, 134, 152)))

	penGrid, _, _ := procCreatePen.Call(psSolid, 1, uintptr(rgb(232, 236, 241)))
	penAxis, _, _ := procCreatePen.Call(psSolid, 1, uintptr(rgb(148, 160, 174)))
	penReadLine, _, _ := procCreatePen.Call(psSolid, uintptr(s(2)), uintptr(rgb(21, 101, 192)))
	penWriteLine, _, _ := procCreatePen.Call(psSolid, uintptr(s(2)), uintptr(rgb(230, 81, 0)))
	penReadSpike, _, _ := procCreatePen.Call(psSolid, 1, uintptr(rgb(100, 172, 240)))
	penWriteSpike, _, _ := procCreatePen.Call(psSolid, 1, uintptr(rgb(245, 158, 92)))
	penGapDash, _, _ := procCreatePen.Call(psDash, 1, uintptr(rgb(201, 138, 46)))
	penCrosshair, _, _ := procCreatePen.Call(psDot, 1, uintptr(rgb(100, 112, 128)))

	defer func() {
		for _, obj := range []uintptr{
			brWhite, brBorder, brRead, brWrite, brGapBand, brGapBadge, brGapBorder, brTipBg, brTipBorder,
			penGrid, penAxis, penReadLine, penWriteLine, penReadSpike, penWriteSpike, penGapDash, penCrosshair,
		} {
			procDeleteObject.Call(obj)
		}
	}()

	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), brWhite)
	procFrameRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), brBorder)
	procSetBkMode.Call(memDC, bkTransparent)

	plot := a.chartPlotRect(cr)
	plotW := plot.Right - plot.Left
	plotH := plot.Bottom - plot.Top
	if plotW < s(80) || plotH < s(60) {
		procBitBlt.Call(hdcRaw, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}

	// Top legend strip inside canvas
	a.drawChartLegend(memDC, cr, brRead, brWrite, brGapBadge, brGapBorder)

	series := a.chartSeries
	if len(series.Points) == 0 {
		msg := "Нет данных для отображения. Нажмите «▶ Старт» или загрузите JSONL-файл."
		if a.chartRawCount > 0 {
			msg = "Все диски или процессы скрыты фильтрами справа. Отметьте нужные пункты."
		}
		oldFont, _, _ := procSelectObject.Call(memDC, uintptr(a.fontUI))
		procSetTextColor.Call(memDC, uintptr(rgb(100, 110, 124)))
		drawTextClipped(memDC, msg, plot, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
		procSelectObject.Call(memDC, oldFont)
		procBitBlt.Call(hdcRaw, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}

	viewStart, viewEnd := a.chartViewport.EffectiveRange(series)
	viewSpan := viewEnd - viewStart
	if viewSpan <= 0 {
		viewSpan = 1.0
	}

	// Determine visible Y maximum across points in the visible range
	maxVal := 0.0
	showRead := a.chartDir == monitor.DirBoth || a.chartDir == monitor.DirRead
	showWrite := a.chartDir == monitor.DirBoth || a.chartDir == monitor.DirWrite

	for _, pt := range series.Points {
		if pt.AxisX < viewStart || pt.AxisX > viewEnd {
			continue
		}
		if showRead {
			if rv := pt.ReadValue(a.chartMetric); rv > maxVal {
				maxVal = rv
			}
		}
		if showWrite {
			if wv := pt.WriteValue(a.chartMetric); wv > maxVal {
				maxVal = wv
			}
		}
	}
	yMax := niceAxisMax(maxVal, a.chartMetric)

	xToPx := func(axisX float64) int32 {
		frac := (axisX - viewStart) / viewSpan
		return plot.Left + int32(math.Round(frac*float64(plotW)))
	}
	valToPy := func(val float64) int32 {
		if val <= 0 || yMax <= 0 {
			return plot.Bottom
		}
		frac := val / yMax
		if frac > 1 {
			frac = 1
		}
		py := plot.Bottom - int32(math.Round(frac*float64(plotH)))
		if py >= plot.Bottom {
			py = plot.Bottom - 2
		}
		if py < plot.Top {
			py = plot.Top
		}
		return py
	}

	// 1. Draw horizontal gridlines & Y-axis labels (4 intervals -> 5 ticks)
	oldFont, _, _ := procSelectObject.Call(memDC, uintptr(a.fontSmall))
	oldPen, _, _ := procSelectObject.Call(memDC, penGrid)
	const ySteps = 4
	for i := 0; i <= ySteps; i++ {
		frac := float64(i) / float64(ySteps)
		py := plot.Bottom - int32(math.Round(frac*float64(plotH)))
		if i > 0 {
			gdiLine(memDC, plot.Left, py, plot.Right, py)
		}
		val := yMax * frac
		label := formatChartYTick(val, a.chartMetric)
		lblRect := rect{Left: cr.Left + s(4), Top: py - s(9), Right: plot.Left - s(6), Bottom: py + s(9)}
		procSetTextColor.Call(memDC, uintptr(rgb(84, 94, 108)))
		drawTextClipped(memDC, label, lblRect, dtRight|dtVCenter|dtSingleLine|dtNoPrefix)
	}

	// 2. Draw vertical gridlines & X-axis timestamp labels
	xTicks := int(plotW / s(105))
	if xTicks < 3 {
		xTicks = 3
	}
	if xTicks > 8 {
		xTicks = 8
	}
	multiDay := series.MaxTime.Sub(series.MinTime) >= 24*time.Hour
	for i := 0; i <= xTicks; i++ {
		frac := float64(i) / float64(xTicks)
		px := plot.Left + int32(math.Round(frac*float64(plotW)))
		if i > 0 && i < xTicks {
			gdiLine(memDC, px, plot.Top, px, plot.Bottom)
		}
		ts := series.AxisXToTime(viewStart + frac*viewSpan).Local()
		lbl := ts.Format("15:04:05")
		if multiDay {
			lbl = ts.Format("01-02 15:04")
		}
		lblRect := rect{Left: px - s(46), Top: plot.Bottom + s(6), Right: px + s(46), Bottom: cr.Bottom - s(4)}
		if lblRect.Left < cr.Left+s(4) {
			lblRect.Left = cr.Left + s(4)
		}
		if lblRect.Right > cr.Right-s(4) {
			lblRect.Right = cr.Right - s(4)
		}
		procSetTextColor.Call(memDC, uintptr(rgb(84, 94, 108)))
		drawTextClipped(memDC, lbl, lblRect, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
	}

	// 3. Draw clipped plot contents (compressed gap bands + data bars/lines)
	procSaveDC.Call(memDC)
	procIntersectClipRect.Call(memDC, uintptr(plot.Left), uintptr(plot.Top), uintptr(plot.Right+1), uintptr(plot.Bottom+1))

	// 3a. Compressed idle gap markers (> 60s)
	lastBadgeRight := int32(-10000)
	for _, gap := range series.Gaps {
		if gap.EndAxisX < viewStart || gap.StartAxisX > viewEnd {
			continue
		}
		gx0 := xToPx(gap.StartAxisX)
		gx1 := xToPx(gap.EndAxisX)
		if gx1-gx0 < s(8) {
			mid := (gx0 + gx1) / 2
			gx0 = mid - s(4)
			gx1 = mid + s(4)
		}
		band := rect{Left: gx0, Top: plot.Top, Right: gx1, Bottom: plot.Bottom}
		procFillRect.Call(memDC, uintptr(unsafe.Pointer(&band)), brGapBand)

		procSelectObject.Call(memDC, penGapDash)
		gdiLine(memDC, gx0, plot.Top, gx0, plot.Bottom)
		gdiLine(memDC, gx1, plot.Top, gx1, plot.Bottom)

		// Badge with skipped duration if it fits without overlapping previous badge
		badgeText := "// +" + monitor.FormatGapDuration(gap.Duration)
		badgeW := s(66)
		midX := (gx0 + gx1) / 2
		bx0 := midX - badgeW/2
		if bx0 < plot.Left+s(2) {
			bx0 = plot.Left + s(2)
		}
		if bx0+badgeW > plot.Right-s(2) {
			bx0 = plot.Right - s(2) - badgeW
		}
		if bx0 > lastBadgeRight+s(4) {
			badgeRect := rect{Left: bx0, Top: plot.Top + s(4), Right: bx0 + badgeW, Bottom: plot.Top + s(21)}
			procFillRect.Call(memDC, uintptr(unsafe.Pointer(&badgeRect)), brGapBadge)
			procFrameRect.Call(memDC, uintptr(unsafe.Pointer(&badgeRect)), brGapBorder)
			procSetTextColor.Call(memDC, uintptr(rgb(138, 86, 12)))
			drawTextClipped(memDC, badgeText, badgeRect, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
			lastBadgeRight = badgeRect.Right
		}
	}

	// 3b. Render telemetry series: crisp paired bars when zoomed in, max-preserving spike + polyline when zoomed out.
	visibleCount := 0
	for _, pt := range series.Points {
		if pt.AxisX >= viewStart && pt.AxisX <= viewEnd {
			visibleCount++
		}
	}

	pxPerPoint := float64(plotW) / math.Max(1.0, float64(visibleCount))
	if visibleCount <= 160 && pxPerPoint >= float64(s(4)) {
		barTotalW := int32(math.Min(float64(s(16)), math.Max(float64(s(3)), pxPerPoint*0.72)))
		for _, pt := range series.Points {
			if pt.AxisX < viewStart || pt.AxisX > viewEnd {
				continue
			}
			cx := xToPx(pt.AxisX)
			rv := pt.ReadValue(a.chartMetric)
			wv := pt.WriteValue(a.chartMetric)

			if showRead && showWrite {
				halfW := barTotalW / 2
				if halfW < 2 {
					halfW = 2
				}
				if rv > 0 {
					rRect := rect{Left: cx - halfW, Top: valToPy(rv), Right: cx, Bottom: plot.Bottom}
					procFillRect.Call(memDC, uintptr(unsafe.Pointer(&rRect)), brRead)
				}
				if wv > 0 {
					wRect := rect{Left: cx, Top: valToPy(wv), Right: cx + halfW, Bottom: plot.Bottom}
					procFillRect.Call(memDC, uintptr(unsafe.Pointer(&wRect)), brWrite)
				}
			} else if showRead && rv > 0 {
				halfW := barTotalW / 2
				if halfW < 2 {
					halfW = 2
				}
				rRect := rect{Left: cx - halfW, Top: valToPy(rv), Right: cx + halfW, Bottom: plot.Bottom}
				procFillRect.Call(memDC, uintptr(unsafe.Pointer(&rRect)), brRead)
			} else if showWrite && wv > 0 {
				halfW := barTotalW / 2
				if halfW < 2 {
					halfW = 2
				}
				wRect := rect{Left: cx - halfW, Top: valToPy(wv), Right: cx + halfW, Bottom: plot.Bottom}
				procFillRect.Call(memDC, uintptr(unsafe.Pointer(&wRect)), brWrite)
			}
		}
	} else {
		// High-density mode: bin by pixel column taking MAX so narrow I/O spikes are preserved accurately.
		bins := int(plotW) + 1
		maxR := make([]float64, bins)
		maxW := make([]float64, bins)
		hasData := make([]bool, bins)

		for _, pt := range series.Points {
			if pt.AxisX < viewStart || pt.AxisX > viewEnd {
				continue
			}
			bx := int(xToPx(pt.AxisX) - plot.Left)
			if bx < 0 {
				bx = 0
			}
			if bx >= bins {
				bx = bins - 1
			}
			hasData[bx] = true
			if rv := pt.ReadValue(a.chartMetric); rv > maxR[bx] {
				maxR[bx] = rv
			}
			if wv := pt.WriteValue(a.chartMetric); wv > maxW[bx] {
				maxW[bx] = wv
			}
		}

		// Soft vertical drop spikes first
		if showRead {
			procSelectObject.Call(memDC, penReadSpike)
			for bx := 0; bx < bins; bx++ {
				if hasData[bx] && maxR[bx] > 0 {
					px := plot.Left + int32(bx)
					gdiLine(memDC, px, plot.Bottom, px, valToPy(maxR[bx]))
				}
			}
		}
		if showWrite {
			procSelectObject.Call(memDC, penWriteSpike)
			for bx := 0; bx < bins; bx++ {
				if hasData[bx] && maxW[bx] > 0 {
					px := plot.Left + int32(bx)
					gdiLine(memDC, px, plot.Bottom, px, valToPy(maxW[bx]))
				}
			}
		}

		// Crisp 2px top envelope lines
		drawEnvelope := func(pen uintptr, vals []float64) {
			procSelectObject.Call(memDC, pen)
			started := false
			lastBX := -100
			for bx := 0; bx < bins; bx++ {
				if !hasData[bx] {
					continue
				}
				px := plot.Left + int32(bx)
				py := valToPy(vals[bx])
				if !started || bx-lastBX > int(s(14)) {
					procMoveToEx.Call(memDC, uintptr(px), uintptr(py), 0)
					started = true
				} else {
					procLineTo.Call(memDC, uintptr(px), uintptr(py))
				}
				lastBX = bx
			}
		}
		if showRead {
			drawEnvelope(penReadLine, maxR)
		}
		if showWrite {
			drawEnvelope(penWriteLine, maxW)
		}
	}

	procRestoreDC.Call(memDC, ^uintptr(0)) // RestoreDC(dc, -1)

	// 4. Crisp X and Y axes
	procSelectObject.Call(memDC, penAxis)
	gdiLine(memDC, plot.Left, plot.Top, plot.Left, plot.Bottom)
	gdiLine(memDC, plot.Left, plot.Bottom, plot.Right, plot.Bottom)

	// 5. Interactive hover crosshair & tooltip card
	if a.chartHover.active && !a.chartDrag.dragging &&
		a.chartHover.mouseX >= plot.Left && a.chartHover.mouseX <= plot.Right &&
		a.chartHover.mouseY >= plot.Top && a.chartHover.mouseY <= plot.Bottom {

		bestIdx := -1
		bestDist := int32(1 << 30)
		for i, pt := range series.Points {
			if pt.AxisX < viewStart || pt.AxisX > viewEnd {
				continue
			}
			px := xToPx(pt.AxisX)
			d := px - a.chartHover.mouseX
			if d < 0 {
				d = -d
			}
			if d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}

		if bestIdx >= 0 && bestDist <= s(36) {
			pt := series.Points[bestIdx]
			px := xToPx(pt.AxisX)

			procSelectObject.Call(memDC, penCrosshair)
			gdiLine(memDC, px, plot.Top, px, plot.Bottom)

			// Highlight dots on hovered values
			dotR := s(3)
			if showRead && pt.ReadValue(a.chartMetric) > 0 {
				py := valToPy(pt.ReadValue(a.chartMetric))
				dr := rect{Left: px - dotR, Top: py - dotR, Right: px + dotR + 1, Bottom: py + dotR + 1}
				procFillRect.Call(memDC, uintptr(unsafe.Pointer(&dr)), brRead)
			}
			if showWrite && pt.WriteValue(a.chartMetric) > 0 {
				py := valToPy(pt.WriteValue(a.chartMetric))
				dr := rect{Left: px - dotR, Top: py - dotR, Right: px + dotR + 1, Bottom: py + dotR + 1}
				procFillRect.Call(memDC, uintptr(unsafe.Pointer(&dr)), brWrite)
			}

			a.drawChartTooltip(memDC, plot, px, a.chartHover.mouseY, pt, brTipBg, brTipBorder)
		}
	}

	procSelectObject.Call(memDC, oldPen)
	procSelectObject.Call(memDC, oldFont)
	procBitBlt.Call(hdcRaw, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}

func (a *appWindow) drawChartLegend(dc uintptr, cr rect, brRead, brWrite, brGapBadge, brGapBorder uintptr) {
	s := a.scale
	oldFont, _, _ := procSelectObject.Call(dc, uintptr(a.fontSmall))
	defer procSelectObject.Call(dc, oldFont)

	x := cr.Left + s(12)
	y := cr.Top + s(8)
	boxS := s(11)

	if a.chartDir == monitor.DirBoth || a.chartDir == monitor.DirRead {
		rBox := rect{Left: x, Top: y + s(2), Right: x + boxS, Bottom: y + s(2) + boxS}
		procFillRect.Call(dc, uintptr(unsafe.Pointer(&rBox)), brRead)
		x += boxS + s(5)
		procSetTextColor.Call(dc, uintptr(rgb(21, 101, 192)))
		drawTextClipped(dc, "Чтение", rect{Left: x, Top: y, Right: x + s(56), Bottom: y + s(18)}, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
		x += s(58)
	}

	if a.chartDir == monitor.DirBoth || a.chartDir == monitor.DirWrite {
		wBox := rect{Left: x, Top: y + s(2), Right: x + boxS, Bottom: y + s(2) + boxS}
		procFillRect.Call(dc, uintptr(unsafe.Pointer(&wBox)), brWrite)
		x += boxS + s(5)
		procSetTextColor.Call(dc, uintptr(rgb(230, 81, 0)))
		drawTextClipped(dc, "Запись", rect{Left: x, Top: y, Right: x + s(56), Bottom: y + s(18)}, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
		x += s(60)
	}

	if a.chartSeries.CompressGaps && len(a.chartSeries.Gaps) > 0 {
		gBox := rect{Left: x, Top: y + s(2), Right: x + boxS, Bottom: y + s(2) + boxS}
		procFillRect.Call(dc, uintptr(unsafe.Pointer(&gBox)), brGapBadge)
		procFrameRect.Call(dc, uintptr(unsafe.Pointer(&gBox)), brGapBorder)
		x += boxS + s(5)
		procSetTextColor.Call(dc, uintptr(rgb(138, 86, 12)))
		gapTxt := fmt.Sprintf("Сжато разрывов: %d (> 60с)", len(a.chartSeries.Gaps))
		drawTextClipped(dc, gapTxt, rect{Left: x, Top: y, Right: x + s(185), Bottom: y + s(18)}, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
		x += s(188)
	}

	// Right-aligned filtered totals summary
	if len(a.chartSeries.Points) > 0 {
		summary := fmt.Sprintf("Отфильтровано: Чт %s (%d ops)  |  Зап %s (%d ops)",
			collector.FormatBytes(a.chartSeries.TotalReadBytes), a.chartSeries.TotalReadOps,
			collector.FormatBytes(a.chartSeries.TotalWriteBytes), a.chartSeries.TotalWriteOps,
		)
		sumRect := rect{Left: x + s(6), Top: y, Right: cr.Right - s(12), Bottom: y + s(18)}
		if sumRect.Right > sumRect.Left+s(60) {
			procSetTextColor.Call(dc, uintptr(rgb(70, 80, 94)))
			drawTextClipped(dc, summary, sumRect, dtRight|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		}
	}
}

func (a *appWindow) drawChartTooltip(dc uintptr, plot rect, anchorX, anchorY int32, pt monitor.ChartPoint, brBg, brBorder uintptr) {
	s := a.scale
	lines := make([]struct {
		text  string
		color uint32
		bold  bool
	}, 0, 6)

	lines = append(lines,
		struct {
			text  string
			color uint32
			bold  bool
		}{pt.Time.Local().Format("2006-01-02 15:04:05"), rgb(30, 38, 48), true},
		struct {
			text  string
			color uint32
			bold  bool
		}{fmt.Sprintf("Чтение: %s  (%d ops)", collector.FormatBytes(pt.ReadBytes), pt.ReadOps), rgb(21, 101, 192), false},
		struct {
			text  string
			color uint32
			bold  bool
		}{fmt.Sprintf("Запись: %s  (%d ops)", collector.FormatBytes(pt.WriteBytes), pt.WriteOps), rgb(210, 74, 0), false},
	)
	for _, tp := range pt.TopProcs {
		lines = append(lines, struct {
			text  string
			color uint32
			bold  bool
		}{"• " + tp, rgb(64, 74, 88), false})
	}

	lineH := s(17)
	pad := s(8)
	boxW := s(260)
	boxH := pad*2 + int32(len(lines))*lineH

	bx := anchorX + s(14)
	if bx+boxW > plot.Right-s(4) {
		bx = anchorX - s(14) - boxW
	}
	if bx < plot.Left+s(4) {
		bx = plot.Left + s(4)
	}

	by := anchorY - boxH/2
	if by < plot.Top+s(4) {
		by = plot.Top + s(4)
	}
	if by+boxH > plot.Bottom-s(4) {
		by = plot.Bottom - s(4) - boxH
	}

	tipRect := rect{Left: bx, Top: by, Right: bx + boxW, Bottom: by + boxH}
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&tipRect)), brBg)
	procFrameRect.Call(dc, uintptr(unsafe.Pointer(&tipRect)), brBorder)

	ly := by + pad
	for _, ln := range lines {
		font := a.fontSmall
		if ln.bold {
			font = a.fontSmallBold
		}
		oldFont, _, _ := procSelectObject.Call(dc, uintptr(font))
		procSetTextColor.Call(dc, uintptr(ln.color))
		lr := rect{Left: bx + pad, Top: ly, Right: bx + boxW - pad, Bottom: ly + lineH}
		drawTextClipped(dc, ln.text, lr, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		procSelectObject.Call(dc, oldFont)
		ly += lineH
	}
}

func gdiLine(dc uintptr, x1, y1, x2, y2 int32) {
	procMoveToEx.Call(dc, uintptr(x1), uintptr(y1), 0)
	procLineTo.Call(dc, uintptr(x2), uintptr(y2))
}

func drawTextClipped(dc uintptr, text string, r rect, flags uintptr) {
	ptr := mustUTF16Ptr(text)
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(ptr)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags)
	runtime.KeepAlive(ptr)
}

func niceAxisMax(maxVal float64, metric monitor.ChartMetric) float64 {
	if maxVal <= 0 {
		if metric == monitor.MetricOps {
			return 4
		}
		return 4096
	}
	if metric == monitor.MetricOps {
		if maxVal <= 4 {
			return 4
		}
		exp := math.Pow(10, math.Floor(math.Log10(maxVal)))
		norm := maxVal / exp
		switch {
		case norm <= 1.2:
			return 1.2 * exp
		case norm <= 2.0:
			return 2.0 * exp
		case norm <= 4.0:
			return 4.0 * exp
		case norm <= 5.0:
			return 5.0 * exp
		case norm <= 8.0:
			return 8.0 * exp
		default:
			return 10.0 * exp
		}
	}

	// Binary-friendly steps for bytes so ticks read cleanly in B / KiB / MiB / GiB.
	const (
		kib = 1024.0
		mib = 1024.0 * 1024.0
		gib = 1024.0 * 1024.0 * 1024.0
	)
	unit := 1.0
	switch {
	case maxVal >= gib:
		unit = gib
	case maxVal >= mib:
		unit = mib
	case maxVal >= kib:
		unit = kib
	}
	scaled := maxVal / unit
	exp := math.Pow(10, math.Floor(math.Log10(math.Max(1.0, scaled))))
	norm := scaled / exp
	var mult float64
	switch {
	case norm <= 1.0:
		mult = 1.0
	case norm <= 2.0:
		mult = 2.0
	case norm <= 4.0:
		mult = 4.0
	case norm <= 5.0:
		mult = 5.0
	case norm <= 8.0:
		mult = 8.0
	default:
		mult = 10.0
	}
	return mult * exp * unit
}

func formatChartYTick(val float64, metric monitor.ChartMetric) string {
	if val <= 0.001 {
		return "0"
	}
	if metric == monitor.MetricOps {
		if val >= 10000 {
			return fmt.Sprintf("%.1fk", val/1000.0)
		}
		return fmt.Sprintf("%.0f", math.Round(val))
	}
	return collector.FormatBytes(uint64(math.Round(val)))
}
