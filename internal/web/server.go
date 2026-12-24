package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"vexel/internal/auth"
	"vexel/internal/config"
	"vexel/internal/hub"
	"vexel/internal/lg"
	"vexel/internal/store"
	"vexel/internal/ws"
)

//go:embed static/admin/* static/player/* static/cast/* static/fonts/*
var embeddedStatic embed.FS

const (
	sessionCookieName = "vexel_session"
	sessionTTL        = 24 * time.Hour
	maxJSONBodyBytes  = 1 << 20 // 1 MiB
	totpIssuer        = "Vexel"
	maxPendingSetups  = 16
)

type pendingAdminSetup struct {
	username   string
	password   string
	totpSecret string
	expiresAt  time.Time
}

// Server serves the Admin Control Centre, Player web app, REST API, WebSockets, and media.
type Server struct {
	cfg            config.Config
	store          *store.Store
	hub            *hub.Hub
	mux            *http.ServeMux
	allowedOrigins map[string]bool
	trustedNets    []*net.IPNet
	trustedIPs     []net.IP
	loginLimiter   *auth.LoginLimiter

	setupMu       sync.Mutex
	pendingSetups map[string]*pendingAdminSetup
}

// NewServer builds the HTTP handler tree for the TV Control Centre.
func NewServer(cfg config.Config, st *store.Store, h *hub.Hub) *Server {
	if _, _, err := st.EnsureSecrets(cfg.AdminToken, cfg.PlayerToken); err != nil {
		log.Printf("warning: failed to persist secrets: %v", err)
	}

	s := &Server{
		cfg:            cfg,
		store:          st,
		hub:            h,
		mux:            http.NewServeMux(),
		allowedOrigins: parseListSet(cfg.CORSOrigins),
		loginLimiter:   auth.NewLoginLimiter(5, 5*time.Minute, 5*time.Minute),
		pendingSetups:  make(map[string]*pendingAdminSetup),
	}
	s.trustedNets, s.trustedIPs = parseTrustedProxies(cfg.TrustedProxies)
	s.routes()
	return s
}

// Handler returns the root http.Handler wrapped with HTTPS redirect, security headers, and strict CORS.
func (s *Server) Handler() http.Handler {
	return s.withRedirectHTTPS(s.withSecurityHeaders(s.withCORS(s.mux)))
}

func (s *Server) routes() {
	adminFS, _ := fs.Sub(embeddedStatic, "static/admin")
	playerFS, _ := fs.Sub(embeddedStatic, "static/player")
	castFS, _ := fs.Sub(embeddedStatic, "static/cast")

	fontFS, _ := fs.Sub(embeddedStatic, "static/fonts")
	s.mux.Handle("GET /fonts/", http.StripPrefix("/fonts/", http.FileServer(http.FS(fontFS))))
	s.mux.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServer(http.FS(adminFS))))
	s.mux.Handle("GET /player/", http.StripPrefix("/player/", http.FileServer(http.FS(playerFS))))
	s.mux.Handle("GET /cast/", http.StripPrefix("/cast/", http.FileServer(http.FS(castFS))))
	s.mux.HandleFunc("GET /player", func(w http.ResponseWriter, r *http.Request) {
		target := "/player/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
	s.mux.HandleFunc("GET /cast", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cast/", http.StatusMovedPermanently)
	})
	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(adminFS, "index.html")
		if err != nil {
			http.Error(w, "admin UI missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})

	// White-label branding (public: needed before sign-in)
	s.mux.HandleFunc("GET /api/branding", s.handleBranding)
	s.mux.HandleFunc("GET /brand/logo", s.handleBrandLogo)
	s.mux.HandleFunc("GET /brand/theme.css", s.handleThemeCSS)
	s.mux.HandleFunc("PUT /api/branding/color", s.requireAdmin(s.handleSetBrandColor))
	s.mux.HandleFunc("PUT /api/branding", s.requireAdmin(s.handleSetBrandName))
	s.mux.HandleFunc("PUT /api/branding/logo", s.requireAdmin(s.handleUploadLogo))
	s.mux.HandleFunc("DELETE /api/branding/logo", s.requireAdmin(s.handleDeleteLogo))

	// Auth & initial setup endpoints
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetupBegin)
	s.mux.HandleFunc("POST /api/auth/setup/verify", s.handleAuthSetupVerify)
	s.mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	// WebSockets
	s.mux.HandleFunc("GET /ws/tv", s.handleTVWS)
	s.mux.HandleFunc("GET /ws/admin", s.requireAuth(s.handleAdminWS))
	s.mux.HandleFunc("GET /ws/cast", s.requireAuth(s.handleCastWS))

	// Media streaming & Signage SI Server .ipk distribution
	s.mux.HandleFunc("GET /media/{filename}", s.requireMediaAccess(s.handleServeMedia))
	s.mux.HandleFunc("GET /app/player.ipk", s.handleServeIPK)

	// Role-scoped REST API
	s.mux.HandleFunc("GET /api/state", s.requireAuth(s.handleGetState))
	s.mux.HandleFunc("POST /api/discover", s.requireAdmin(s.handleDiscover))

	// User management (Admin only)
	s.mux.HandleFunc("GET /api/users", s.requireAdmin(s.handleListUsers))
	s.mux.HandleFunc("POST /api/users", s.requireAdmin(s.handleCreateUser))
	s.mux.HandleFunc("PATCH /api/users/{id}", s.requireAdmin(s.handleUpdateUser))
	s.mux.HandleFunc("DELETE /api/users/{id}", s.requireAdmin(s.handleDeleteUser))

	// Pending TV admission (Admin only)
	s.mux.HandleFunc("GET /api/tvs/pending", s.requireAdmin(s.handleListPendingTVs))
	s.mux.HandleFunc("POST /api/tvs/pending/{tempId}/approve", s.requireAdmin(s.handleApprovePendingTV))
	s.mux.HandleFunc("POST /api/tvs/pending/{tempId}/reject", s.requireAdmin(s.handleRejectPendingTV))

	// Media management (Admin + Manager)
	s.mux.HandleFunc("POST /api/media/upload", s.requireRole(s.handleUploadMedia, store.RoleAdmin, store.RoleManager))
	s.mux.HandleFunc("POST /api/media/rescan", s.requireAdmin(s.handleRescanMedia))
	s.mux.HandleFunc("DELETE /api/media/{id}", s.requireRole(s.handleDeleteMedia, store.RoleAdmin, store.RoleManager))
	s.mux.HandleFunc("PUT /api/default-content", s.requireAdmin(s.handleSetDefaultContent))

	// TV playback & commands (role-checked per TV inside handlers)
	s.mux.HandleFunc("POST /api/tvs/{id}/play", s.requireRole(s.handlePlayOnTV, store.RoleAdmin, store.RoleManager))
	s.mux.HandleFunc("POST /api/tvs/{id}/default", s.requireRole(s.handleRevertTVDefault, store.RoleAdmin, store.RoleManager))
	s.mux.HandleFunc("POST /api/tvs/{id}/command", s.requireAuth(s.handleTVCommand))
	s.mux.HandleFunc("PATCH /api/tvs/{id}", s.requireAdmin(s.handleUpdateTV))
	s.mux.HandleFunc("DELETE /api/tvs/{id}", s.requireAdmin(s.handleDeleteTV))
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	u, _ := s.authUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"needsSetup":    !s.store.HasUsers(),
		"authenticated": u != nil,
		"user":          u,
	})
}

