package store

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxTVs = 500

// User roles for RBAC.
const (
	RoleAdmin   = "admin"
	RoleManager = "manager"
	RoleCast    = "cast"
)

// PlaySpec defines what content a TV should play.
type PlaySpec struct {
	Mode             string   `json:"mode"`             // "default", "video", "slideshow", "playlist"
	MediaIDs         []string `json:"mediaIds"`         // ordered media IDs
	SlideDurationSec int      `json:"slideDurationSec"` // seconds per image slide
	Loop             bool     `json:"loop"`
	Muted            bool     `json:"muted"`
	UpdatedAt        int64    `json:"updatedAt"` // unix millis
}

// PlaybackStatus is reported live by the TV player.
type PlaybackStatus struct {
	State        string `json:"state"`        // "playing", "paused", "idle", "error"
	CurrentTitle string `json:"currentTitle"` // current filename/title
	CurrentID    string `json:"currentId"`    // current media ID
	Mode         string `json:"mode"`
	Muted        bool   `json:"muted"`
	Error        string `json:"error,omitempty"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// TV represents a discovered or connected LG webOS TV / Signage display.
type TV struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Group       string         `json:"group"`
	DisplayType string         `json:"displayType"` // "consumer", "signage", "browser", "unknown"
	IP          string         `json:"ip"`
	MAC         string         `json:"mac,omitempty"`
	SSDPUSN     string         `json:"ssdpUsn,omitempty"`
	Model       string         `json:"model,omitempty"`
	ClientKey   string         `json:"-"`           // Never expose LG SSAP pairing key via JSON APIs
	Online      bool           `json:"online"`      // live WS player connection state (transient)
	SSDPVisible bool           `json:"ssdpVisible"` // seen via SSDP recently (transient)
	LastSeen    time.Time      `json:"lastSeen"`
	Override    *PlaySpec      `json:"override,omitempty"` // nil => uses DefaultContent
	Status      PlaybackStatus `json:"status"`
}

// MediaItem represents an uploaded or scanned video/photo in mediaDir.
type MediaItem struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Filename   string    `json:"filename"`
	Type       string    `json:"type"` // "video" | "image"
	MimeType   string    `json:"mimeType"`
	Size       int64     `json:"size"`
	UploadedBy string    `json:"uploadedBy,omitempty"`
	UploadedAt time.Time `json:"uploadedAt"`
}

// User represents a portal account with role-based permissions.
type User struct {
	ID            string    `json:"id"`
	Username      string    `json:"username"`
	Role          string    `json:"role"` // "admin" | "manager" | "cast"
	AllowedTVs    []string  `json:"allowedTvs,omitempty"`
	AllowedGroups []string  `json:"allowedGroups,omitempty"`
	TOTPEnabled   bool      `json:"totpEnabled"`
	CreatedAt     time.Time `json:"createdAt"`
}

type userSecret struct {
	PasswordHash string `json:"passwordHash"`
	TOTPSecret   string `json:"totpSecret,omitempty"`
	LastTOTPStep int64  `json:"lastTotpStep,omitempty"`
	// PendingTOTPSecret awaits its first valid code before it becomes TOTPSecret.
	PendingTOTPSecret string `json:"pendingTotpSecret,omitempty"`
	SessionEpoch      int64  `json:"sessionEpoch"`
}

// Branding holds the white-label choices made in Settings. Empty fields fall
// back to the startup flags.
type Branding struct {
	Name     string `json:"name,omitempty"`
	Logo     string `json:"logo,omitempty"` // file name beside the state file
	LogoDark string `json:"logoDark,omitempty"`
	Color    string `json:"color,omitempty"` // accent as #rrggbb
}

type persistedState struct {
	Branding       Branding              `json:"branding"`
	TVs            map[string]*TV        `json:"tvs"`
	Media          map[string]*MediaItem `json:"media"`
	Users          map[string]*User      `json:"users"`
	DefaultContent PlaySpec              `json:"defaultContent"`
}

type secretsState struct {
	AdminToken        string                 `json:"adminToken,omitempty"`
	PlayerToken       string                 `json:"playerToken,omitempty"`
	SessionSecret     string                 `json:"sessionSecret"`
	TVClientKeys      map[string]string      `json:"tvClientKeys"`
	TVTLSFingerprints map[string]string      `json:"tvTlsFingerprints"`
	TVDeviceTokens    map[string]string      `json:"tvDeviceTokens"`
	UserSecrets       map[string]*userSecret `json:"userSecrets"`
}

// Store persists TVs, media metadata, secrets, and default playback configuration.
type Store struct {
	mu          sync.RWMutex
	dataFile    string
	secretsFile string
	mediaDir    string
	state       persistedState
	secrets     secretsState
	adminTok    string
	playerTok   string
}

// New creates or loads a persistent Store and syncs files from mediaDir.
func New(dataFile, mediaDir string, defaultSlideSec int) (*Store, error) {
	dataDir := filepath.Dir(dataFile)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		return nil, fmt.Errorf("create media dir: %w", err)
	}

	s := &Store{
		dataFile:    dataFile,
		secretsFile: filepath.Join(dataDir, "secrets.json"),
		mediaDir:    mediaDir,
		state: persistedState{
			TVs:   make(map[string]*TV),
			Media: make(map[string]*MediaItem),
			Users: make(map[string]*User),
			DefaultContent: PlaySpec{
				Mode:             "playlist",
				SlideDurationSec: defaultSlideSec,
				Loop:             true,
				Muted:            false,
				UpdatedAt:        time.Now().UnixMilli(),
			},
		},
		secrets: secretsState{
			TVClientKeys:      make(map[string]string),
			TVTLSFingerprints: make(map[string]string),
			TVDeviceTokens:    make(map[string]string),
			UserSecrets:       make(map[string]*userSecret),
		},
	}

	if raw, err := os.ReadFile(s.secretsFile); err == nil && len(raw) > 0 {
		var loaded secretsState
		if err := json.Unmarshal(raw, &loaded); err == nil {
			s.secrets = loaded
			if s.secrets.TVClientKeys == nil {
				s.secrets.TVClientKeys = make(map[string]string)
			}
			if s.secrets.TVTLSFingerprints == nil {
				s.secrets.TVTLSFingerprints = make(map[string]string)
			}
			if s.secrets.TVDeviceTokens == nil {
				s.secrets.TVDeviceTokens = make(map[string]string)
			}
			if s.secrets.UserSecrets == nil {
				s.secrets.UserSecrets = make(map[string]*userSecret)
			}
		}
	}

	if raw, err := os.ReadFile(dataFile); err == nil && len(raw) > 0 {
		// Legacy migration: capture any "clientKey" field stored in old state.json before scrubbing.
		var legacy struct {
			TVs map[string]struct {
				ClientKey string `json:"clientKey"`
			} `json:"tvs"`
		}
		_ = json.Unmarshal(raw, &legacy)

		var loaded persistedState
		if err := json.Unmarshal(raw, &loaded); err == nil {
			if loaded.TVs != nil {
				s.state.TVs = loaded.TVs
			}
			if loaded.Media != nil {
				s.state.Media = loaded.Media
			}
			if loaded.Users != nil {
				s.state.Users = loaded.Users
			}
			s.state.Branding = loaded.Branding
			if loaded.DefaultContent.Mode != "" {
				s.state.DefaultContent = loaded.DefaultContent
			}
			if s.state.DefaultContent.SlideDurationSec <= 0 {
				s.state.DefaultContent.SlideDurationSec = defaultSlideSec
			}
			for id, tv := range s.state.TVs {
				tv.Online = false
				tv.SSDPVisible = false
				if lt, ok := legacy.TVs[id]; ok && lt.ClientKey != "" && s.secrets.TVClientKeys[id] == "" {
					s.secrets.TVClientKeys[id] = lt.ClientKey
				}
				tv.ClientKey = ""
			}
		}
	}

	if _, _, err := s.EnsureSecrets("", ""); err != nil {
		return nil, err
	}

	if err := s.ScanMedia(); err != nil {
		return nil, err
	}
	return s, nil
}

// ScanMedia reconciles mediaDir files with the store's media catalog.
func (s *Store) ScanMedia() error {
	entries, err := os.ReadDir(s.mediaDir)
	if err != nil {
		return fmt.Errorf("read media dir: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	present := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		mediaType, mimeType := classifyFile(entry.Name())
		if mediaType == "" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		id := entry.Name()
		present[id] = true
		if existing, ok := s.state.Media[id]; ok {
			existing.Size = info.Size()
			existing.Type = mediaType
			existing.MimeType = mimeType
			continue
		}
		s.state.Media[id] = &MediaItem{
			ID:         id,
			Name:       strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())),
			Filename:   entry.Name(),
			Type:       mediaType,
			MimeType:   mimeType,
			Size:       info.Size(),
			UploadedAt: info.ModTime(),
		}
	}

	for id := range s.state.Media {
		if !present[id] {
			delete(s.state.Media, id)
		}
	}

	return s.saveLocked()
}

func classifyFile(name string) (mediaType, mimeType string) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video", nonEmpty(mime.TypeByExtension(ext), "video/mp4")
	case ".webm":
		return "video", nonEmpty(mime.TypeByExtension(ext), "video/webm")
	case ".mov":
		return "video", nonEmpty(mime.TypeByExtension(ext), "video/quicktime")
	case ".mkv":
		return "video", nonEmpty(mime.TypeByExtension(ext), "video/x-matroska")
	case ".jpg", ".jpeg":
		return "image", nonEmpty(mime.TypeByExtension(ext), "image/jpeg")
	case ".png":
		return "image", nonEmpty(mime.TypeByExtension(ext), "image/png")
	case ".webp":
		return "image", nonEmpty(mime.TypeByExtension(ext), "image/webp")
	case ".gif":
		return "image", nonEmpty(mime.TypeByExtension(ext), "image/gif")
	case ".bmp":
		return "image", nonEmpty(mime.TypeByExtension(ext), "image/bmp")
	default:
		return "", ""
	}
}

// UpsertPlayerTV registers or updates a TV from a live WebSocket player connection.
func (s *Store) UpsertPlayerTV(id, ip, mac, displayType, model string) *TV {
	s.mu.Lock()
	defer s.mu.Unlock()

	tv, ok := s.state.TVs[id]
	if !ok && ip != "" {
		// Merge only if an SSDP-discovered record exists for the same verified peer IP.
		for _, candidate := range s.state.TVs {
			if candidate.IP == ip && strings.HasPrefix(candidate.ID, "ssdp-") {
				tv = candidate
				oldID := candidate.ID
				delete(s.state.TVs, oldID)
				candidate.ID = id
				s.state.TVs[id] = candidate
				if key, hasKey := s.secrets.TVClientKeys[oldID]; hasKey {
					s.secrets.TVClientKeys[id] = key
					delete(s.secrets.TVClientKeys, oldID)
					_ = s.saveSecretsLocked()
				}
				if fp, hasFP := s.secrets.TVTLSFingerprints[oldID]; hasFP {
					s.secrets.TVTLSFingerprints[id] = fp
					delete(s.secrets.TVTLSFingerprints, oldID)
					_ = s.saveSecretsLocked()
				}
				ok = true
				break
			}
		}
	}

	if !ok {
		s.pruneIfFullLocked()
		tv = &TV{
			ID:          id,
			Name:        fmt.Sprintf("TV %d", len(s.state.TVs)+1),
			Group:       "Default",
			DisplayType: nonEmpty(displayType, "unknown"),
		}
		s.state.TVs[id] = tv
	}

	if ip != "" {
		tv.IP = ip
	}
	if mac != "" {
		tv.MAC = strings.ToUpper(mac)
	}
	if displayType != "" && displayType != "unknown" {
		tv.DisplayType = displayType
	}
	if model != "" {
		tv.Model = model
	}
	tv.Online = true
	tv.LastSeen = time.Now()
	_ = s.saveLocked()
	return cloneTV(tv)
}

// UpsertSSDPTV records or refreshes a TV discovered via LAN SSDP multicast.
func (s *Store) UpsertSSDPTV(usn, ip, model string) *TV {
	s.mu.Lock()
	defer s.mu.Unlock()

	var tv *TV
	for _, candidate := range s.state.TVs {
		if (usn != "" && candidate.SSDPUSN == usn) || (ip != "" && candidate.IP == ip) {
			tv = candidate
			break
		}
	}
	if tv == nil {
		s.pruneIfFullLocked()
		id := "ssdp-" + sanitizeID(usn)
		if id == "ssdp-" {
			id = "ssdp-" + sanitizeID(ip)
		}
		tv = &TV{
			ID:          id,
			Name:        nonEmpty(model, fmt.Sprintf("LG TV (%s)", ip)),
			Group:       "Default",
			DisplayType: "consumer",
			SSDPUSN:     usn,
		}
		s.state.TVs[id] = tv
	}

	if usn != "" {
		tv.SSDPUSN = usn
	}
	if ip != "" {
		tv.IP = ip
	}
	if model != "" && tv.Model == "" {
		tv.Model = model
	}
	tv.SSDPVisible = true
	tv.LastSeen = time.Now()
	_ = s.saveLocked()
	return cloneTV(tv)
}

// SetOffline marks a TV player offline.
func (s *Store) SetOffline(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tv, ok := s.state.TVs[id]; ok {
		tv.Online = false
		tv.LastSeen = time.Now()
		_ = s.saveLocked()
	}
}

// UpdateTVStatus updates live playback telemetry from a TV player.
func (s *Store) UpdateTVStatus(id string, st PlaybackStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tv, ok := s.state.TVs[id]; ok {
		st.UpdatedAt = time.Now().UnixMilli()
		tv.Status = st
		tv.LastSeen = time.Now()
	}
}

// UpdateTVMeta updates admin-editable metadata (name, group, mac, displayType).
func (s *Store) UpdateTVMeta(id, name, group, mac, displayType string) (*TV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tv, ok := s.state.TVs[id]
	if !ok {
		return nil, fmt.Errorf("tv %q not found", id)
	}
	if name != "" {
		tv.Name = name
	}
	if group != "" {
		tv.Group = group
	}
	if mac != "" {
		tv.MAC = strings.ToUpper(mac)
	}
	if displayType != "" {
		tv.DisplayType = displayType
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return cloneTV(tv), nil
}

// EnsureSecrets initializes the session HMAC key and optional CLI/env overrides.
func (s *Store) EnsureSecrets(adminOverride, playerOverride string) (adminToken, playerToken string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dirty := false
	if s.secrets.SessionSecret == "" {
		s.secrets.SessionSecret, err = randomHex(32)
		if err != nil {
			return "", "", err
		}
		dirty = true
	}
	s.adminTok = strings.TrimSpace(adminOverride)
	s.playerTok = strings.TrimSpace(playerOverride)
	if dirty {
		if err := s.saveSecretsLocked(); err != nil {
			return "", "", err
		}
	}
	return s.adminTok, s.playerTok, nil
}

// GetAdminToken returns the optional CLI/env admin override token (empty if disabled).
func (s *Store) GetAdminToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.adminTok
}

// GetPlayerToken returns the optional CLI/env TV enrollment token (empty if admission approval is required).
func (s *Store) GetPlayerToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerTok
}

// GetSessionSecret returns the HMAC key used to sign session cookies.
func (s *Store) GetSessionSecret() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.secrets.SessionSecret
}

// ApprovePendingTV admits a pending TV into the registry and issues a per-TV device token.
func (s *Store) ApprovePendingTV(preferredID, ip, mac, displayType, model, name, group string) (*TV, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	id := sanitizeID(preferredID)
	if id == "" || strings.HasPrefix(id, "pending-") || s.state.TVs[id] != nil {
		suffix, err := randomHex(4)
		if err != nil {
			return nil, "", err
		}
		id = "tv-" + suffix
	}
	tok, err := randomHex(24)
	if err != nil {
		return nil, "", err
	}

	var tv *TV
	if ip != "" {
		for _, candidate := range s.state.TVs {
			if candidate.IP == ip && strings.HasPrefix(candidate.ID, "ssdp-") {
				tv = candidate
				oldID := candidate.ID
				delete(s.state.TVs, oldID)
				candidate.ID = id
				s.state.TVs[id] = candidate
				if key, ok := s.secrets.TVClientKeys[oldID]; ok {
					s.secrets.TVClientKeys[id] = key
					delete(s.secrets.TVClientKeys, oldID)
				}
				if fp, ok := s.secrets.TVTLSFingerprints[oldID]; ok {
					s.secrets.TVTLSFingerprints[id] = fp
					delete(s.secrets.TVTLSFingerprints, oldID)
				}
				break
			}
		}
	}

	if tv == nil {
		s.pruneIfFullLocked()
		tv = &TV{
			ID:          id,
			Name:        fmt.Sprintf("TV %d", len(s.state.TVs)+1),
			Group:       "Default",
			DisplayType: nonEmpty(displayType, "unknown"),
		}
		s.state.TVs[id] = tv
	}

	if name != "" {
		tv.Name = name
	}
	if group != "" {
		tv.Group = group
	}
	if ip != "" {
		tv.IP = ip
	}
	if mac != "" {
		tv.MAC = strings.ToUpper(mac)
	}
	if displayType != "" && displayType != "unknown" {
		tv.DisplayType = displayType
	}
	if model != "" {
		tv.Model = model
	}
	tv.Online = true
	tv.LastSeen = time.Now()

	s.secrets.TVDeviceTokens[id] = tok
	if err := s.saveSecretsLocked(); err != nil {
		return nil, "", err
	}
	if err := s.saveLocked(); err != nil {
		return nil, "", err
	}
	return cloneTV(tv), tok, nil
}

// VerifyTVToken checks whether token matches the issued per-TV credential for id.
func (s *Store) VerifyTVToken(id, token string) bool {
	if id == "" || token == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, exists := s.state.TVs[id]; !exists {
		return false
	}
	expected := s.secrets.TVDeviceTokens[id]
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

// VerifyAnyTVToken checks whether token matches any approved TV's credential (for /media/ requests).
func (s *Store) VerifyAnyTVToken(token string) bool {
	if token == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, expected := range s.secrets.TVDeviceTokens {
		if _, exists := s.state.TVs[id]; !exists || expected == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

// SetClientKey persists the LG SSAP pairing key for a TV in secrets.json.
func (s *Store) SetClientKey(id, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.state.TVs[id]; ok {
		if key == "" {
			delete(s.secrets.TVClientKeys, id)
		} else {
			s.secrets.TVClientKeys[id] = key
		}
		_ = s.saveSecretsLocked()
	}
}

// GetClientKey returns the persisted LG SSAP pairing key for a TV.
func (s *Store) GetClientKey(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.secrets.TVClientKeys[id]
}

// GetTVFingerprint returns the pinned SHA-256 TLS certificate fingerprint for a TV.
func (s *Store) GetTVFingerprint(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.secrets.TVTLSFingerprints[id]
}

// SetTVFingerprint persists the TOFU SHA-256 TLS certificate fingerprint for a TV.
func (s *Store) SetTVFingerprint(id, fp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.state.TVs[id]; ok && fp != "" {
		s.secrets.TVTLSFingerprints[id] = fp
		_ = s.saveSecretsLocked()
	}
}

// SetTVOverride sets or clears (when spec == nil) a TV's override PlaySpec.
func (s *Store) SetTVOverride(id string, spec *PlaySpec) (*TV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tv, ok := s.state.TVs[id]
	if !ok {
		return nil, fmt.Errorf("tv %q not found", id)
	}
	if spec == nil {
		tv.Override = nil
	} else {
		cp := *spec
		cp.MediaIDs = append([]string(nil), spec.MediaIDs...)
		cp.UpdatedAt = time.Now().UnixMilli()
		tv.Override = &cp
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return cloneTV(tv), nil
}

// DeleteTV removes a TV from the registry and deletes its persisted secrets.
func (s *Store) DeleteTV(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.state.TVs[id]; !ok {
		return fmt.Errorf("tv %q not found", id)
	}
	delete(s.state.TVs, id)
	delete(s.secrets.TVClientKeys, id)
	delete(s.secrets.TVTLSFingerprints, id)
	delete(s.secrets.TVDeviceTokens, id)
	_ = s.saveSecretsLocked()
	return s.saveLocked()
}

// GetTV returns a snapshot of a single TV.
func (s *Store) GetTV(id string) (*TV, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tv, ok := s.state.TVs[id]
	if !ok {
		return nil, false
	}
	return cloneTV(tv), true
}

// ListTVs returns all known TVs sorted by Name then ID.
func (s *Store) ListTVs() []*TV {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*TV, 0, len(s.state.TVs))
	for _, tv := range s.state.TVs {
		out = append(out, cloneTV(tv))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// SetDefaultContent updates the global fallback slideshow/video/playlist.
func (s *Store) SetDefaultContent(spec PlaySpec) (PlaySpec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if spec.SlideDurationSec <= 0 {
		spec.SlideDurationSec = 8
	}
	if spec.Mode == "" {
		spec.Mode = "playlist"
	}
	spec.UpdatedAt = time.Now().UnixMilli()
	spec.MediaIDs = append([]string(nil), spec.MediaIDs...)
	s.state.DefaultContent = spec
	if err := s.saveLocked(); err != nil {
		return PlaySpec{}, err
	}
	return s.state.DefaultContent, nil
}

// GetDefaultContent returns the global default content specification.
func (s *Store) GetDefaultContent() PlaySpec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.state.DefaultContent
	cp.MediaIDs = append([]string(nil), cp.MediaIDs...)
	return cp
}

// EffectivePlaySpec resolves what a TV should currently play (override or default),
// expanding empty MediaIDs to all available media items matching the mode.
func (s *Store) EffectivePlaySpec(tvID string) (PlaySpec, []*MediaItem) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	spec := s.state.DefaultContent
	if tv, ok := s.state.TVs[tvID]; ok && tv.Override != nil {
		spec = *tv.Override
	}

	var resolved []*MediaItem
	if len(spec.MediaIDs) > 0 {
		for _, id := range spec.MediaIDs {
			if m, ok := s.state.Media[id]; ok {
				cp := *m
				resolved = append(resolved, &cp)
			}
		}
	}

	// Fallback: if no explicit media IDs match, auto-populate from catalog.
	if len(resolved) == 0 {
		all := s.listMediaLocked()
		for _, m := range all {
			if spec.Mode == "slideshow" && m.Type != "image" {
				continue
			}
			if spec.Mode == "video" && m.Type != "video" {
				continue
			}
			cp := *m
			resolved = append(resolved, &cp)
		}
		if len(resolved) == 0 {
			resolved = all
		}
	}

	spec.MediaIDs = make([]string, len(resolved))
	for i, m := range resolved {
		spec.MediaIDs[i] = m.ID
	}
	return spec, resolved
}

// ListMedia returns all media items sorted by name.
func (s *Store) ListMedia() []*MediaItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listMediaLocked()
}

func (s *Store) listMediaLocked() []*MediaItem {
	out := make([]*MediaItem, 0, len(s.state.Media))
	for _, m := range s.state.Media {
		cp := *m
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Filename < out[j].Filename
	})
	return out
}

// GetMedia returns a registered MediaItem by ID.
func (s *Store) GetMedia(id string) (*MediaItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.state.Media[id]
	if !ok {
		return nil, false
	}
	cp := *m
	return &cp, true
}

// AddMediaFile registers a newly uploaded file in mediaDir.
func (s *Store) AddMediaFile(filename string, size int64, uploadedBy string) (*MediaItem, error) {
	if strings.HasPrefix(filename, ".") {
		return nil, fmt.Errorf("invalid media filename %q", filename)
	}
	mediaType, mimeType := classifyFile(filename)
	if mediaType == "" {
		return nil, fmt.Errorf("unsupported media extension for %q", filename)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item := &MediaItem{
		ID:         filename,
		Name:       strings.TrimSuffix(filename, filepath.Ext(filename)),
		Filename:   filename,
		Type:       mediaType,
		MimeType:   mimeType,
		Size:       size,
		UploadedBy: uploadedBy,
		UploadedAt: time.Now(),
	}
	s.state.Media[filename] = item
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	cp := *item
	return &cp, nil
}

// DeleteMedia removes a media file from disk and catalog.
func (s *Store) DeleteMedia(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.state.Media[id]
	if !ok {
		return fmt.Errorf("media %q not found", id)
	}
	_ = os.Remove(filepath.Join(s.mediaDir, m.Filename))
	delete(s.state.Media, id)
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.dataFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.dataFile)
}

func (s *Store) saveSecretsLocked() error {
	raw, err := json.MarshalIndent(s.secrets, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.secretsFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.secretsFile)
}

func (s *Store) pruneIfFullLocked() {
	for len(s.state.TVs) >= maxTVs {
		var oldestID string
		var oldestTime time.Time
		for id, tv := range s.state.TVs {
			if tv.Online {
				continue
			}
			if oldestID == "" || tv.LastSeen.Before(oldestTime) {
				oldestID = id
				oldestTime = tv.LastSeen
			}
		}
		if oldestID == "" {
			return
		}
		delete(s.state.TVs, oldestID)
	}
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func cloneTV(tv *TV) *TV {
	cp := *tv
	if tv.Override != nil {
		ov := *tv.Override
		ov.MediaIDs = append([]string(nil), tv.Override.MediaIDs...)
		cp.Override = &ov
	}
	return &cp
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ':' || r == '.' {
			b.WriteRune('-')
		}
		if b.Len() >= 36 {
			break
		}
	}
	return b.String()
}
