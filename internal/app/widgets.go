package app

import (
	"image"
	"image/color"
	"math"
	"strconv"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/odwrtw/polochon/lib/papi"
	"golang.org/x/exp/shiny/materialdesign/icons"
	"golang.org/x/image/draw"
)

// ── Shared rendering primitives ───────────────────────────────────────────────

type (
	C = layout.Context
	D = layout.Dimensions
)

// clickableLayout adds a semantic button and routes pointer activation into
// the same application actions used by keyboard navigation. The action is
// queued and runs before the next frame's layout, like key actions, so a frame
// is never drawn half with the old state and half with the new one.
func (a *App) clickableLayout(gtx C, id, label string, content layout.Widget, action func()) D {
	clickable := a.clickables[id]
	if clickable == nil {
		clickable = new(widget.Clickable)
		a.clickables[id] = clickable
	}
	if clickable.Clicked(gtx) && action != nil {
		a.pendingClick = action
		gtx.Execute(op.InvalidateCmd{})
	}
	return clickable.Layout(gtx, func(gtx C) D {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		return content(gtx)
	})
}

// fillRounded paints a rounded rectangle covering size.
func fillRounded(gtx C, size image.Point, radius unit.Dp, col color.NRGBA) {
	r := gtx.Dp(radius)
	defer clip.RRect{
		Rect: image.Rectangle{Max: size},
		NE:   r, NW: r, SE: r, SW: r,
	}.Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, col)
}

// strokeRounded paints a 1px rounded outline covering size.
func strokeRounded(gtx C, size image.Point, radius unit.Dp, col color.NRGBA) {
	r := gtx.Dp(radius)
	rr := clip.RRect{
		Rect: image.Rectangle{Max: size},
		NE:   r, NW: r, SE: r, SW: r,
	}
	defer clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(gtx.Dp(1))}.Op().Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, col)
}

// markSelected exposes D-pad focus to the semantic tree, so headless tools
// can find the focused control without a screenshot. Callers push it before
// painting the focused content, so that content becomes its semantic child, and
// pop it afterwards. A plain clip area adds no pointer handling; it clips to
// size, which callers measure from the content itself, so focused rows render
// as before (headless screenshots are pixel-identical without it). Under the
// subtitle popup the area is pushed unmarked, so the popup owns the selection.
func (a *App) markSelected(gtx C, size image.Point) clip.Stack {
	stack := clip.Rect{Max: size}.Push(gtx.Ops)
	if !a.selectionHidden {
		semantic.SelectedOp(true).Add(gtx.Ops)
	}
	return stack
}

// focusRing is inset so the outline remains within the control's bounds.
func focusRing(gtx C, size image.Point, radius unit.Dp) {
	r := gtx.Dp(radius)
	inset := gtx.Dp(dp2)
	rr := clip.RRect{Rect: image.Rect(inset, inset, size.X-inset, size.Y-inset), NE: r, NW: r, SE: r, SW: r}
	defer clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(gtx.Dp(dp2))}.Op().Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorSelectFg)
}

const (
	// Gio blends in linear light: 0xe2 keeps colorFg at 4.5:1 even over white
	// artwork. Darker values hide the fanart without improving readability.
	scrimTextAlpha = 0xe2
	scrimSegments  = 8
	// scrimFade is how far above the band the scrim eases in; the fanart
	// above it is left untouched.
	scrimFade = unit.Dp(200)
)

// scrim paints the browse preview gradient: an even band from just above
// textTop to the bottom, eased in over scrimFade above it.
// Full-screen details use the independently tuned detailScrim.
func scrim(gtx C, textTop int) {
	size := gtx.Constraints.Max
	band := min(max(textTop-gtx.Dp(dp16), 0), size.Y)
	top := max(band-gtx.Dp(scrimFade), 0)
	tint := func(a float32) color.NRGBA {
		return color.NRGBA{R: 0x08, G: 0x08, B: 0x0a, A: uint8(a + 0.5)}
	}
	paint.FillShape(gtx.Ops, tint(scrimTextAlpha), clip.Rect(image.Rect(0, band, size.X, size.Y)).Op())
	// 2t²−t⁴ leaves the fanart gently and flattens out before the band, so
	// neither edge shows as a line.
	alpha := func(i int) float32 {
		t := float32(i) / scrimSegments
		return scrimTextAlpha * t * t * (2 - t*t)
	}
	for i := range scrimSegments {
		y0, y1 := top+(band-top)*i/scrimSegments, top+(band-top)*(i+1)/scrimSegments
		if y1 <= y0 {
			continue
		}
		paintGradient(gtx, image.Rect(0, y0, size.X, y1),
			f32.Pt(0, float32(y0)), f32.Pt(0, float32(y1)),
			tint(alpha(i)), tint(alpha(i+1)))
	}
}