func (s *Server) handleAuthSetupBegin(w http.ResponseWriter, r *http.Request) {
	if s.store.HasUsers() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "initial admin setup already completed"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	uname := strings.ToLower(strings.TrimSpace(body.Username))
	if len(uname) < 2 || len(uname) > 32 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username must be 2-32 characters"})
		return
	}
	if len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 8 characters"})
		return
	}

	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate TOTP secret"})
		return
	}
	uri := auth.ProvisioningURI(s.totpIssuerName(), uname, secret)
	qrSVG, err := auth.QRCodeSVG(uri)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate QR code"})
		return
	}

	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start setup"})
		return
	}
	setupToken := hex.EncodeToString(tokenBytes)

	now := time.Now()
	s.setupMu.Lock()
	for k, p := range s.pendingSetups {
		if now.After(p.expiresAt) {
			delete(s.pendingSetups, k)
		}
	}
	if len(s.pendingSetups) >= maxPendingSetups {
		s.setupMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many setup attempts; wait 10 minutes"})
		return
	}
	s.pendingSetups[setupToken] = &pendingAdminSetup{
		username:   uname,
		password:   body.Password,
		totpSecret: secret,
		expiresAt:  now.Add(10 * time.Minute),
	}
	s.setupMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"setupToken": setupToken,
		"username":   uname,
		"secret":     secret,
		"otpauthUri": uri,
		"qrSvg":      qrSVG,
	})
}

