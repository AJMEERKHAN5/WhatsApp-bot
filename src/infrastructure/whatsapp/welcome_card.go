package whatsapp

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"sync"
	"unicode"

	"github.com/disintegration/imaging"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	welcomeCardWidth  = 1000
	welcomeCardHeight = 560
	welcomeAvatarR    = 105 // radius of the circular profile picture
)

// Card palette: deep navy to purple background with cyan and magenta accents.
var (
	cardColorTop     = color.RGBA{R: 0x0b, G: 0x10, B: 0x20, A: 0xff}
	cardColorBottom  = color.RGBA{R: 0x2e, G: 0x10, B: 0x52, A: 0xff}
	cardColorCyan    = color.RGBA{R: 0x00, G: 0xe0, B: 0xff, A: 0xff}
	cardColorMagenta = color.RGBA{R: 0xff, G: 0x3c, B: 0xc8, A: 0xff}
)

var (
	cardFontOnce    sync.Once
	cardBoldFont    *opentype.Font
	cardRegularFont *opentype.Font
	cardFontErr     error
)

// welcomeCardData holds everything a welcome card shows.
type welcomeCardData struct {
	Name        string      // member display name or phone number
	GroupName   string      // group the member joined
	BotName     string      // shown in the footer
	MemberCount int         // 0 hides the member counter
	Avatar      image.Image // optional profile picture; an initial is drawn when nil
}

func loadCardFonts() error {
	cardFontOnce.Do(func() {
		cardBoldFont, cardFontErr = opentype.Parse(gobold.TTF)
		if cardFontErr != nil {
			return
		}
		cardRegularFont, cardFontErr = opentype.Parse(goregular.TTF)
	})
	return cardFontErr
}

func newCardFace(f *opentype.Font, size float64) (font.Face, error) {
	return opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
}

// renderWelcomeCard draws the welcome card and returns it as JPEG bytes.
func renderWelcomeCard(data welcomeCardData) ([]byte, error) {
	if err := loadCardFonts(); err != nil {
		return nil, fmt.Errorf("failed to load card fonts: %w", err)
	}

	canvas := image.NewRGBA(image.Rect(0, 0, welcomeCardWidth, welcomeCardHeight))
	paintGradient(canvas, cardColorTop, cardColorBottom)

	// Ambient glows
	paintGlow(canvas, 120, 90, 300, cardColorCyan, 0.30)
	paintGlow(canvas, 900, 500, 340, cardColorMagenta, 0.28)

	// Glass panel
	panel := image.Rect(28, 28, welcomeCardWidth-28, welcomeCardHeight-28)
	paintRoundedRect(canvas, panel, 34,
		color.RGBA{R: 255, G: 255, B: 255, A: 20},
		color.RGBA{R: 255, G: 255, B: 255, A: 70})

	// Faces
	nameFace, displayName, err := fitFaceForText(cardBoldFont, data.Name, welcomeCardWidth-140, 58, 30)
	if err != nil {
		return nil, err
	}
	defer nameFace.Close()

	labelFace, err := newCardFace(cardBoldFont, 30)
	if err != nil {
		return nil, err
	}
	defer labelFace.Close()

	groupText := "to " + cleanGroupName(data.GroupName, labelFace)
	groupFace, groupLine, err := fitFaceForText(cardRegularFont, groupText, welcomeCardWidth-160, 30, 20)
	if err != nil {
		return nil, err
	}
	defer groupFace.Close()

	footerFace, err := newCardFace(cardRegularFont, 22)
	if err != nil {
		return nil, err
	}
	defer footerFace.Close()

	// Avatar with glow and gradient ring
	centerX := welcomeCardWidth / 2
	avatarY := 178
	avatar := data.Avatar
	if avatar == nil {
		avatar, err = initialAvatar(welcomeAvatarR*2, displayName)
		if err != nil {
			return nil, err
		}
	}
	paintGlow(canvas, centerX, avatarY, welcomeAvatarR+90, cardColorCyan, 0.35)
	paintGradientRing(canvas, centerX, avatarY, welcomeAvatarR+6, welcomeAvatarR+16, cardColorCyan, cardColorMagenta)
	paintCircularAvatar(canvas, avatar, centerX, avatarY, welcomeAvatarR)

	// Text
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	soft := color.NRGBA{R: 255, G: 255, B: 255, A: 190}
	faint := color.NRGBA{R: 255, G: 255, B: 255, A: 140}
	cyan := color.NRGBA{R: cardColorCyan.R, G: cardColorCyan.G, B: cardColorCyan.B, A: 255}

	drawSpacedText(canvas, labelFace, "WELCOME", centerX, 352, 10, cyan)
	drawCenteredText(canvas, nameFace, displayName, centerX, 424, white)
	drawCenteredText(canvas, groupFace, groupLine, centerX, 474, soft)

	footer := data.BotName
	if data.MemberCount > 0 {
		footer = fmt.Sprintf("Member #%d  |  %s", data.MemberCount, data.BotName)
	}
	footer = printableForFace(footerFace, footer)
	if footer != "" {
		drawCenteredText(canvas, footerFace, footer, centerX, 518, faint)
	}

	var buf bytes.Buffer
	if err := imaging.Encode(&buf, canvas, imaging.JPEG, imaging.JPEGQuality(90)); err != nil {
		return nil, fmt.Errorf("failed to encode welcome card: %w", err)
	}
	return buf.Bytes(), nil
}

