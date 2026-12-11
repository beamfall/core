package theme

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// Colour maths of the theme resolver specification §6. The order of
// operations and every constant match the reference resolver's color.mjs: the
// golden vectors pin the 8-bit output, so a reordered sum can move a value
// across a rounding boundary.

type rgba struct{ r, g, b, a int }

type oklch struct{ l, c, h float64 }

var hexPattern = regexp.MustCompile(`^#([0-9a-fA-F]{6})([0-9a-fA-F]{2})?$`)

// parseHex reads "#rrggbb" or "#rrggbbaa" in either case.
func parseHex(value string) (rgba, bool) {
	m := hexPattern.FindStringSubmatch(value)
	if m == nil {
		return rgba{}, false
	}
	n, _ := strconv.ParseUint(m[1], 16, 32)
	c := rgba{r: int(n>>16) & 255, g: int(n>>8) & 255, b: int(n) & 255, a: 255}
	if m[2] != "" {
		a, _ := strconv.ParseUint(m[2], 16, 8)
		c.a = int(a)
	}
	return c, true
}

// hex is the canonical form: lowercase, #rrggbb when opaque, #rrggbbaa otherwise.
func (c rgba) hex() string {
	if c.a == 255 {
		return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b)
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c.r, c.g, c.b, c.a)
}

// jsRound is JavaScript's Math.round: the nearest integer, halves rounding up.
func jsRound(x float64) float64 {
	f := math.Floor(x)
	if x-f >= 0.5 {
		return f + 1
	}
	return f
}

func srgbToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linearToSrgb(c float64) float64 {
	if c <= 0.0031308 {
		return c * 12.92
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

func toOklch(c rgba) oklch {
	lr := srgbToLinear(float64(c.r) / 255)
	lg := srgbToLinear(float64(c.g) / 255)
	lb := srgbToLinear(float64(c.b) / 255)
	l := math.Cbrt(0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb)
	m := math.Cbrt(0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb)
	s := math.Cbrt(0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb)
	L := 0.2104542553*l + 0.793617785*m - 0.0040720468*s
	A := 1.9779984951*l - 2.428592205*m + 0.4505937099*s
	B := 0.0259040371*l + 0.7827717662*m - 0.808675766*s
	C := math.Sqrt(A*A + B*B)
	H := (math.Atan2(B, A) * 180) / math.Pi
	if H < 0 {
		H += 360
	}
	return oklch{l: L, c: C, h: H}
}

// oklchToLinear returns unclamped linear sRGB.
func oklchToLinear(v oklch) (r, g, b float64) {
	rad := (v.h * math.Pi) / 180
	A := v.c * math.Cos(rad)
	B := v.c * math.Sin(rad)
	// math.Pow, not x*x*x, to stay closest to the reference resolver's
	// exponentiation; the golden vectors are checked against it.
	l := math.Pow(v.l+0.3963377774*A+0.2158037573*B, 3) //nolint:staticcheck // QF1005: see above
	m := math.Pow(v.l-0.1055613458*A-0.0638541728*B, 3) //nolint:staticcheck // QF1005: see above
	s := math.Pow(v.l-0.0894841775*A-1.291485548*B, 3)  //nolint:staticcheck // QF1005: see above
	r = 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g = -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	b = -0.0041960863*l - 0.7034186147*m + 1.707614701*s
	return r, g, b
}

const gamutEpsilon = 1e-7

func inGamut(r, g, b float64) bool {
	return r >= -gamutEpsilon && r <= 1+gamutEpsilon &&
		g >= -gamutEpsilon && g <= 1+gamutEpsilon &&
		b >= -gamutEpsilon && b <= 1+gamutEpsilon
}

func clamp01(x float64) float64 { return math.Min(1, math.Max(0, x)) }

func to8(linear float64) int {
	return int(jsRound(clamp01(linearToSrgb(clamp01(linear))) * 255))
}

// fromOklch converts to 8-bit channels. Lightness is clamped to [0, 1]; an
// out-of-gamut colour keeps lightness and hue and loses chroma by 24
// bisection steps, keeping the largest in-gamut chroma found.
func fromOklch(v oklch, a int) rgba {
	L := clamp01(v.l)
	C := math.Max(0, v.c)
	if !inGamut(oklchToLinear(oklch{l: L, c: C, h: v.h})) {
		lo, hi := 0.0, C
		for range 24 {
			mid := (lo + hi) / 2
			if inGamut(oklchToLinear(oklch{l: L, c: mid, h: v.h})) {
				lo = mid
			} else {
				hi = mid
			}
		}
		C = lo
	}
	r, g, b := oklchToLinear(oklch{l: L, c: C, h: v.h})
	return rgba{r: to8(r), g: to8(g), b: to8(b), a: a}
}

// overOpaque composites fg over an opaque backdrop in 8-bit sRGB.
func overOpaque(fg, bg rgba) rgba {
	a := float64(fg.a) / 255
	return rgba{
		r: int(jsRound(float64(fg.r)*a + float64(bg.r)*(1-a))),
		g: int(jsRound(float64(fg.g)*a + float64(bg.g)*(1-a))),
		b: int(jsRound(float64(fg.b)*a + float64(bg.b)*(1-a))),
		a: 255,
	}
}

func over(fg, bg rgba) rgba {
	if fg.a == 255 {
		return fg
	}
	return overOpaque(fg, bg)
}

func relativeLuminance(c rgba) float64 {
	return 0.2126*srgbToLinear(float64(c.r)/255) + 0.7152*srgbToLinear(float64(c.g)/255) + 0.0722*srgbToLinear(float64(c.b)/255)
}

// contrast is the WCAG 2.2 ratio of fg drawn on an opaque bg, fg's alpha
// composited first.
func contrast(fg, bg rgba) float64 {
	a := relativeLuminance(over(fg, bg))
	b := relativeLuminance(bg)
	return (math.Max(a, b) + 0.05) / (math.Min(a, b) + 0.05)
}