func (s *Server) handleAuthSetupVerify(w http.ResponseWriter, r *http.Request) {
	if s.store.HasUsers() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "initial admin setup already completed"})
		return
	}
	var body struct {
		SetupToken string `json:"setupToken"`
		TOTPCode   string `json:"totpCode"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ip, now := s.clientIP(r), time.Now()
	if !s.loginLimiter.Allow(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts; please wait 5 minutes"})
		return
	}
	s.setupMu.Lock()
	ps := s.pendingSetups[body.SetupToken]
	s.setupMu.Unlock()

	if ps == nil || now.After(ps.expiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "setup session expired; restart admin setup"})
		return
	}
	ok, step := auth.VerifyTOTP(ps.totpSecret, body.TOTPCode, now, 0)
	if !ok {
		s.loginLimiter.RecordFailure(ip, now)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid code; check your device clock and try again"})
		return
	}

	user, err := s.store.CreateUser(ps.username, ps.password, store.RoleAdmin, nil, nil, ps.totpSecret, true)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if err := s.store.MarkTOTPStepUsed(user.ID, step); err != nil {
		log.Printf("warning: failed to record setup code: %v", err)
	}
	s.setupMu.Lock()
	clear(s.pendingSetups)
	s.setupMu.Unlock()

	s.setSessionCookie(w, r, user)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": user})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totpCode"`
		Token    string `json:"token"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ip := s.clientIP(r)
	unameKey := strings.ToLower(strings.TrimSpace(body.Username))
	limKey := ip + "|" + unameKey
	now := time.Now()
	if !s.loginLimiter.Allow(limKey, now) || !s.loginLimiter.Allow(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed login attempts; please wait 5 minutes"})
		return
	}

	// Optional CLI/test override token support when explicitly configured.
	if tok := strings.TrimSpace(body.Token); tok != "" && s.store.GetAdminToken() != "" {
		if constantTimeEqual(tok, s.store.GetAdminToken()) {
			s.loginLimiter.Reset(limKey)
			s.loginLimiter.Reset(ip)
			cliAdmin := &store.User{ID: "", Username: "cli-admin", Role: store.RoleAdmin, TOTPEnabled: true}
			s.setSessionCookie(w, r, cliAdmin)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": cliAdmin})
			return
		}
		s.loginLimiter.RecordFailure(limKey, now)
		s.loginLimiter.RecordFailure(ip, now)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}

	if !s.store.HasUsers() {
		writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "initial admin setup required"})
		return
	}

	user, err := s.store.AuthenticateUser(body.Username, body.Password, body.TOTPCode, now)
	if err != nil {
		if errors.Is(err, store.ErrTOTPRequired) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":        "TOTP code required for admin login",
				"totpRequired": true,
			})
			return
		}
		var enroll *store.EnrollError
		if errors.As(err, &enroll) {
			uri := auth.ProvisioningURI(s.totpIssuerName(), enroll.Username, enroll.Secret)
			qrSVG, qrErr := auth.QRCodeSVG(uri)
			if qrErr != nil {
				log.Printf("warning: QR generation failed: %v", qrErr)
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":          "set up your authenticator app to finish signing in",
				"enrollRequired": true,
				"secret":         enroll.Secret,
				"qrSvg":          qrSVG,
			})
			return
		}
		s.loginLimiter.RecordFailure(limKey, now)
		s.loginLimiter.RecordFailure(ip, now)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}

	s.loginLimiter.Reset(limKey)
	s.loginLimiter.Reset(ip)
	s.setSessionCookie(w, r, user)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": user})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.authUser(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		next(w, r)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireRole(next, store.RoleAdmin)
}

func (s *Server) requireRole(next http.HandlerFunc, roles ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.authUser(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		for _, allowed := range roles {
			if u.Role == allowed {
				next(w, r)
				return
			}
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permissions"})
	}
}

func (s *Server) requireMediaAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if u, ok := s.authUser(r); ok && (u.Role == store.RoleAdmin || u.Role == store.RoleManager) {
			next(w, r)
			return
		}
		if s.isApprovedTVMediaReq(r) {
			next(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
	}
}

func (s *Server) authUser(r *http.Request) (*store.User, bool) {
	if tok := bearerToken(r); tok != "" && s.store.GetAdminToken() != "" {
		if constantTimeEqual(tok, s.store.GetAdminToken()) {
			return &store.User{ID: "", Username: "cli-admin", Role: store.RoleAdmin, TOTPEnabled: true}, true
		}
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	userID, epoch, ok := s.verifySessionCookie(c.Value, time.Now())
	if !ok {
		return nil, false
	}
	if userID == "" {
		if s.store.GetAdminToken() != "" {
			return &store.User{ID: "", Username: "cli-admin", Role: store.RoleAdmin, TOTPEnabled: true}, true
		}
		return nil, false
	}
	u, exists := s.store.GetUser(userID)
	if !exists {
		return nil, false
	}
	curEpoch, hasSec := s.store.GetUserSessionEpoch(userID)
	if !hasSec || curEpoch != epoch {
		return nil, false
	}
	return u, true
}

func (s *Server) isApprovedTVMediaReq(r *http.Request) bool {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		tok = bearerToken(r)
	}
	if tok == "" {
		return false
	}
	if ptok := s.store.GetPlayerToken(); ptok != "" && constantTimeEqual(tok, ptok) {
		return true
	}
	return s.store.VerifyAnyTVToken(tok)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, u *store.User) {
	var epoch int64 = 1
	if u.ID != "" {
		if ep, ok := s.store.GetUserSessionEpoch(u.ID); ok {
			epoch = ep
		}
	}
	val := s.issueSessionCookie(u.ID, epoch, time.Now().Add(sessionTTL))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

func (s *Server) issueSessionCookie(userID string, epoch int64, expires time.Time) string {
	payload := fmt.Sprintf("%s|%d|%d", userID, epoch, expires.Unix())
	mac := hmac.New(sha256.New, []byte(s.store.GetSessionSecret()))
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "|" + sig
}

func (s *Server) verifySessionCookie(val string, now time.Time) (userID string, epoch int64, ok bool) {
	parts := strings.Split(val, "|")
	if len(parts) != 4 {
		return "", 0, false
	}
	ep, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, false
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.Unix() > expUnix {
		return "", 0, false
	}
	sigBytes, err := hex.DecodeString(parts[3])
	if err != nil {
		return "", 0, false
	}
	payload := parts[0] + "|" + parts[1] + "|" + parts[2]
	mac := hmac.New(sha256.New, []byte(s.store.GetSessionSecret()))
	_, _ = mac.Write([]byte(payload))
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		return "", 0, false
	}
	return parts[0], ep, true
}

func (s *Server) checkSameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	if s.allowedOrigins[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// --- User Management (Admin only) ---

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"users": s.store.ListUsers()})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username      string   `json:"username"`
		Password      string   `json:"password"`
		Role          string   `json:"role"`
		AllowedTVs    []string `json:"allowedTvs"`
		AllowedGroups []string `json:"allowedGroups"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	user, err := s.store.CreateUser(body.Username, body.Password, body.Role, body.AllowedTVs, body.AllowedGroups, "", false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Role          string   `json:"role"`
		AllowedTVs    []string `json:"allowedTvs"`
		AllowedGroups []string `json:"allowedGroups"`
		Password      string   `json:"password"`
		RotateTOTP    bool     `json:"rotateTotp"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	existing, ok := s.store.GetUser(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}

	updated, err := s.store.UpdateUser(id, body.Role, body.AllowedTVs, body.AllowedGroups, body.Password, body.RotateTOTP)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Password != "" || body.RotateTOTP || (body.Role != "" && body.Role != existing.Role) {
		s.hub.KickUserSessions(id)
	}
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if actor, ok := s.authUser(r); ok && actor.ID == id {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete your own active admin account"})
		return
	}
	if err := s.store.DeleteUser(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.hub.KickUserSessions(id)
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Pending TV Admission (Admin only) ---

func (s *Server) handleListPendingTVs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"pendingTvs": s.hub.ListPending()})
}

func (s *Server) handleApprovePendingTV(w http.ResponseWriter, r *http.Request) {
	tempID := r.PathValue("tempId")
	var body struct {
		Name  string `json:"name"`
		Group string `json:"group"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	tv, err := s.hub.ApprovePending(
		tempID,
		truncateStr(strings.TrimSpace(body.Name), 80),
		truncateStr(strings.TrimSpace(body.Group), 40),
	)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tv": tv})
}

func (s *Server) handleRejectPendingTV(w http.ResponseWriter, r *http.Request) {
	tempID := r.PathValue("tempId")
	if err := s.hub.RejectPending(tempID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- WebSocket Handlers ---

func (s *Server) handleTVWS(w http.ResponseWriter, r *http.Request) {
	conn, err := ws.Upgrade(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	remoteIP := s.clientIP(r)
	tvID := sanitizeDeviceID(r.URL.Query().Get("id"))
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	displayType := sanitizeDisplayType(r.URL.Query().Get("type"))
	model := truncateStr(strings.TrimSpace(r.URL.Query().Get("model")), 80)
	mac := normalizeMAC(r.URL.Query().Get("mac"))

	admitted := false
	if tvID != "" && tok != "" && s.store.VerifyTVToken(tvID, tok) {
		log.Printf("TV reconnected (verified): id=%s ip=%s type=%s", tvID, remoteIP, displayType)
		s.store.UpsertPlayerTV(tvID, remoteIP, mac, displayType, model)
		s.hub.RegisterPlayer(tvID, conn)
		s.hub.SyncTV(tvID)
		admitted = true
	} else if tok != "" && s.store.GetPlayerToken() != "" && constantTimeEqual(tok, s.store.GetPlayerToken()) {
		// Explicit CLI enrollment token bypass: auto-approve and issue per-TV credential.
		tv, devTok, err := s.store.ApprovePendingTV(tvID, remoteIP, mac, displayType, model, "", "")
		if err == nil {
			tvID = tv.ID
			_ = conn.WriteJSON(hub.ServerMessage{Type: "admitted", DeviceID: tv.ID, DeviceToken: devTok})
			s.hub.RegisterPlayer(tv.ID, conn)
			s.hub.SyncTV(tv.ID)
			admitted = true
		}
	}

	if !admitted {
		info := s.hub.RegisterPending(tvID, remoteIP, mac, displayType, model, conn)
		log.Printf("TV pending approval: tempId=%s code=%s ip=%s type=%s", info.TempID, info.PairingCode, remoteIP, displayType)
	}

	done := make(chan struct{})
	defer func() {
		close(done)
		s.hub.UnregisterConn(conn)
		_ = conn.Close()
	}()

	// Keep WebSocket alive during long video playback (>90s).
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := conn.WritePing(); err != nil {
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if err != io.EOF {
				log.Printf("TV WS read closed (%s): %v", s.hub.PlayerIDForConn(conn), err)
			}
			return
		}

		var msg hub.PlayerInbound
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}

		curTV := s.hub.PlayerIDForConn(conn)
		switch msg.Type {
		case "ping":
			_ = conn.WriteJSON(map[string]string{"type": "pong"})
		case "hello":
			dt := sanitizeDisplayType(msg.DisplayType)
			m := truncateStr(strings.TrimSpace(msg.Model), 80)
			mc := normalizeMAC(msg.MAC)
			prefID := sanitizeDeviceID(msg.DeviceID)
			helloTok := strings.TrimSpace(msg.DeviceToken)

			if curTV != "" {
				s.store.UpsertPlayerTV(curTV, remoteIP, mc, dt, m)
				s.hub.BroadcastAdminState()
				continue
			}

			// Not admitted yet: check if hello carries a valid per-TV credential.
			if prefID != "" && helloTok != "" && s.store.VerifyTVToken(prefID, helloTok) {
				s.hub.UnregisterConn(conn)
				s.store.UpsertPlayerTV(prefID, remoteIP, mc, dt, m)
				s.hub.RegisterPlayer(prefID, conn)
				s.hub.SyncTV(prefID)
				log.Printf("TV admitted via stored token: id=%s ip=%s", prefID, remoteIP)
				continue
			}

			s.hub.UpdatePendingInfo(conn, prefID, mc, dt, m)
		case "status":
			if curTV != "" {
				if msg.Status.Error != "" {
					log.Printf("TV player notice (%s, state=%s): %s [item=%s]", curTV, msg.Status.State, msg.Status.Error, msg.Status.CurrentID)
				}
				s.store.UpdateTVStatus(curTV, msg.Status)
				s.hub.BroadcastAdminState()
			}
		}
	}
}

func (s *Server) handleAdminWS(w http.ResponseWriter, r *http.Request) {
	u, ok := s.authUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	conn, err := ws.UpgradeChecked(w, r, s.checkSameOrigin)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	s.hub.RegisterAdmin(u.ID, conn)

	done := make(chan struct{})
	defer func() {
		close(done)
		s.hub.UnregisterAdmin(conn)
		_ = conn.Close()
	}()

	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := conn.WritePing(); err != nil {
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (s *Server) handleCastWS(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	conn, err := ws.UpgradeChecked(w, r, s.checkSameOrigin)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	remoteIP := s.clientIP(r)
	castID := fmt.Sprintf("cast-%d", time.Now().UnixNano())
	log.Printf("Caster connected: id=%s user=%s ip=%s", castID, user.Username, remoteIP)

	defer func() {
		log.Printf("Caster disconnected: id=%s ip=%s", castID, remoteIP)
		s.hub.StopCast(castID)
		_ = conn.Close()
	}()

	_ = conn.WriteJSON(map[string]any{
		"type":   "hello",
		"castId": castID,
		"tvs":    s.store.FilterTVsForUser(user),
	})

	for {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		op, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if op == ws.OpBinary {
			s.hub.RelayCastFrame(castID, raw)
			continue
		}

		var msg struct {
			Type    string   `json:"type"`
			Label   string   `json:"label"`
			Targets []string `json:"targets"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "ping":
			_ = conn.WriteJSON(map[string]string{"type": "pong"})
		case "start":
			// Re-fetch current user permissions in case admin updated them mid-session.
			curUser := user
			if user.ID != "" {
				fresh, exists := s.store.GetUser(user.ID)
				if !exists {
					_ = conn.WriteJSON(map[string]any{"type": "error", "error": "user account removed"})
					return
				}
				curUser = fresh
			}

			var authorizedTargets []string
			var denied bool
			for _, tid := range msg.Targets {
				tv, exists := s.store.GetTV(tid)
				if !exists || !store.CanUserAccessTV(curUser, tv) {
					denied = true
					break
				}
				authorizedTargets = append(authorizedTargets, tid)
			}
			if denied {
				_ = conn.WriteJSON(map[string]any{"type": "error", "error": "one or more target TVs are not permitted for your account"})
				continue
			}

			label := truncateStr(strings.TrimSpace(msg.Label), 64)
			started := s.hub.StartCast(castID, label, authorizedTargets)
			log.Printf("Cast started: id=%s user=%s label=%q targets=%v", castID, curUser.Username, label, started)
			_ = conn.WriteJSON(map[string]any{
				"type":    "started",
				"castId":  castID,
				"targets": started,
			})
		case "stop":
			log.Printf("Cast stopped: id=%s", castID)
			s.hub.StopCast(castID)
			_ = conn.WriteJSON(map[string]any{"type": "stopped", "castId": castID})
		}
	}
}

func (s *Server) handleServeMedia(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("filename"))
	if name == "" || name == "." || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	item, ok := s.store.GetMedia(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.cfg.MediaDir, item.Filename)
	if _, err := os.Stat(full); err != nil {
		log.Printf("Media not found: %s (%v)", name, err)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", item.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; media-src 'self'; img-src 'self'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, full)
}

func (s *Server) handleServeIPK(w http.ResponseWriter, r *http.Request) {
	if _, err := os.Stat(s.cfg.IPKPath); err != nil {
		http.Error(w, "player.ipk has not been packaged yet; run webos-app/scripts/package-ipk.sh", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="player.ipk"`)
	http.ServeFile(w, r, s.cfg.IPKPath)
}

func (s *Server) handleGetState(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	_, ipkErr := os.Stat(s.cfg.IPKPath)
	host := s.cfg.PublicHost
	if host == "" {
		host = r.Host
	}
	lanIPs := localIPv4s()
	tlsHost := hostOnly(host)
	if (tlsHost == "" || tlsHost == "localhost" || tlsHost == "127.0.0.1") && len(lanIPs) > 0 {
		tlsHost = lanIPs[0]
	}
	tlsPort := strings.TrimPrefix(s.cfg.TLSListenAddr, ":")
	tlsCastURL := ""
	if tlsPort != "" && tlsHost != "" {
		tlsCastURL = fmt.Sprintf("https://%s:%s/cast/", tlsHost, tlsPort)
	}

	resp := map[string]any{
		"user": user,
		"tvs":  s.store.FilterTVsForUser(user),
	}

	switch user.Role {
	case store.RoleAdmin:
		resp["pendingTvs"] = s.hub.ListPending()
		resp["media"] = s.store.ListMedia()
		resp["defaultContent"] = s.store.GetDefaultContent()
		resp["users"] = s.store.ListUsers()
		resp["server"] = map[string]any{
			"host":       host,
			"lanIPs":     lanIPs,
			"ipkReady":   ipkErr == nil,
			"siUrl":      fmt.Sprintf("http://%s/app/player.ipk", host),
			"playerUrl":  fmt.Sprintf("http://%s/player/", host),
			"castUrl":    fmt.Sprintf("http://%s/cast/", host),
			"tlsCastUrl": tlsCastURL,
		}
	case store.RoleManager:
		resp["media"] = s.store.ListMedia()
		resp["defaultContent"] = s.store.GetDefaultContent()
		resp["server"] = map[string]any{
			"host":       host,
			"castUrl":    fmt.Sprintf("http://%s/cast/", host),
			"tlsCastUrl": tlsCastURL,
		}
	default: // RoleCast
		resp["server"] = map[string]any{
			"host":       host,
			"castUrl":    fmt.Sprintf("http://%s/cast/", host),
			"tlsCastUrl": tlsCastURL,
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	found, err := lg.DiscoverSSDP(ctx, 2*time.Second)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for _, item := range found {
		s.store.UpsertSSDPTV(item.USN, item.IP, item.Model)
	}
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{
		"discovered": found,
		"tvs":        s.store.ListTVs(),
	})
}

func (s *Server) handleUploadMedia(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	maxMB := s.cfg.MaxUploadMB
	if maxMB <= 0 {
		maxMB = 512
	}
	maxBytes := int64(maxMB) << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		status := http.StatusBadRequest
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no files uploaded"})
		return
	}

	uploadedBy := user.ID
	if uploadedBy == "" {
		uploadedBy = user.Username
	}

	var added []*store.MediaItem
	for _, fh := range files {
		safeName := sanitizeFilename(fh.Filename)
		if safeName == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid filename"})
			return
		}
		ext := strings.ToLower(filepath.Ext(safeName))
		if !isAllowedMediaExt(ext) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unsupported media extension for %q", safeName)})
			return
		}

		src, err := fh.Open()
		if err != nil {
			continue
		}

		var head [64]byte
		nHead, _ := io.ReadFull(src, head[:])
		if !validateMediaMagic(head[:nHead], ext) {
			_ = src.Close()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("file contents do not match %s media format", ext)})
			return
		}

		dstPath := filepath.Join(s.cfg.MediaDir, safeName)
		dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			_ = src.Close()
			if errors.Is(err, os.ErrExist) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("media file %q already exists", safeName)})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create media file"})
			return
		}

		if nHead > 0 {
			if _, werr := dst.Write(head[:nHead]); werr != nil {
				_ = src.Close()
				_ = dst.Close()
				_ = os.Remove(dstPath)
				continue
			}
		}
		writtenRest, copyErr := io.Copy(dst, src)
		_ = src.Close()
		_ = dst.Close()
		if copyErr != nil {
			_ = os.Remove(dstPath)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": copyErr.Error()})
			return
		}
		item, err := s.store.AddMediaFile(safeName, int64(nHead)+writtenRest, uploadedBy)
		if err != nil {
			_ = os.Remove(dstPath)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		added = append(added, item)
	}

	s.hub.SyncAllTVs()
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "media": s.store.ListMedia()})
}