// detailScrim protects the full-height reading area and eases into the fanart
// beyond its edge, reaching fully clear at the window's right edge so the
// whole exposed width is used for the transition.
func detailScrim(gtx C, readingEdge int) {
	size := gtx.Constraints.Max
	readingEdge = min(max(readingEdge, 0), size.X)
	defer clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, colorDetailPanel, clip.Rect(image.Rect(0, 0, readingEdge, size.Y)).Op())
	paintDetailFeather(gtx, readingEdge, size.X-readingEdge)
}

const detailFeatherSegments = 16

// paintDetailFeather eases from the reading surface at x0 to clear over width.
// Over white artwork its perceived (sRGB) brightness follows a smoothstep, so
// it leaves the flat surface and reaches the fanart with zero slope: a ramp
// starting at full slope reads as a hard edge. Alpha is solved per segment
// because Gio blends in linear light.
func paintDetailFeather(gtx C, x0, width int) {
	if width <= 0 {
		return
	}
	panel := linearLuminance(colorDetailPanel)
	surface := float64(colorDetailPanel.A) / 255
	start := linearToSRGB(surface*panel + 1 - surface)
	tint := func(i int) color.NRGBA {
		t := float64(i) / detailFeatherSegments
		v := start + (1-start)*t*t*(3-2*t)
		c := colorDetailPanel
		c.A = uint8(255*(1-srgbToLinear(v))/(1-panel) + 0.5)
		return c
	}
	size := gtx.Constraints.Max
	for i := range detailFeatherSegments {
		xa, xb := x0+width*i/detailFeatherSegments, x0+width*(i+1)/detailFeatherSegments
		if xb <= xa {
			continue
		}
		paintGradient(gtx, image.Rect(xa, 0, xb, size.Y),
			f32.Pt(float32(xa), 0), f32.Pt(float32(xb), 0), tint(i), tint(i+1))
	}
}

// linearLuminance is the relative luminance of c's colour, ignoring alpha.
func linearLuminance(c color.NRGBA) float64 {
	return 0.2126*srgbToLinear(float64(c.R)/255) + 0.7152*srgbToLinear(float64(c.G)/255) + 0.0722*srgbToLinear(float64(c.B)/255)
}

func srgbToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func linearToSRGB(v float64) float64 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// paintGradient fills bounds with a linear gradient between from and to.
func paintGradient(gtx C, bounds image.Rectangle, from, to f32.Point, fromColor, toColor color.NRGBA) {
	paint.LinearGradientOp{Stop1: from, Stop2: to, Color1: fromColor, Color2: toColor}.Add(gtx.Ops)
	stack := clip.Rect(bounds).Push(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	stack.Pop()
}

// hairline paints a 1dp horizontal separator.
func hairline(gtx C) D {
	size := image.Point{X: gtx.Constraints.Max.X, Y: gtx.Dp(1)}
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorOutline)
	return D{Size: size}
}

// ── Text helpers ──────────────────────────────────────────────────────────────

// label renders a single styled text line.
func (a *App) label(gtx C, size unit.Sp, s string, col color.NRGBA, weight font.Weight) D {
	lbl := material.Label(a.th, size, s)
	lbl.Color = col
	if weight != 0 {
		lbl.Font.Weight = weight
	}
	lbl.MaxLines = 1
	return lbl.Layout(gtx)
}