// cleanGroupName keeps only glyphs the card font can draw and falls back to a
// neutral label when nothing is left.
func cleanGroupName(name string, face font.Face) string {
	if cleaned := printableForFace(face, name); cleaned != "" {
		return cleaned
	}
	return "our group"
}

// printableForFace drops every rune the face has no glyph for (emoji and
// scripts outside the bundled font) and normalizes whitespace.
func printableForFace(face font.Face, s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		case unicode.IsControl(r):
			continue
		default:
			if _, _, ok := face.GlyphBounds(r); ok {
				b.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// fitFaceForText returns a face sized so text fits maxWidth, together with the
// text to draw. The text is first reduced to drawable glyphs and, when even the
// smallest size is too wide, truncated with an ellipsis. The caller closes the
// returned face.
func fitFaceForText(f *opentype.Font, text string, maxWidth int, startSize, minSize float64) (font.Face, string, error) {
	size := startSize
	for {
		face, err := newCardFace(f, size)
		if err != nil {
			return nil, "", err
		}
		cleaned := printableForFace(face, text)
		if cleaned == "" {
			cleaned = "New Member"
		}
		if measureText(face, cleaned) <= maxWidth {
			return face, cleaned, nil
		}
		if size <= minSize {
			return face, truncateToWidth(face, cleaned, maxWidth), nil
		}
		_ = face.Close()
		size -= 2
	}
}

func truncateToWidth(face font.Face, s string, maxWidth int) string {
	runes := []rune(s)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		candidate := strings.TrimSpace(string(runes)) + "..."
		if measureText(face, candidate) <= maxWidth {
			return candidate
		}
	}
	return "..."
}

func measureText(face font.Face, s string) int {
	return font.MeasureString(face, s).Round()
}

func drawText(dst draw.Image, face font.Face, s string, x, baseline int, c color.Color) {
	drawer := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(x, baseline),
	}
	drawer.DrawString(s)
}

func drawCenteredText(dst draw.Image, face font.Face, s string, centerX, baseline int, c color.Color) {
	drawText(dst, face, s, centerX-measureText(face, s)/2, baseline, c)
}

// drawSpacedText draws letter-spaced text centered on centerX.
func drawSpacedText(dst draw.Image, face font.Face, s string, centerX, baseline, spacing int, c color.Color) {
	runes := []rune(s)
	total := -spacing
	for _, r := range runes {
		advance, _ := face.GlyphAdvance(r)
		total += advance.Round() + spacing
	}
	x := centerX - total/2
	for _, r := range runes {
		drawText(dst, face, string(r), x, baseline, c)
		advance, _ := face.GlyphAdvance(r)
		x += advance.Round() + spacing
	}
}

