package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	outPath := "assets/disk-monitor.ico"
	if len(os.Args) > 1 {
		outPath = os.Args[1]
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir: %v\n", err)
		os.Exit(1)
	}

	sizes := []int{256, 48, 32, 16}
	pngFrames := make([][]byte, 0, len(sizes))

	for _, sz := range sizes {
		img := renderDiskIcon(sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			fmt.Fprintf(os.Stderr, "encode png %d: %v\n", sz, err)
			os.Exit(1)
		}
		pngFrames = append(pngFrames, buf.Bytes())
	}

	icoBytes := buildICO(sizes, pngFrames)
	if err := os.WriteFile(outPath, icoBytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write ico: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Generated %s (%d bytes, %d sizes)\n", outPath, len(icoBytes), len(sizes))
}

func renderDiskIcon(size int) *image.NRGBA {
	const ss = 4 // 4x4 supersampling for crisp anti-aliasing down to 16x16
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := (float64(px) + (float64(sx)+0.5)/float64(ss)) / float64(size)
					v := (float64(py) + (float64(sy)+0.5)/float64(ss)) / float64(size)
					r, g, b, a := samplePixel(u, v)
					rSum += r * a
					gSum += g * a
					bSum += b * a
					aSum += a
				}
			}
			samples := float64(ss * ss)
			a := aSum / samples
			if a <= 0.0001 {
				img.SetNRGBA(px, py, color.NRGBA{0, 0, 0, 0})
				continue
			}
			r := clampByte(rSum / aSum)
			g := clampByte(gSum / aSum)
			b := clampByte(bSum / aSum)
			img.SetNRGBA(px, py, color.NRGBA{R: r, G: g, B: b, A: clampByte(a * 255)})
		}
	}
	return img
}