// body renders multi-line body text.
func (a *App) body(gtx C, size unit.Sp, s string, col color.NRGBA, maxLines int) D {
	lbl := material.Label(a.th, size, s)
	lbl.Color = col
	lbl.MaxLines = maxLines
	lbl.Alignment = text.Start
	if size <= spBody {
		lbl.LineHeightScale = 1.4
	}
	return lbl.Layout(gtx)
}

// proseWidth keeps editorial descriptions near 55–70 characters per line at
// the body type size.
const proseWidth = unit.Dp(720)

// prose caps descriptions at proseWidth, independently of title and
// technical-metadata panel widths.
func (a *App) prose(gtx C, s string) D {
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(proseWidth))
	gtx.Constraints.Min.X = min(gtx.Constraints.Min.X, gtx.Constraints.Max.X)
	return a.body(gtx, spBody, s, colorFg, 0)
}

// twoTone renders "prefix" in bold accent + "rest" in the given colour on one
// line — the radix prefix highlight used across nav rows and headers.
func (a *App) twoTone(gtx C, size unit.Sp, prefix, rest string, restCol color.NRGBA, prefixCol color.NRGBA) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return a.label(gtx, size, prefix, prefixCol, font.Bold)
		}),
		layout.Flexed(1, func(gtx C) D {
			return a.label(gtx, size, rest, restCol, 0)
		}),
	)
}

// ── Poster / fanart images ────────────────────────────────────────────────────

// Cache display-sized artwork; full-size posters can otherwise evict each
// other while still visible, triggering continuous refetch and redraw.
const (
	fanartMaxWidth  = 2560
	fanartMaxHeight = 1440
)

var (
	posterMaxSize = image.Pt(800, 1200)
	// Nav rows show 44dp posters: about 2× their size at 1080p, and 1:1 at
	// the largest UI scale. A separate small texture keeps the GPU from
	// minifying a full poster without mipmaps, which shimmers while scrolling.
	rowPosterMaxSize = image.Pt(96, 144)
)

func fetchImageOp(fetchFn func() (image.Image, error), maxWidth, maxHeight int) (paint.ImageOp, error) {
	img, err := fetchFn()
	if err != nil {
		return paint.ImageOp{}, err
	}
	if img == nil {
		return paint.ImageOp{}, nil
	}
	return paint.NewImageOp(resizeArtwork(img, maxWidth, maxHeight)), nil
}

// resizeArtwork shrinks img to fit within maxWidth×maxHeight, keeping its
// aspect ratio. Smaller images are returned unchanged.
func resizeArtwork(img image.Image, maxWidth, maxHeight int) image.Image {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > maxWidth {
		height = max(1, height*maxWidth/width)
		width = maxWidth
	}
	if height > maxHeight {
		width = max(1, width*maxHeight/height)
		height = maxHeight
	}
	if width == bounds.Dx() && height == bounds.Dy() {
		return img
	}
	// A decoded JPEG is first box-averaged by a whole factor, leaving less
	// than 2× to scale.
	if src, ok := img.(*image.YCbCr); ok {
		if k := min(bounds.Dx()/width, bounds.Dy()/height); k >= 2 {
			img = boxShrinkYCbCr(src, bounds, k)
			bounds = img.Bounds()
			if bounds.Dx() == width && bounds.Dy() == height {
				return img
			}
		}
	}
	resized := image.NewRGBA(image.Rect(0, 0, width, height))
	// ApproxBiLinear samples only 4 source pixels and aliases beyond about
	// 2×; the kernel scaler widens its support when shrinking but costs
	// several times more CPU, so keep it for large reductions.
	var scaler draw.Scaler = draw.ApproxBiLinear
	if bounds.Dx() > 2*width {
		scaler = draw.BiLinear
	}
	scaler.Scale(resized, resized.Bounds(), img, bounds, draw.Src, nil)
	return resized
}