// initialAvatar builds a gradient disc with the member's first letter or digit,
// used when the member has no (visible) profile picture.
func initialAvatar(size int, name string) (image.Image, error) {
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	paintGradient(canvas, cardColorCyan, color.RGBA{R: 0x8e, G: 0x2d, B: 0xe2, A: 0xff})

	initial := "?"
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			initial = strings.ToUpper(string(r))
			break
		}
	}

	face, err := newCardFace(cardBoldFont, float64(size)*0.5)
	if err != nil {
		return nil, err
	}
	defer face.Close()

	capHeight := face.Metrics().CapHeight.Round()
	if capHeight <= 0 {
		capHeight = int(float64(size) * 0.35)
	}
	drawCenteredText(canvas, face, initial, size/2, size/2+capHeight/2, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	return canvas, nil
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerpColor(a, b color.RGBA, t float64) color.RGBA {
	t = clamp01(t)
	return color.RGBA{
		R: uint8(float64(a.R) + (float64(b.R)-float64(a.R))*t + 0.5),
		G: uint8(float64(a.G) + (float64(b.G)-float64(a.G))*t + 0.5),
		B: uint8(float64(a.B) + (float64(b.B)-float64(a.B))*t + 0.5),
		A: 255,
	}
}

// blendPixel blends c over the pixel at (x, y) with an extra coverage factor in
// [0, 1]. Pixels outside dst are ignored.
func blendPixel(dst *image.RGBA, x, y int, c color.RGBA, coverage float64) {
	if !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	alpha := coverage * float64(c.A) / 255
	if alpha <= 0 {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	i := dst.PixOffset(x, y)
	inv := 1 - alpha
	dst.Pix[i+0] = uint8(float64(c.R)*alpha + float64(dst.Pix[i+0])*inv + 0.5)
	dst.Pix[i+1] = uint8(float64(c.G)*alpha + float64(dst.Pix[i+1])*inv + 0.5)
	dst.Pix[i+2] = uint8(float64(c.B)*alpha + float64(dst.Pix[i+2])*inv + 0.5)
	dst.Pix[i+3] = 255
}

// paintGradient fills dst with a diagonal gradient.
func paintGradient(dst *image.RGBA, from, to color.RGBA) {
	b := dst.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			t := (float64(x-b.Min.X)/w + float64(y-b.Min.Y)/h) / 2
			dst.SetRGBA(x, y, lerpColor(from, to, t))
		}
	}
}

// paintGlow adds a soft radial glow whose strength fades quadratically to zero
// at radius.
func paintGlow(dst *image.RGBA, cx, cy, radius int, c color.RGBA, maxAlpha float64) {
	r := float64(radius)
	for y := cy - radius; y <= cy+radius; y++ {
		for x := cx - radius; x <= cx+radius; x++ {
			d := math.Hypot(float64(x-cx), float64(y-cy))
			if d >= r {
				continue
			}
			falloff := 1 - d/r
			blendPixel(dst, x, y, color.RGBA{R: c.R, G: c.G, B: c.B, A: 255}, maxAlpha*falloff*falloff)
		}
	}
}

// paintRoundedRect draws an anti-aliased translucent rounded rectangle with a
// thin border.
func paintRoundedRect(dst *image.RGBA, rect image.Rectangle, radius float64, fill, border color.RGBA) {
	cx := float64(rect.Min.X+rect.Max.X) / 2
	cy := float64(rect.Min.Y+rect.Max.Y) / 2
	hw := float64(rect.Dx()) / 2
	hh := float64(rect.Dy()) / 2
	for y := rect.Min.Y - 2; y < rect.Max.Y+2; y++ {
		for x := rect.Min.X - 2; x < rect.Max.X+2; x++ {
			qx := math.Abs(float64(x)+0.5-cx) - (hw - radius)
			qy := math.Abs(float64(y)+0.5-cy) - (hh - radius)
			d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - radius
			if fill.A > 0 {
				blendPixel(dst, x, y, fill, clamp01(0.5-d))
			}
			if border.A > 0 {
				blendPixel(dst, x, y, border, clamp01(1.5-math.Abs(d+1)))
			}
		}
	}
}

// paintGradientRing draws a ring between innerR and outerR whose color sweeps
// from `from` to `to` and back, so the ring has no visible seam.
func paintGradientRing(dst *image.RGBA, cx, cy, innerR, outerR int, from, to color.RGBA) {
	for y := cy - outerR - 1; y <= cy+outerR+1; y++ {
		for x := cx - outerR - 1; x <= cx+outerR+1; x++ {
			dx := float64(x) + 0.5 - float64(cx)
			dy := float64(y) + 0.5 - float64(cy)
			dist := math.Hypot(dx, dy)
			coverage := clamp01(math.Min(dist-float64(innerR), float64(outerR)-dist) + 0.5)
			if coverage <= 0 {
				continue
			}
			angle := (math.Atan2(dy, dx) + math.Pi) / (2 * math.Pi)
			t := 1 - math.Abs(2*angle-1)
			blendPixel(dst, x, y, lerpColor(from, to, t), coverage)
		}
	}
}

// paintCircularAvatar crops avatar to a centered square and draws it as an
// anti-aliased disc of the given radius centered on (cx, cy).
func paintCircularAvatar(dst *image.RGBA, avatar image.Image, cx, cy, radius int) {
	size := radius * 2
	square := imaging.Fill(avatar, size, size, imaging.Center, imaging.Lanczos)
	bounds := square.Bounds()
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5 - float64(radius)
			py := float64(y) + 0.5 - float64(radius)
			coverage := clamp01(float64(radius) - math.Hypot(px, py) + 0.5)
			if coverage <= 0 {
				continue
			}
			r, g, b, _ := square.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			blendPixel(dst, cx-radius+x, cy-radius+y,
				color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}, coverage)
		}
	}
}
