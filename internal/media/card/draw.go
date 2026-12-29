package card

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	xdraw "golang.org/x/image/draw"
)

func fillRect(dst *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func fillRectAlpha(dst *image.RGBA, r image.Rectangle, c color.RGBA, alpha float64) {
	r = r.Intersect(dst.Bounds())
	if r.Empty() || alpha <= 0 {
		return
	}
	alpha = min(1, alpha)
	inv := 1 - alpha
	minX := dst.Bounds().Min.X
	minY := dst.Bounds().Min.Y
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := (y - minY) * dst.Stride
		for x := r.Min.X; x < r.Max.X; x++ {
			off := row + (x-minX)*4
			dst.Pix[off] = uint8(float64(dst.Pix[off])*inv + float64(c.R)*alpha)
			dst.Pix[off+1] = uint8(float64(dst.Pix[off+1])*inv + float64(c.G)*alpha)
			dst.Pix[off+2] = uint8(float64(dst.Pix[off+2])*inv + float64(c.B)*alpha)
			dst.Pix[off+3] = 255
		}
	}
}

// drawRadialGlow blends a smooth atmospheric radial glow anchored at (cx, cy)
// with cubic falloff so it fades seamlessly into the pitch-black canvas.
func drawRadialGlow(dst *image.RGBA, cx, cy, radius float64, c color.RGBA, peakAlpha float64) {
	if radius <= 0 || peakAlpha <= 0 {
		return
	}
	b := dst.Bounds()
	minX := max(b.Min.X, int(math.Floor(cx-radius)))
	maxX := min(b.Max.X, int(math.Ceil(cx+radius)))
	minY := max(b.Min.Y, int(math.Floor(cy-radius)))
	maxY := min(b.Max.Y, int(math.Ceil(cy+radius)))
	invR := 1.0 / radius
	for y := minY; y < maxY; y++ {
		dy := (float64(y) + 0.5 - cy) * invR
		dy2 := dy * dy
		if dy2 >= 1.0 {
			continue
		}
		row := (y - b.Min.Y) * dst.Stride
		for x := minX; x < maxX; x++ {
			dx := (float64(x) + 0.5 - cx) * invR
			d2 := dx*dx + dy2
			if d2 >= 1.0 {
				continue
			}
			t := 1.0 - math.Sqrt(d2)
			a := peakAlpha * t * t * (3.0 - 2.0*t) // smoothstep falloff
			if a <= 0.002 {
				continue
			}
			inv := 1.0 - a
			off := row + (x-b.Min.X)*4
			dst.Pix[off] = uint8(float64(dst.Pix[off])*inv + float64(c.R)*a)
			dst.Pix[off+1] = uint8(float64(dst.Pix[off+1])*inv + float64(c.G)*a)
			dst.Pix[off+2] = uint8(float64(dst.Pix[off+2])*inv + float64(c.B)*a)
			dst.Pix[off+3] = 255
		}
	}
}

// drawTopRightRadialGlow renders the signature @zenit.hosting top-right radial
// crimson atmosphere (and a subtle bottom-left counterpart on tall 9:16 Reels).
func drawTopRightRadialGlow(dst *image.RGBA, accent color.RGBA, isTall bool) {
	b := dst.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	maxDim := max(w, h)
	drawRadialGlow(dst, w*0.92, h*0.04, maxDim*0.66, accent, 0.24)
	if isTall {
		drawRadialGlow(dst, w*0.06, h*0.96, maxDim*0.50, accent, 0.12)
	}
}

// drawHairline draws a crisp 1px horizontal divider rule.
func drawHairline(dst *image.RGBA, x1, x2, y int, c color.RGBA) {
	if x2 <= x1 {
		return
	}
	fillRect(dst, image.Rect(x1, y, x2, y+1), c)
}

func roundedRectSDF(px, py float64, r image.Rectangle, radius float64) float64 {
	minX := float64(r.Min.X)
	minY := float64(r.Min.Y)
	maxX := float64(r.Max.X)
	maxY := float64(r.Max.Y)
	hw := (maxX - minX) / 2.0
	hh := (maxY - minY) / 2.0
	rad := min(radius, min(hw, hh))

	cx := minX + hw
	cy := minY + hh
	qx := math.Abs(px-cx) - (hw - rad)
	qy := math.Abs(py-cy) - (hh - rad)
	dx := max(qx, 0)
	dy := max(qy, 0)
	return math.Hypot(dx, dy) + min(max(qx, qy), 0) - rad
}