// boxShrinkYCbCr averages each k×k block of r in src into one RGBA pixel.
// The YCbCr to RGB conversion is affine up to clamping, so averaging before
// converting gives nearly the same colour as converting first, for a
// fraction of the work.
// Original posters are about 20× larger than a row poster; the kernel scaler
// spends tens of milliseconds and megabytes of scratch on them.
func boxShrinkYCbCr(src *image.YCbCr, r image.Rectangle, k int) *image.RGBA {
	// Chroma planes are subsampled by powers of two.
	var hs, vs int
	switch src.SubsampleRatio {
	case image.YCbCrSubsampleRatio422:
		hs = 1
	case image.YCbCrSubsampleRatio420:
		hs, vs = 1, 1
	case image.YCbCrSubsampleRatio440:
		vs = 1
	case image.YCbCrSubsampleRatio411:
		hs = 2
	case image.YCbCrSubsampleRatio410:
		hs, vs = 2, 1
	}
	w, h := r.Dx()/k, r.Dy()/k
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sums := make([]uint32, 3*w)
	n := uint32(k * k)
	minX, minY := src.Rect.Min.X, src.Rect.Min.Y
	for y := range h {
		clear(sums)
		for sy := r.Min.Y + y*k; sy < r.Min.Y+(y+1)*k; sy++ {
			yRow := (sy-minY)*src.YStride - minX
			cRow := ((sy>>vs)-(minY>>vs))*src.CStride - minX>>hs
			for x := range w {
				var sY, sCb, sCr uint32
				for sx := r.Min.X + x*k; sx < r.Min.X+(x+1)*k; sx++ {
					ci := cRow + sx>>hs
					sY += uint32(src.Y[yRow+sx])
					sCb += uint32(src.Cb[ci])
					sCr += uint32(src.Cr[ci])
				}
				sums[3*x] += sY
				sums[3*x+1] += sCb
				sums[3*x+2] += sCr
			}
		}
		row := dst.Pix[y*dst.Stride:]
		for x := range w {
			cr, cg, cb := color.YCbCrToRGB(uint8((sums[3*x]+n/2)/n), uint8((sums[3*x+1]+n/2)/n), uint8((sums[3*x+2]+n/2)/n))
			row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = cr, cg, cb, 0xff
		}
	}
	return dst
}

// fetchArtwork keeps failures visible in the log even though the cache resolves
// them to empty images. Do not log request URLs, which may contain credentials.
func (a *App) fetchArtwork(cache *asyncCache[paint.ImageOp], cacheKey string, fetchFn func() (image.Image, error), maxWidth, maxHeight int) {
	cache.fetch(cacheKey, func() (paint.ImageOp, error) {
		img, err := fetchImageOp(fetchFn, maxWidth, maxHeight)
		if err != nil {
			a.logArtworkError(cacheKey, err)
		}
		return img, err
	})
}

func (a *App) logArtworkError(cacheKey string, err error) {
	if a.client != nil && a.client.log != nil {
		a.client.log.Warn("failed to load artwork", "key", cacheKey, "error", artworkLogReason(err))
	}
}

// scheduleArtworkRetry redraws when a visible transient failure may be
// retried; nothing else would wake an idle TV UI to fetch it again.
func (a *App) scheduleArtworkRetry(gtx C, cache *asyncCache[paint.ImageOp], cacheKey string) {
	if at, ok := cache.retryAt(cacheKey); ok {
		gtx.Execute(op.InvalidateCmd{At: at})
	}
}

// posterImage renders a 2:3 poster at the given width, asynchronously fetching
// it on first use. A placeholder surface is drawn while loading or on failure.
// maxSize bounds the cached texture; keys must differ between sizes.
func (a *App) posterImage(gtx C, cache *asyncCache[paint.ImageOp], cacheKey string, fetchFn func() (image.Image, error), width, radius unit.Dp, maxSize image.Point) D {
	w := gtx.Dp(width)
	size := image.Pt(w, w*3/2)

	gtx2 := gtx
	gtx2.Constraints = layout.Exact(size)

	img, ok := cache.get(cacheKey)
	if !ok {
		a.fetchArtwork(cache, cacheKey, fetchFn, maxSize.X, maxSize.Y)
	}
	a.scheduleArtworkRetry(gtx, cache, cacheKey)
	defer clip.RRect{
		Rect: image.Rectangle{Max: size},
		NE:   gtx.Dp(radius), NW: gtx.Dp(radius), SE: gtx.Dp(radius), SW: gtx.Dp(radius),
	}.Push(gtx.Ops).Pop()
	if ok && img.Size().X != 0 && img.Size().Y != 0 {
		return widget.Image{
			Src:      img,
			Fit:      widget.Cover,
			Position: layout.Center,
		}.Layout(gtx2)
	}
	posterPlaceholder(gtx, size)
	return D{Size: size}
}