func (s *Server) handleRescanMedia(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ScanMedia(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.hub.SyncAllTVs()
	writeJSON(w, http.StatusOK, map[string]any{"media": s.store.ListMedia()})
}

func (s *Server) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	id := filepath.Base(r.PathValue("id"))
	item, ok := s.store.GetMedia(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("media %q not found", id)})
		return
	}
	if user.Role != store.RoleAdmin {
		if item.UploadedBy == "" || item.UploadedBy != user.ID {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "managers can only delete media they uploaded"})
			return
		}
	}
	if err := s.store.DeleteMedia(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.hub.SyncAllTVs()
	writeJSON(w, http.StatusOK, map[string]any{"media": s.store.ListMedia()})
}

func (s *Server) handleSetDefaultContent(w http.ResponseWriter, r *http.Request) {
	var spec store.PlaySpec
	if err := decodeJSONBody(w, r, &spec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := normalizePlaySpec(&spec, s.cfg.DefaultSlideSec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved, err := s.store.SetDefaultContent(spec)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.hub.SyncAllTVs()
	writeJSON(w, http.StatusOK, map[string]any{"defaultContent": saved})
}

func (s *Server) handlePlayOnTV(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	id := r.PathValue("id")
	var spec store.PlaySpec
	if err := decodeJSONBody(w, r, &spec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := normalizePlaySpec(&spec, s.cfg.DefaultSlideSec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if id == "all" {
		allowedTVs := s.store.FilterTVsForUser(user)
		if len(allowedTVs) == 0 && user.Role != store.RoleAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "no permitted displays"})
			return
		}
		for _, tv := range allowedTVs {
			s.hub.StopCastForTV(tv.ID)
			_, _ = s.store.SetTVOverride(tv.ID, &spec)
			s.hub.SyncTV(tv.ID)
		}
		s.hub.BroadcastAdminState()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	targetTV, exists := s.store.GetTV(id)
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("tv %q not found", id)})
		return
	}
	if !store.CanUserAccessTV(user, targetTV) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "you do not have permission to manage this display"})
		return
	}

	s.hub.StopCastForTV(id)
	tv, err := s.store.SetTVOverride(id, &spec)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	synced := s.hub.SyncTV(id)
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"tv": tv, "pushedLive": synced})
}