func fillRoundedRect(dst *image.RGBA, r image.Rectangle, radius float64, c color.RGBA, alpha float64) {
	clipped := r.Intersect(dst.Bounds())
	if clipped.Empty() || alpha <= 0 {
		return
	}
	alpha = min(1, alpha)
	rad := int(math.Ceil(min(radius, min(float64(r.Dx())/2.0, float64(r.Dy())/2.0))))
	if rad <= 0 {
		if alpha >= 1.0 {
			fillRect(dst, clipped, c)
		} else {
			fillRectAlpha(dst, clipped, c, alpha)
		}
		return
	}
	fillBand := func(band image.Rectangle) {
		b := band.Intersect(clipped)
		if b.Empty() {
			return
		}
		if alpha >= 1.0 {
			fillRect(dst, b, c)
		} else {
			fillRectAlpha(dst, b, c, alpha)
		}
	}
	fillBand(image.Rect(r.Min.X, r.Min.Y+rad, r.Max.X, r.Max.Y-rad))
	fillBand(image.Rect(r.Min.X+rad, r.Min.Y, r.Max.X-rad, r.Min.Y+rad))
	fillBand(image.Rect(r.Min.X+rad, r.Max.Y-rad, r.Max.X-rad, r.Max.Y))

	corners := [4]image.Rectangle{
		image.Rect(r.Min.X, r.Min.Y, r.Min.X+rad, r.Min.Y+rad),
		image.Rect(r.Max.X-rad, r.Min.Y, r.Max.X, r.Min.Y+rad),
		image.Rect(r.Min.X, r.Max.Y-rad, r.Min.X+rad, r.Max.Y),
		image.Rect(r.Max.X-rad, r.Max.Y-rad, r.Max.X, r.Max.Y),
	}
	for _, corner := range corners {
		cb := corner.Intersect(clipped)
		for y := cb.Min.Y; y < cb.Max.Y; y++ {
			for x := cb.Min.X; x < cb.Max.X; x++ {
				d := roundedRectSDF(float64(x)+0.5, float64(y)+0.5, r, radius)
				if d <= 0.5 {
					cov := max(0, min(1, 0.5-d))
					blendPixel(dst, x, y, c, alpha*cov)
				}
			}
		}
	}
}

func strokeRoundedRect(dst *image.RGBA, r image.Rectangle, radius, thickness float64, c color.RGBA, alpha float64) {
	clipped := r.Intersect(dst.Bounds())
	if clipped.Empty() || alpha <= 0 || thickness <= 0 {
		return
	}
	alpha = min(1, alpha)
	rad := int(math.Ceil(min(radius, min(float64(r.Dx())/2.0, float64(r.Dy())/2.0))))
	t := max(1, int(math.Ceil(thickness)))
	fillEdge := func(edge image.Rectangle) {
		b := edge.Intersect(clipped)
		if b.Empty() {
			return
		}
		if alpha >= 1.0 {
			fillRect(dst, b, c)
		} else {
			fillRectAlpha(dst, b, c, alpha)
		}
	}
	fillEdge(image.Rect(r.Min.X+rad, r.Min.Y, r.Max.X-rad, r.Min.Y+t))
	fillEdge(image.Rect(r.Min.X+rad, r.Max.Y-t, r.Max.X-rad, r.Max.Y))
	fillEdge(image.Rect(r.Min.X, r.Min.Y+rad, r.Min.X+t, r.Max.Y-rad))
	fillEdge(image.Rect(r.Max.X-t, r.Min.Y+rad, r.Max.X, r.Max.Y-rad))

	pad := rad + t + 1
	corners := [4]image.Rectangle{
		image.Rect(r.Min.X, r.Min.Y, r.Min.X+pad, r.Min.Y+pad),
		image.Rect(r.Max.X-pad, r.Min.Y, r.Max.X, r.Min.Y+pad),
		image.Rect(r.Min.X, r.Max.Y-pad, r.Min.X+pad, r.Max.Y),
		image.Rect(r.Max.X-pad, r.Max.Y-pad, r.Max.X, r.Max.Y),
	}
	for _, corner := range corners {
		cb := corner.Intersect(clipped)
		for y := cb.Min.Y; y < cb.Max.Y; y++ {
			for x := cb.Min.X; x < cb.Max.X; x++ {
				inTopBot := x >= r.Min.X+rad && x < r.Max.X-rad
				inLeftRight := y >= r.Min.Y+rad && y < r.Max.Y-rad
				if inTopBot || inLeftRight {
					continue
				}
				d := roundedRectSDF(float64(x)+0.5, float64(y)+0.5, r, radius)
				if d <= 0.5 && d >= -thickness-0.5 {
					outer := max(0, min(1, 0.5-d))
					inner := max(0, min(1, d+thickness+0.5))
					cov := outer * inner
					if cov > 0 {
						blendPixel(dst, x, y, c, alpha*cov)
					}
				}
			}
		}
	}
}

