package frontend

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Port of upstream ui-tui/src/lib/starmapPalette.ts (itself a port of
// apps/desktop/src/app/starmap/color.ts): derive the Journey overlay's memory
// (primary clickable) ink, skills (muted complement) ink, label/dim inks and
// age-fade over the background.

type starmapRGB struct {
	r, g, b float64
}

type starmapPalette struct {
	bg     starmapRGB
	dim    starmapRGB
	label  starmapRGB
	memory starmapRGB
	skill  starmapRGB
}

func starmapHexToRGB(hex string) starmapRGB {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) < 6 {
		return starmapRGB{r: 255, g: 215, b: 0}
	}
	n, err := strconv.ParseUint(s[:6], 16, 32)
	if err != nil {
		return starmapRGB{r: 255, g: 215, b: 0}
	}
	return starmapRGB{
		r: float64((n >> 16) & 0xff),
		g: float64((n >> 8) & 0xff),
		b: float64(n & 0xff),
	}
}

func starmapRGBToHex(c starmapRGB) string {
	clamp := func(v float64) int {
		v = math.Max(0, math.Min(255, math.Round(v)))
		return int(v)
	}
	return fmt.Sprintf("#%02x%02x%02x", clamp(c.r), clamp(c.g), clamp(c.b))
}

func starmapMix(a, b starmapRGB, t float64) starmapRGB {
	p := math.Max(0, math.Min(1, t))
	return starmapRGB{
		r: a.r + (b.r-a.r)*p,
		g: a.g + (b.g-a.g)*p,
		b: a.b + (b.b-a.b)*p,
	}
}

func starmapLuminance(c starmapRGB) float64 {
	return (0.2126*c.r + 0.7152*c.g + 0.114*c.b) / 255
}

func starmapRGBToHSL(c starmapRGB) (float64, float64, float64) {
	r, g, b := c.r/255, c.g/255, c.b/255
	maxv := math.Max(r, math.Max(g, b))
	minv := math.Min(r, math.Min(g, b))
	l := (maxv + minv) / 2
	d := maxv - minv
	if d == 0 {
		return 0, 0, l
	}
	var s float64
	if l > 0.5 {
		s = d / (2 - maxv - minv)
	} else {
		s = d / (maxv + minv)
	}
	var h float64
	switch maxv {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, l
}

func starmapHSLToRGB(h, s, l float64) starmapRGB {
	hue := math.Mod(h, 360)
	if hue < 0 {
		hue += 360
	}
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(hue/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case hue < 60:
		r, g, b = c, x, 0
	case hue < 120:
		r, g, b = x, c, 0
	case hue < 180:
		r, g, b = 0, c, x
	case hue < 240:
		r, g, b = 0, x, c
	case hue < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return starmapRGB{r: (r + m) * 255, g: (g + m) * 255, b: (b + m) * 255}
}

func starmapComplementaryInk(c starmapRGB) starmapRGB {
	h, s, l := starmapRGBToHSL(c)
	return starmapHSLToRGB(h+165, math.Max(s, 0.5), math.Max(0.5, math.Min(0.7, l)))
}

func deriveStarmapPalette(primaryHex, fgHex string) starmapPalette {
	primary := starmapHexToRGB(primaryHex)
	dark := starmapLuminance(starmapHexToRGB(fgHex)) > 0.55
	base := starmapRGB{r: 0, g: 0, b: 0}
	bg := starmapRGB{r: 250, g: 250, b: 250}
	if dark {
		base = starmapRGB{r: 255, g: 255, b: 255}
		bg = starmapRGB{r: 8, g: 8, b: 12}
	}
	memMix := 0.18
	if dark {
		memMix = 0.12
	}
	return starmapPalette{
		bg:     bg,
		dim:    starmapMix(base, bg, 0.7),
		label:  starmapMix(base, bg, 0.35),
		memory: starmapMix(primary, base, memMix),
		skill:  starmapMix(starmapComplementaryInk(primary), bg, 0.45),
	}
}

func starmapFadeHex(pal starmapPalette, hex string, alpha float64) string {
	base := starmapHexToRGB(hex)
	if alpha >= 0.999 {
		return starmapRGBToHex(base)
	}
	return starmapRGBToHex(starmapMix(pal.bg, base, alpha))
}

func starmapFadeInk(pal starmapPalette, style string, alpha float64) string {
	var base starmapRGB
	switch style {
	case "skill":
		base = pal.skill
	case "memory":
		base = pal.memory
	case "label":
		base = pal.label
	case "dim":
		base = pal.dim
	case "bg":
		return starmapRGBToHex(pal.bg)
	default:
		return ""
	}
	if alpha >= 0.999 {
		return starmapRGBToHex(base)
	}
	return starmapRGBToHex(starmapMix(pal.bg, base, alpha))
}