// posterPlaceholder marks where a poster belongs while it loads, or when the
// title has none; a large plain box reads as broken. Nav-row posters stay
// plain: an icon that small is only a smudge.
func posterPlaceholder(gtx C, size image.Point) {
	paint.Fill(gtx.Ops, colorSurface2)
	if size.X < gtx.Dp(posterPlaceholderMinWidth) {
		return
	}
	side := size.X / 3
	defer op.Offset(image.Pt((size.X-side)/2, (size.Y-side)/2)).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(image.Pt(side, side))
	posterPlaceholderIcon.Layout(gtx, colorOutline)
}

// fanart renders a full-bleed cover image filling the constraints. It shares
// the catalog backdrop's cache entry.
func (a *App) fanart(gtx C, cacheKey string, fetchFn func() (image.Image, error)) D {
	if bd, ok := a.backdrops.get(cacheKey); ok {
		if img := bd.sharp; img.Size().X != 0 && img.Size().Y != 0 {
			widget.Image{
				Src:      img,
				Fit:      widget.Cover,
				Position: layout.Center,
			}.Layout(gtx)
		}
		if at, ok := a.backdrops.retryAt(cacheKey); ok {
			gtx.Execute(op.InvalidateCmd{At: at})
		}
		return D{Size: gtx.Constraints.Max}
	}
	a.fetchBackdrop(cacheKey, fetchFn)
	return D{Size: gtx.Constraints.Max}
}

// Preview and detail share full-size poster cache keys; nav rows use small
// "row" keys for the same files (see rowPosterMaxSize).
func (a *App) movieThumb(gtx C, id string, width, radius unit.Dp) D {
	return a.posterImage(gtx, a.images, "thumb:"+id, a.movieThumbFile(id), width, radius, posterMaxSize)
}

func (a *App) showPoster(gtx C, id string, width, radius unit.Dp) D {
	return a.posterImage(gtx, a.images, "poster:"+id, a.showPosterFile(id), width, radius, posterMaxSize)
}

func (a *App) movieThumbFile(id string) func() (image.Image, error) {
	return func() (image.Image, error) {
		return a.client.fetchMovieImage(id, func(m *papi.Movie) *papi.File { return m.ThumbFile })
	}
}

func (a *App) showPosterFile(id string) func() (image.Image, error) {
	return func() (image.Image, error) {
		return a.client.fetchShowImage(id, func(s *papi.Show) *papi.File { return s.PosterFile })
	}
}

func (a *App) movieFanart(gtx C, id string) D {
	key, fetchFn := a.fanartSource(&MediaItem{ID: id, Type: mediaKindMovie})
	return a.fanart(gtx, key, fetchFn)
}

func (a *App) showFanart(gtx C, id string) D {
	key, fetchFn := a.fanartSource(&MediaItem{ID: id, Type: mediaKindShow})
	return a.fanart(gtx, key, fetchFn)
}

// ── Count pill ────────────────────────────────────────────────────────────────

// countPill renders a muted rounded pill with a subtree count.
func (a *App) countPill(gtx C, n int, selected bool) D {
	inset := layout.Inset{Left: dp8, Right: dp8, Top: dp2, Bottom: dp2}
	macro := op.Record(gtx.Ops)
	dims := inset.Layout(gtx, func(gtx C) D {
		col := colorMuted
		if selected {
			col = colorSelectFg
		}
		return a.label(gtx, spTiny, strconv.Itoa(n), col, font.Medium)
	})
	call := macro.Stop()

	bg := colorSurface2
	if selected {
		bg = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x24}
	}
	fillRounded(gtx, dims.Size, radiusRow, bg)
	call.Add(gtx.Ops)
	return dims
}

// ── Detail actions ────────────────────────────────────────────────────────────