func drawPanel(dst *image.RGBA, r image.Rectangle, radius float64, fill, border color.RGBA) {
	fillRoundedRect(dst, r, radius, fill, 1.0)
	strokeRoundedRect(dst, r, radius, 1.0, border, 1.0)
}

func drawOutlinePill(dst *image.RGBA, r image.Rectangle, border color.RGBA) {
	rad := float64(r.Dy()) / 2.0
	strokeRoundedRect(dst, r, rad, 1.0, border, 1.0)
}

func fillCircle(dst *image.RGBA, cx, cy, radius float64, c color.RGBA) {
	minX := max(dst.Bounds().Min.X, int(math.Floor(cx-radius-1)))
	maxX := min(dst.Bounds().Max.X, int(math.Ceil(cx+radius+1)))
	minY := max(dst.Bounds().Min.Y, int(math.Floor(cy-radius-1)))
	maxY := min(dst.Bounds().Max.Y, int(math.Ceil(cy+radius+1)))
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy) - radius
			if d <= 0.5 {
				cov := max(0, min(1, 0.5-d))
				blendPixel(dst, x, y, c, cov)
			}
		}
	}
}

func drawDashedRoundedRect(dst *image.RGBA, r image.Rectangle, radius float64, c color.RGBA) {
	dash := 10
	gap := 6
	period := dash + gap
	for x := r.Min.X + int(radius); x < r.Max.X-int(radius); x++ {
		if ((x - r.Min.X) % period) < dash {
			blendPixel(dst, x, r.Min.Y, c, 0.9)
			blendPixel(dst, x, r.Max.Y-1, c, 0.9)
		}
	}
	for y := r.Min.Y + int(radius); y < r.Max.Y-int(radius); y++ {
		if ((y - r.Min.Y) % period) < dash {
			blendPixel(dst, r.Min.X, y, c, 0.9)
			blendPixel(dst, r.Max.X-1, y, c, 0.9)
		}
	}
}

func blendPixel(dst *image.RGBA, x, y int, c color.RGBA, alpha float64) {
	if !image.Pt(x, y).In(dst.Bounds()) || alpha <= 0 {
		return
	}
	alpha = min(1, alpha)
	inv := 1 - alpha
	off := (y-dst.Bounds().Min.Y)*dst.Stride + (x-dst.Bounds().Min.X)*4
	dst.Pix[off] = uint8(float64(dst.Pix[off])*inv + float64(c.R)*alpha)
	dst.Pix[off+1] = uint8(float64(dst.Pix[off+1])*inv + float64(c.G)*alpha)
	dst.Pix[off+2] = uint8(float64(dst.Pix[off+2])*inv + float64(c.B)*alpha)
	dst.Pix[off+3] = 255
}

func coverResize(src image.Image, w, h int) *image.RGBA {
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if src == nil {
		return dst
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return dst
	}
	srcRatio := float64(sw) / float64(sh)
	dstRatio := float64(w) / float64(h)
	crop := sb
	if srcRatio > dstRatio {
		newW := max(1, min(sw, int(float64(sh)*dstRatio)))
		off := (sw - newW) / 2
		crop = image.Rect(sb.Min.X+off, sb.Min.Y, sb.Min.X+off+newW, sb.Max.Y)
	} else {
		newH := max(1, min(sh, int(float64(sw)/dstRatio)))
		off := (sh - newH) / 2
		crop = image.Rect(sb.Min.X, sb.Min.Y+off, sb.Max.X, sb.Min.Y+off+newH)
	}
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Src, nil)
	return dst
}