func (s *Server) handleRevertTVDefault(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	id := r.PathValue("id")
	if id == "all" {
		allowedTVs := s.store.FilterTVsForUser(user)
		if len(allowedTVs) == 0 && user.Role != store.RoleAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "no permitted displays"})
			return
		}
		for _, tv := range allowedTVs {
			s.hub.StopCastForTV(tv.ID)
			_, _ = s.store.SetTVOverride(tv.ID, nil)
			s.hub.SyncTV(tv.ID)
		}
		s.hub.BroadcastAdminState()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	targetTV, exists := s.store.GetTV(id)
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("tv %q not found", id)})
		return
	}
	if !store.CanUserAccessTV(user, targetTV) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "you do not have permission to manage this display"})
		return
	}

	s.hub.StopCastForTV(id)
	tv, err := s.store.SetTVOverride(id, nil)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	synced := s.hub.SyncTV(id)
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"tv": tv, "pushedLive": synced})
}

func (s *Server) handleTVCommand(w http.ResponseWriter, r *http.Request) {
	user, _ := s.authUser(r)
	id := r.PathValue("id")
	var req struct {
		Action string `json:"action"`
		Value  any    `json:"value,omitempty"`
		AppID  string `json:"appId,omitempty"`
		URL    string `json:"url,omitempty"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if !isActionAllowedForRole(user.Role, req.Action) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("role %q cannot execute action %q", user.Role, req.Action)})
		return
	}

	var targets []*store.TV
	if id == "all" {
		targets = s.store.FilterTVsForUser(user)
		if len(targets) == 0 && user.Role != store.RoleAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "no permitted displays"})
			return
		}
	} else {
		tv, ok := s.store.GetTV(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "tv not found"})
			return
		}
		if !store.CanUserAccessTV(user, tv) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "you do not have permission to control this display"})
			return
		}
		targets = append(targets, tv)
	}

	results := make([]map[string]any, 0, len(targets))
	for _, tv := range targets {
		res := map[string]any{"id": tv.ID, "action": req.Action}
		switch req.Action {
		case "stop_cast":
			s.hub.StopCastForTV(tv.ID)
			res["ok"] = s.hub.SyncTV(tv.ID)

		case "pause", "resume", "next", "prev", "reload", "mute", "unmute":
			ok := s.hub.SendCommand(tv.ID, req.Action, req.Value)
			res["ok"] = ok
			log.Printf("TV command: user=%s tv=%s action=%s sent=%v", user.Username, tv.ID, req.Action, ok)

		case "volume":
			vol, ok := parseVolume(req.Value)
			if !ok {
				res["ok"] = false
				res["error"] = "volume must be between 0 and 100"
				break
			}
			res["ok"] = s.hub.SendCommand(tv.ID, req.Action, vol)

		case "wake":
			if tv.MAC == "" {
				res["ok"] = false
				res["error"] = "MAC address not set for this TV"
			} else if err := lg.SendWOL(tv.MAC); err != nil {
				res["ok"] = false
				res["error"] = err.Error()
			} else {
				res["ok"] = true
			}

		case "power_off":
			wsOK := s.hub.SendCommand(tv.ID, "power_off", nil)
			if tv.IP != "" && tv.DisplayType != "signage" {
				ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
				opts := lg.SSAPOptions{
					PinnedFingerprint: s.store.GetTVFingerprint(tv.ID),
					AllowInsecureWS:   s.cfg.AllowInsecureSSAP,
				}
				clientKey := s.store.GetClientKey(tv.ID)
				ssapRes, err := lg.TurnOff(ctx, tv.IP, clientKey, opts)
				cancel()
				if ssapRes.ClientKey != "" && ssapRes.ClientKey != clientKey {
					s.store.SetClientKey(tv.ID, ssapRes.ClientKey)
				}
				if ssapRes.TLSFingerprint != "" {
					s.store.SetTVFingerprint(tv.ID, ssapRes.TLSFingerprint)
				}
				if err != nil && !wsOK {
					res["ok"] = false
					res["error"] = err.Error()
				} else {
					res["ok"] = true
				}
			} else {
				res["ok"] = wsOK
			}

		case "launch_app", "launch_browser":
			if tv.IP == "" {
				res["ok"] = false
				res["error"] = "TV IP unknown"
				break
			}
			appID := req.AppID
			var params map[string]any
			if req.Action == "launch_browser" {
				appID = "com.webos.app.browser"
				targetURL := strings.TrimSpace(req.URL)
				if targetURL == "" {
					host := s.cfg.PublicHost
					if host == "" {
						host = r.Host
					}
					targetURL = fmt.Sprintf("http://%s/player/?id=%s&type=browser", host, url.QueryEscape(tv.ID))
				} else if !isValidHTTPURL(targetURL) {
					res["ok"] = false
					res["error"] = "launch_browser url must use http or https with a valid host"
					break
				}
				params = map[string]any{"target": targetURL}
			} else {
				if appID == "" {
					appID = "com.vexel.player"
				}
				if !isValidAppID(appID) {
					res["ok"] = false
					res["error"] = "invalid appId"
					break
				}
			}
			ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
			opts := lg.SSAPOptions{
				PinnedFingerprint: s.store.GetTVFingerprint(tv.ID),
				AllowInsecureWS:   s.cfg.AllowInsecureSSAP,
			}
			clientKey := s.store.GetClientKey(tv.ID)
			ssapRes, err := lg.LaunchApp(ctx, tv.IP, clientKey, appID, params, opts)
			cancel()
			if ssapRes.ClientKey != "" && ssapRes.ClientKey != clientKey {
				s.store.SetClientKey(tv.ID, ssapRes.ClientKey)
			}
			if ssapRes.TLSFingerprint != "" {
				s.store.SetTVFingerprint(tv.ID, ssapRes.TLSFingerprint)
			}
			if err != nil {
				res["ok"] = false
				res["error"] = err.Error()
			} else {
				res["ok"] = true
			}

		case "toast":
			if tv.IP == "" {
				res["ok"] = false
				res["error"] = "TV IP unknown"
				break
			}
			msg, _ := req.Value.(string)
			msg = truncateStr(strings.TrimSpace(msg), 200)
			if msg == "" {
				msg = "Connected to Vexel"
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			opts := lg.SSAPOptions{
				PinnedFingerprint: s.store.GetTVFingerprint(tv.ID),
				AllowInsecureWS:   s.cfg.AllowInsecureSSAP,
			}
			clientKey := s.store.GetClientKey(tv.ID)
			ssapRes, err := lg.ShowToast(ctx, tv.IP, clientKey, msg, opts)
			cancel()
			if ssapRes.ClientKey != "" && ssapRes.ClientKey != clientKey {
				s.store.SetClientKey(tv.ID, ssapRes.ClientKey)
			}
			if ssapRes.TLSFingerprint != "" {
				s.store.SetTVFingerprint(tv.ID, ssapRes.TLSFingerprint)
			}
			if err != nil {
				res["ok"] = false
				res["error"] = err.Error()
			} else {
				res["ok"] = true
			}

		default:
			res["ok"] = false
			res["error"] = "unknown action"
		}
		results = append(results, res)
	}

	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func isActionAllowedForRole(role, action string) bool {
	if role == store.RoleAdmin {
		return true
	}
	if role == store.RoleManager {
		switch action {
		case "stop_cast", "pause", "resume", "next", "prev", "reload", "mute", "unmute", "volume":
			return true
		default:
			return false
		}
	}
	if role == store.RoleCast {
		return action == "stop_cast"
	}
	return false
}

func (s *Server) handleUpdateTV(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Name        string `json:"name"`
		Group       string `json:"group"`
		MAC         string `json:"mac"`
		DisplayType string `json:"displayType"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	mac := strings.TrimSpace(body.MAC)
	if mac != "" {
		hw, err := net.ParseMAC(mac)
		if err != nil || len(hw) != 6 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid 6-byte MAC address"})
			return
		}
		mac = strings.ToUpper(hw.String())
	}
	dt := strings.TrimSpace(body.DisplayType)
	if dt != "" && !isValidDisplayType(dt) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid displayType"})
		return
	}
	tv, err := s.store.UpdateTVMeta(
		id,
		truncateStr(strings.TrimSpace(body.Name), 80),
		truncateStr(strings.TrimSpace(body.Group), 40),
		mac,
		dt,
	)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.hub.SyncTV(id)
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"tv": tv})
}