// playButton draws the movie detail's focused Play button, larger than a
// pill because it is the page's one action. Enter activates it through the
// detail state; the click target serves pointer and touch.
func (a *App) playButton(gtx C, id, semanticLabel, text string, action func()) D {
	inset := layout.Inset{Left: dp24, Right: dp24, Top: dp12, Bottom: dp12}
	return a.clickableLayout(gtx, id, semanticLabel, func(gtx C) D {
		return a.focusFrame(gtx, true, false, colorSelectBg, func(gtx C) D {
			return inset.Layout(gtx, func(gtx C) D {
				label := func(gtx C) D { return a.label(gtx, spBody, text, colorSelectFg, font.Bold) }
				measure := op.Record(gtx.Ops)
				line := label(gtx)
				measure.Stop()
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(inlineIcon(playIcon, line.Size.Y, line.Size.Y, colorSelectFg)),
					layout.Rigid(layout.Spacer{Width: dp8}.Layout),
					layout.Rigid(label),
				)
			})
		})
	}, action)
}

// watchedMark draws a check followed by "Watched", or only the check when
// text is empty, one text line high.
func (a *App) watchedMark(gtx C, size unit.Sp, text string, col color.NRGBA) D {
	return a.iconMark(gtx, watchedIcon, size, text, col, font.Normal)
}

// nowPlayingMark marks the title mpv is playing: a play icon followed by
// "Now playing", or only the icon, labelled for the semantic tree, when
// text is empty.
func (a *App) nowPlayingMark(gtx C, size unit.Sp, text string, col color.NRGBA) D {
	if text != "" {
		return a.iconMark(gtx, playIcon, size, text, col, font.Medium)
	}
	macro := op.Record(gtx.Ops)
	dims := a.iconMark(gtx, playIcon, size, "", col, font.Medium)
	call := macro.Stop()
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp("Now playing").Add(gtx.Ops)
	call.Add(gtx.Ops)
	return dims
}

func (a *App) iconMark(gtx C, icon *widget.Icon, size unit.Sp, text string, col color.NRGBA, weight font.Weight) D {
	gtx.Constraints.Min = image.Point{}
	measure := op.Record(gtx.Ops)
	line := a.label(gtx, size, "M", col, font.Normal)
	measure.Stop()
	mark := layout.Rigid(inlineIcon(icon, line.Size.Y, line.Size.Y, col))
	if text == "" {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, mark)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		mark,
		layout.Rigid(layout.Spacer{Width: dp6}.Layout),
		layout.Rigid(func(gtx C) D { return a.label(gtx, size, text, col, weight) }),
	)
}

// pill draws content on a rounded background; bg with zero alpha draws none.
// A focused pill carries the semantic selection; its bg is the focus fill.
func (a *App) pill(gtx C, focused bool, bg color.NRGBA, content layout.Widget) D {
	inset := layout.Inset{Left: dp16, Right: dp16, Top: dp8, Bottom: dp8}
	return a.focusFrame(gtx, focused, false, bg, func(gtx C) D { return inset.Layout(gtx, content) })
}

// focusFrame draws content on a rounded background sized to it; bg with zero
// alpha draws none. Focused content carries the semantic selection, and ring
// adds the editing outline (DESIGN.md, Focus).
func (a *App) focusFrame(gtx C, focused, ring bool, bg color.NRGBA, content layout.Widget) D {
	macro := op.Record(gtx.Ops)
	dims := content(gtx)
	call := macro.Stop()

	if focused {
		defer a.markSelected(gtx, dims.Size).Pop()
	}
	if bg.A != 0 {
		fillRounded(gtx, dims.Size, radiusRow, bg)
	}
	if ring {
		focusRing(gtx, dims.Size, radiusRow)
	}
	call.Add(gtx.Ops)
	return dims
}

// ── Focus lists ───────────────────────────────────────────────────────────────

// focusStyle is how a focus list draws and moves its focus.
type focusStyle struct {
	// paint draws the focus fill behind row i of size; nil draws none.
	paint func(gtx C, i int, size image.Point)
	// centre keeps the cursor centred; otherwise the list scrolls only to
	// keep it visible.
	centre bool
	// still keeps the fill from lifting with its row, for fills that scaling
	// would spoil. The row's content stays inside it: the lift is smaller
	// than a row's padding.
	still bool
}

