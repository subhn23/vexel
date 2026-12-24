package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"vexel/internal/store"
)

const (
	maxBrandNameRunes = 60
	maxLogoBytes      = 512 << 10
)

func (s *Server) brandName() string {
	if name := s.store.GetBranding().Name; name != "" {
		return name
	}
	return strings.TrimSpace(s.cfg.BrandName)
}

// logoPath picks the upload for the theme, then the other theme's upload, so a
// single logo serves both, and finally the startup flag's file.
func (s *Server) logoPath(dark bool) string {
	saved := s.store.GetBranding()
	first, second := saved.Logo, saved.LogoDark
	if dark {
		first, second = second, first
	}
	for _, file := range []string{first, second} {
		if file != "" {
			return filepath.Join(filepath.Dir(s.cfg.DataFile), filepath.Base(file))
		}
	}
	return s.cfg.BrandLogo
}

// totpIssuerName is the label authenticator apps show for an account.
func (s *Server) totpIssuerName() string {
	name := strings.TrimSpace(strings.ReplaceAll(s.brandName(), ":", " "))
	if name == "" {
		return totpIssuer
	}
	// Keep the otpauth URI within the QR encoder's capacity.
	if r := []rune(name); len(r) > 24 {
		name = string(r[:24])
	}
	return name
}

func (s *Server) handleBranding(w http.ResponseWriter, r *http.Request) {
	saved := s.store.GetBranding()
	writeJSON(w, http.StatusOK, map[string]any{
		"name":       s.brandName(),
		"logo":       s.logoPath(false) != "",
		"logoFile":   saved.Logo + saved.LogoDark, // changes on every upload, so it busts caches
		"uploaded":   map[string]bool{"light": saved.Logo != "", "dark": saved.LogoDark != ""},
		"customName": saved.Name,
		"color":      saved.Color,
	})
}

func (s *Server) handleSetBrandName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(body.Name)
	if utf8.RuneCountInString(name) > maxBrandNameRunes {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name must be 60 characters or fewer"})
		return
	}
	if err := s.store.UpdateBranding(func(b *store.Branding) { b.Name = name }); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings"})
		return
	}
	s.handleBranding(w, r)
}

// logoExt identifies an accepted image by its content, not its file name.
func logoExt(data []byte) string {
	switch http.DetectContentType(data) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	}
	head := bytes.TrimSpace(data)
	if (bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml"))) && bytes.Contains(head, []byte("<svg")) {
		return ".svg"
	}
	return ""
}

func (s *Server) handleUploadLogo(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLogoBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "logo must be 512 KB or smaller"})
		return
	}
	ext := logoExt(data)
	if ext == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "logo must be a PNG, JPEG, WebP or SVG image"})
		return
	}
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save logo"})
		return
	}
	s.replaceLogo(w, r, "brand-logo-"+hex.EncodeToString(id)+ext, data)
}

func (s *Server) handleDeleteLogo(w http.ResponseWriter, r *http.Request) {
	s.replaceLogo(w, r, "", nil)
}

// replaceLogo saves the new file (if any), records it for the requested theme,
// and removes the one it replaces.
func (s *Server) replaceLogo(w http.ResponseWriter, r *http.Request, file string, data []byte) {
	slot := func(b *store.Branding) *string {
		if r.URL.Query().Get("theme") == "dark" {
			return &b.LogoDark
		}
		return &b.Logo
	}
	dir := filepath.Dir(s.cfg.DataFile)
	saved := s.store.GetBranding()
	old := *slot(&saved)
	if file != "" {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save logo"})
			return
		}
	}
	if err := s.store.UpdateBranding(func(b *store.Branding) { *slot(b) = file }); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings"})
		return
	}
	if old != "" {
		_ = os.Remove(filepath.Join(dir, filepath.Base(old)))
	}
	s.handleBranding(w, r)
}

func (s *Server) handleBrandLogo(w http.ResponseWriter, r *http.Request) {
	path := s.logoPath(r.URL.Query().Get("theme") == "dark")
	if path == "" {
		http.NotFound(w, r)
		return
	}
	// An uploaded SVG opened directly must not be able to run anything.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	http.ServeFile(w, r, path)
}