// samplePixel evaluates a vector-style hard drive + activity LED icon in normalized [0..1] coordinates.
func samplePixel(x, y float64) (r, g, b, a float64) {
	// Outer drive body rounded rectangle
	bodySDF := roundedRectSDF(x-0.5, y-0.5, 0.36, 0.42, 0.09)
	if bodySDF > 0.015 {
		return 0, 0, 0, 0
	}

	// Subtle drop shadow around outer edge
	if bodySDF > 0 {
		shadowAlpha := math.Max(0, 1-bodySDF/0.015) * 0.25
		return 10, 18, 30, shadowAlpha
	}

	// Metallic dark slate drive chassis gradient
	t := clamp01((y - 0.08) / 0.84)
	r = lerp(52, 28, t)
	g = lerp(68, 39, t)
	b = lerp(90, 56, t)
	a = 1.0

	// Subtle outer rim highlight
	if bodySDF > -0.025 {
		rim := clamp01((bodySDF + 0.025) / 0.025)
		r = lerp(r, 125, rim*0.65)
		g = lerp(g, 152, rim*0.65)
		b = lerp(b, 184, rim*0.65)
	}

	// Corner mounting screws
	for _, sc := range [][2]float64{{0.21, 0.15}, {0.79, 0.15}, {0.21, 0.70}, {0.79, 0.70}} {
		d := math.Hypot(x-sc[0], y-sc[1])
		if d < 0.024 {
			r, g, b = 155, 174, 198
			if d < 0.010 {
				r, g, b = 60, 76, 98
			}
		}
	}

	// Metallic disk platter centered in upper area
	cx, cy := 0.50, 0.41
	pd := math.Hypot(x-cx, y-cy)
	if pd < 0.255 {
		// Recessed platter bay ring
		r, g, b = 20, 29, 43
	}
	if pd < 0.235 {
		// Brushed aluminum platter with diagonal sheen
		angle := math.Atan2(y-cy, x-cx)
		sheen := 0.5 + 0.5*math.Cos(2*(angle-0.65))
		radial := clamp01(pd / 0.235)
		base := lerp(170, 232, sheen*0.7+radial*0.2)
		r = base * 0.90
		g = base * 0.96
		b = math.Min(255, base*1.04)

		// Concentric data tracks
		if pd > 0.115 && pd < 0.215 {
			ring := math.Abs(math.Sin(pd * 120))
			if ring > 0.92 {
				r *= 0.92
				g *= 0.94
				b *= 0.97
			}
		}
	}

	// Platter hub / spindle
	if pd < 0.088 {
		r, g, b = 46, 62, 84
	}
	if pd < 0.060 {
		r, g, b = 215, 228, 242
	}
	if pd < 0.028 {
		r, g, b = 30, 41, 59
	}

	// Read/write actuator arm pointing from bottom-left toward platter
	armDist := segmentDist(x, y, 0.26, 0.65, 0.43, 0.49)
	if armDist < 0.026 {
		r, g, b = 230, 238, 248
		if armDist > 0.017 {
			r, g, b = 95, 115, 140
		}
	}
	if math.Hypot(x-0.26, y-0.65) < 0.044 {
		r, g, b = 175, 194, 216
		if math.Hypot(x-0.26, y-0.65) < 0.020 {
			r, g, b = 45, 58, 78
		}
	}

	// Lower front bezel bar
	bezelSDF := roundedRectSDF(x-0.5, y-0.81, 0.30, 0.068, 0.03)
	if bezelSDF < 0 {
		r, g, b = 19, 27, 40
		if bezelSDF > -0.012 {
			r, g, b = 64, 84, 110
		}
	}

	// Activity indicator LEDs on bezel (green = read, cyan = write) + subtle horizontal activity bars
	// Left LED (bright emerald green)
	dGreen := math.Hypot(x-0.28, y-0.81)
	if dGreen < 0.055 {
		glow := clamp01(1 - dGreen/0.055)
		r = lerp(r, 34, glow*0.45)
		g = lerp(g, 211, glow*0.55)
		b = lerp(b, 120, glow*0.45)
	}
	if dGreen < 0.028 {
		r, g, b = 52, 240, 132
	}

	// Second LED (bright cyan/blue)
	dCyan := math.Hypot(x-0.37, y-0.81)
	if dCyan < 0.052 {
		glow := clamp01(1 - dCyan/0.052)
		r = lerp(r, 56, glow*0.45)
		g = lerp(g, 189, glow*0.55)
		b = lerp(b, 248, glow*0.55)
	}
	if dCyan < 0.026 {
		r, g, b = 56, 205, 255
	}

	// Activity bars on right side of bezel (telemetry motif)
	barSpecs := []struct {
		cx, halfH float64
		cr, cg, cb float64
	}{
		{0.56, 0.022, 52, 224, 132},
		{0.62, 0.036, 56, 198, 250},
		{0.68, 0.018, 52, 224, 132},
		{0.74, 0.030, 56, 198, 250},
	}
	for _, bs := range barSpecs {
		if math.Abs(x-bs.cx) < 0.018 && math.Abs(y-0.81) < bs.halfH {
			r, g, b = bs.cr, bs.cg, bs.cb
		}
	}

	return r, g, b, a
}

func roundedRectSDF(x, y, hx, hy, rad float64) float64 {
	qx := math.Abs(x) - (hx - rad)
	qy := math.Abs(y) - (hy - rad)
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - rad
}

func segmentDist(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	c1 := vx*wx + vy*wy
	if c1 <= 0 {
		return math.Hypot(px-ax, py-ay)
	}
	c2 := vx*vx + vy*vy
	if c2 <= c1 {
		return math.Hypot(px-bx, py-by)
	}
	t := c1 / c2
	return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
func clamp01(v float64) float64    { return math.Max(0, math.Min(1, v)) }

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func buildICO(sizes []int, frames [][]byte) []byte {
	var out bytes.Buffer
	// ICONDIR header (6 bytes)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))            // reserved
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))            // type = 1 (ICO)
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(frames)))  // count

	offset := uint32(6 + 16*len(frames))
	for i, sz := range sizes {
		dim := uint8(sz)
		if sz >= 256 {
			dim = 0 // 0 represents 256px in ICO directory entry
		}
		_ = out.WriteByte(dim)                                           // width
		_ = out.WriteByte(dim)                                           // height
		_ = out.WriteByte(0)                                             // color palette
		_ = out.WriteByte(0)                                             // reserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))           // color planes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32))          // bits per pixel
		_ = binary.Write(&out, binary.LittleEndian, uint32(len(frames[i]))) // bytes in resource
		_ = binary.Write(&out, binary.LittleEndian, offset)              // image offset
		offset += uint32(len(frames[i]))
	}
	for _, f := range frames {
		_, _ = out.Write(f)
	}
	return out.Bytes()
}