// rowFocus is the focus of rows laid out by rowFrame.
var rowFocus = focusStyle{paint: func(gtx C, _ int, size image.Point) { paintFocusRow(gtx, size) }}

// focusList lays out a keyboard-driven list with the shared focus model
// (DESIGN.md, Focus and Motion): the list, not the row, paints the focus fill
// so it can glide, and the focused row lifts. cursor is the list's logical
// cursor and focused whether the list has the D-pad focus.
func (a *App) focusList(gtx C, list *layout.List, m *listMotion, key any, n, cursor int, focused bool,
	style focusStyle, row func(gtx C, i int) D,
) D {
	target := m.visibleTarget(list, cursor)
	if style.centre {
		target = m.centreTarget(list, cursor)
	}
	// A resize makes the resting view stale: the list snaps (the size is part
	// of its key) and brings the cursor to the top, not knowing what fits.
	if gtx.Constraints.Max != m.size {
		m.size = gtx.Constraints.Max
		if !style.centre {
			target, m.reveal = cursor, true
		}
	}
	key = sizedListKey{key, m.size}
	focus := -1
	if focused {
		focus = cursor
	}
	viewport := gtx.Constraints.Max.Y
	if list.Axis == layout.Horizontal {
		viewport = gtx.Constraints.Max.X
	}
	if m.begin(gtx, list, key, focus, target, n, viewport) {
		a.animating(gtx)
	}
	dims := list.Layout(gtx, n, func(gtx C, i int) D {
		return focusListRow(gtx, list.Axis, m, i, focus, style, row)
	})
	m.end(list)
	return dims
}

// sizedListKey is a focus list's key with its size.
type sizedListKey struct {
	key  any
	size image.Point
}

// focusListRow lays out row i of a list animated by m: it records the row's
// size, paints the focus fill where the highlight is, and lifts the row. Like
// a focused Android TV card or tvOS item, the row lifts from its centre
// together with its fill, so its content never leaves the fill.
func focusListRow(gtx C, axis layout.Axis, m *listMotion, i, focus int, style focusStyle, row func(gtx C, i int) D) D {
	macro := op.Record(gtx.Ops)
	dims := row(gtx, i)
	call := macro.Stop()
	m.record(i, axis.Convert(dims.Size).X)
	if i == focus && style.paint != nil && style.still {
		paintFocusAt(gtx, axis, m, i, dims.Size, style)
	}
	if s := liftScale(gtx, dims.Size.X, m.lifted(i)); s != 1 {
		pivot := f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2)
		defer op.Affine(f32.AffineId().Scale(pivot, f32.Pt(s, s))).Push(gtx.Ops).Pop()
	}
	if i == focus && style.paint != nil && !style.still {
		paintFocusAt(gtx, axis, m, i, dims.Size, style)
	}
	call.Add(gtx.Ops)
	return dims
}

// paintFocusAt paints row i's focus fill where the highlight is.
func paintFocusAt(gtx C, axis layout.Axis, m *listMotion, i int, size image.Point, style focusStyle) {
	defer op.Offset(axis.Convert(image.Pt(m.highlightOffset(), 0))).Push(gtx.Ops).Pop()
	style.paint(gtx, i, size)
}

// ── Keycap hints ──────────────────────────────────────────────────────────────

type hint struct {
	key   string
	label string
	color color.NRGBA // nonzero draws a remote bar; key remains its accessible name
}

// Roboto, the only embedded font, has no arrows or play symbol, so these are
// drawn as icons.
var (
	keycapArrows = map[rune]*widget.Icon{
		'↑': mustIcon(icons.NavigationArrowUpward),
		'↓': mustIcon(icons.NavigationArrowDownward),
		'←': mustIcon(icons.NavigationArrowBack),
		'→': mustIcon(icons.NavigationArrowForward),
	}
	playIcon              = mustIcon(icons.AVPlayArrow)
	watchedIcon           = mustIcon(icons.ActionDone)
	inProgressIcon        = mustIcon(icons.ActionHistory)
	posterPlaceholderIcon = mustIcon(icons.AVMovie)
)

