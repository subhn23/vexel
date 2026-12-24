package web

import (
	"strconv"
	"testing"
)

func TestAccentKeepsContrast(t *testing.T) {
	parse := func(h string) rgb {
		n, _ := strconv.ParseUint(h, 16, 32)
		return rgb{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff)}
	}
	for _, seed := range []string{"ffffff", "ffee00", "000000", "0f1f47", "137bb0"} {
		fill := parse(seed).darken(0.17)
		if ratio := 1.05 / (fill.luminance() + 0.05); ratio < 4.5 {
			t.Errorf("%s: white on %s is only %.2f:1", seed, fill.hex(), ratio)
		}
		if dark := fill.lighten(0.12); dark.luminance() < 0.12 || dark.luminance() > 0.183 {
			t.Errorf("%s: dark fill %s out of range", seed, dark.hex())
		}
	}
	if themeCSS("nonsense") != "" {
		t.Error("invalid colours must produce no CSS")
	}
}
