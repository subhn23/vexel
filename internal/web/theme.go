package web

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"vexel/internal/store"
)

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

type rgb struct{ r, g, b float64 } // 0..255

// luminance is the WCAG relative luminance.
func (c rgb) luminance() float64 {
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

func (c rgb) hex() string {
	return fmt.Sprintf("#%02x%02x%02x", int(c.r), int(c.g), int(c.b))
}

// toward blends c with a grey level (0 black, 255 white), keeping its hue.
func (c rgb) toward(level, t float64) rgb {
	mix := func(v float64) float64 { return math.Round(v + (level-v)*t) }
	return rgb{mix(c.r), mix(c.g), mix(c.b)}
}

// darken returns c, darkened only as far as needed to reach max luminance.
func (c rgb) darken(max float64) rgb {
	out := c
	for t := 0.01; out.luminance() > max && t <= 1; t += 0.01 {
		out = c.toward(0, t)
	}
	return out
}

// lighten returns c, lightened only as far as needed to reach min luminance.
func (c rgb) lighten(min float64) rgb {
	out := c
	for t := 0.01; out.luminance() < min && t <= 1; t += 0.01 {
		out = c.toward(255, t)
	}
	return out
}

// themeCSS derives the accent family from one colour, following Sutra UI: the
// fill always carries white text, and accent text stays readable in each theme.
func themeCSS(hex string) string {
	if !hexColor.MatchString(hex) {
		return ""
	}
	n, _ := strconv.ParseUint(hex[1:], 16, 32)
	seed := rgb{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff)}

	light := seed.darken(0.17)
	dark := light.lighten(0.12) // keeps dark seeds visible on the dark theme
	block := func(selector string, fill, text rgb) string {
		f := fill.hex()
		return fmt.Sprintf("%s {\n  --accent-brand: %s;\n  --bg-capsule-ink: %s;\n  --brand-gradient: %s;\n  --accent-brand-soft: %s1f;\n  --brand-blue: %s;\n  --text-accent: %s;\n}\n",
			selector, f, f, f, f, text.hex(), text.hex())
	}
	return block(`:root, [data-theme="light"]`, light, light.darken(0.13)) +
		fmt.Sprintf(":root, [data-theme=\"light\"] { --focus: %s; }\n", light.hex()) +
		block(`[data-theme="dark"]`, dark, dark.lighten(0.40)) +
		"[data-theme=\"dark\"] { --focus: #ffffff; }\n"
}

func (s *Server) handleThemeCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write([]byte(themeCSS(s.store.GetBranding().Color)))
}

func (s *Server) handleSetBrandColor(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Color string `json:"color"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	color := strings.ToLower(strings.TrimSpace(body.Color))
	if color != "" && !hexColor.MatchString(color) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "colour must look like #1a2b3c"})
		return
	}
	if err := s.store.UpdateBranding(func(b *store.Branding) { b.Color = color }); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings"})
		return
	}
	s.handleBranding(w, r)
}