const posterPlaceholderMinWidth = unit.Dp(80)

// inlineIcon draws icon at most lineHeight tall, centred in a box exactly one
// text line high so it lines up with the labels beside it.
func inlineIcon(icon *widget.Icon, lineHeight, size int, col color.NRGBA) layout.Widget {
	return func(gtx C) D {
		defer op.Offset(image.Pt(0, (lineHeight-size)/2)).Push(gtx.Ops).Pop()
		gtx.Constraints = layout.Exact(image.Pt(size, size))
		icon.Layout(gtx, col)
		return D{Size: image.Pt(size, lineHeight)}
	}
}

// keycap renders a keyboard key as an outlined rounded cap, one Roboto line
// high whether it holds text, arrow icons or both. key is its accessible name.
func (a *App) keycap(gtx C, key string) D {
	gtx.Constraints.Min = image.Point{}
	measure := op.Record(gtx.Ops)
	line := a.label(gtx, spSmall, "M", colorFg, font.Medium)
	measure.Stop()

	var children []layout.FlexChild
	textStart := 0
	flush := func(end int) {
		if run := key[textStart:end]; run != "" {
			children = append(children, layout.Rigid(func(gtx C) D {
				return a.label(gtx, spSmall, run, colorFg, font.Medium)
			}))
		}
	}
	for i, r := range key {
		icon := keycapArrows[r]
		if icon == nil {
			continue
		}
		flush(i)
		textStart = i + len(string(r))
		children = append(children, layout.Rigid(inlineIcon(icon, line.Size.Y, line.Size.Y*4/5, colorFg)))
	}
	flush(len(key))

	inset := layout.Inset{Left: dp8, Right: dp8, Top: dp2, Bottom: dp2}
	macro := op.Record(gtx.Ops)
	dims := inset.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	})
	call := macro.Stop()

	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(key).Add(gtx.Ops)
	fillRounded(gtx, dims.Size, dp6, colorSurface2)
	strokeRounded(gtx, dims.Size, dp6, colorOutline)
	call.Add(gtx.Ops)
	return D{Size: dims.Size, Baseline: gtx.Dp(dp2) + line.Baseline}
}

// hintItem renders a keyboard keycap or remote colour bar beside its action.
func (a *App) hintItem(gtx C, h hint) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			if h.color.A == 0 {
				return a.keycap(gtx, h.key)
			}
			size := gtx.Constraints.Constrain(image.Pt(gtx.Dp(unit.Dp(40)), gtx.Dp(dp8)))
			defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
			semantic.LabelOp(h.key).Add(gtx.Ops)
			fillRounded(gtx, size, dp2, h.color)
			return D{Size: size}
		}),
		layout.Rigid(layout.Spacer{Width: dp6}.Layout),
		layout.Rigid(func(gtx C) D {
			return a.label(gtx, spSmall, h.label, colorSubtle, 0)
		}),
	)
}

// ── Legacy line/section list helpers ──────────────────────────────────────────

type labelLine struct {
	text   string
	color  color.NRGBA
	size   unit.Sp
	weight font.Weight
}

// renderLines stacks a short, fixed set of label lines. It is not a scrollable
// list: inside another list it would get unbounded height and still capture
// wheel events. Lines past a bounded height are clipped by their labels.
func (a *App) renderLines(gtx C, lines []labelLine) D {
	children := make([]layout.FlexChild, len(lines))
	for i, l := range lines {
		children[i] = layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: dp2}.Layout(gtx, func(gtx C) D {
				lbl := material.Label(a.th, l.size, l.text)
				lbl.Color = l.color
				if l.weight != 0 {
					lbl.Font.Weight = l.weight
				}
				lbl.MaxLines = 0
				lbl.Alignment = text.Start
				return lbl.Layout(gtx)
			})
		})
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// spacerFn returns a widget function that draws a vertical spacer.
func spacerFn(h unit.Dp) func(C) D {
	return func(gtx C) D {
		return layout.Spacer{Height: h}.Layout(gtx)
	}
}