func (s *Server) handleDeleteTV(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.hub.StopCastForTV(id)
	s.hub.DisconnectPlayer(id)
	if err := s.store.DeleteTV(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) withRedirectHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.RedirectHTTPS && s.cfg.TLSListenAddr != "" && r.TLS == nil {
			p := r.URL.Path
			if p == "/" || strings.HasPrefix(p, "/admin/") || strings.HasPrefix(p, "/cast/") {
				tlsPort := strings.TrimPrefix(s.cfg.TLSListenAddr, ":")
				if tlsPort != "" {
					target := fmt.Sprintf("https://%s:%s%s", hostOnly(r.Host), tlsPort, r.URL.RequestURI())
					http.Redirect(w, r, target, http.StatusPermanentRedirect)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")

		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/media/"):
			w.Header().Set("Content-Security-Policy", "default-src 'none'; media-src 'self'; img-src 'self'; sandbox")
		case strings.HasPrefix(p, "/api/"):
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			w.Header().Set("Cache-Control", "no-store")
		case !strings.HasPrefix(p, "/ws/"):
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
			if !strings.HasPrefix(p, "/app/") {
				w.Header().Set("Cache-Control", "no-cache")
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.allowedOrigins[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Range")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON error: %v", err)
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peerIP := net.ParseIP(host)
	if peerIP != nil && s.isTrustedProxy(peerIP) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			candidate := strings.TrimSpace(parts[0])
			if parsed := net.ParseIP(candidate); parsed != nil {
				return parsed.String()
			}
		}
	}
	return host
}

func (s *Server) isTrustedProxy(ip net.IP) bool {
	for _, tip := range s.trustedIPs {
		if tip.Equal(ip) {
			return true
		}
	}
	for _, n := range s.trustedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.ReplaceAll(base, " ", "_")
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." || strings.HasPrefix(out, ".") {
		return ""
	}
	if strings.TrimSuffix(out, filepath.Ext(out)) == "" {
		return ""
	}
	return out
}

func isAllowedMediaExt(ext string) bool {
	switch ext {
	case ".mp4", ".m4v", ".webm", ".mov", ".mkv", ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
		return true
	default:
		return false
	}
}

// validateMediaMagic verifies that the initial file bytes match the declared media extension.
func validateMediaMagic(head []byte, ext string) bool {
	if len(head) < 2 {
		return false
	}
	switch ext {
	case ".jpg", ".jpeg":
		return len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF
	case ".png":
		return len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n"
	case ".gif":
		return len(head) >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a")
	case ".webp":
		return len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP"
	case ".bmp":
		return head[0] == 'B' && head[1] == 'M'
	case ".mp4", ".m4v", ".mov":
		return len(head) >= 8 && string(head[4:8]) == "ftyp"
	case ".webm", ".mkv":
		return len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3
	default:
		return false
	}
}

func normalizePlaySpec(spec *store.PlaySpec, defaultSlide int) error {
	switch spec.Mode {
	case "", "playlist", "slideshow", "video":
	default:
		return fmt.Errorf("invalid mode %q", spec.Mode)
	}
	if spec.SlideDurationSec <= 0 {
		spec.SlideDurationSec = defaultSlide
	}
	if spec.SlideDurationSec < 2 {
		spec.SlideDurationSec = 2
	}
	if spec.SlideDurationSec > 3600 {
		spec.SlideDurationSec = 3600
	}
	return nil
}

func parseVolume(v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > 100 {
		return 0, false
	}
	return f, true
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func isValidAppID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func isValidDisplayType(dt string) bool {
	switch dt {
	case "consumer", "signage", "browser", "unknown":
		return true
	default:
		return false
	}
}

func sanitizeDisplayType(dt string) string {
	dt = strings.TrimSpace(dt)
	if isValidDisplayType(dt) {
		return dt
	}
	return "unknown"
}

func sanitizeDeviceID(id string) string {
	id = strings.TrimSpace(id)
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	return b.String()
}

func normalizeMAC(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	hw, err := net.ParseMAC(raw)
	if err != nil || len(hw) != 6 {
		return ""
	}
	return strings.ToUpper(hw.String())
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

func constantTimeEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func parseListSet(csv string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(csv, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out[p] = true
		}
	}
	return out
}

func parseTrustedProxies(csv string) ([]*net.IPNet, []net.IP) {
	var nets []*net.IPNet
	var ips []net.IP
	for _, part := range strings.Split(csv, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if strings.Contains(p, "/") {
			if _, ipNet, err := net.ParseCIDR(p); err == nil {
				nets = append(nets, ipNet)
			}
		} else if ip := net.ParseIP(p); ip != nil {
			ips = append(ips, ip)
		}
	}
	return nets, ips
}

func hostOnly(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	return h
}

func localIPv4s() []string {
	var ips []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() {
			continue
		}
		if ip4 := ipNet.IP.To4(); ip4 != nil {
			ips = append(ips, ip4.String())
		}
	}
	return ips
}
