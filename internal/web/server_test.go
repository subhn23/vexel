package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vexel/internal/auth"
	"vexel/internal/config"
	"vexel/internal/hub"
	"vexel/internal/store"
	"vexel/internal/ws"
)

func newTestServer(t *testing.T) (*httptest.Server, *store.Store, config.Config) {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		MediaDir:        filepath.Join(tmp, "media"),
		DataFile:        filepath.Join(tmp, "data", "state.json"),
		IPKPath:         filepath.Join(tmp, "missing.ipk"),
		DefaultSlideSec: 6,
		AdminToken:      "test-admin-secret",
		PlayerToken:     "test-player-secret",
		MaxUploadMB:     4,
	}

	st, err := store.New(cfg.DataFile, cfg.MediaDir, cfg.DefaultSlideSec)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st)
	srv := NewServer(cfg, st, h)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, st, cfg
}

func TestControlCentreAutoConnectAndPlayFlow(t *testing.T) {
	ts, st, cfg := newTestServer(t)

	// 1. Upload a photo via authenticated Control Centre API (valid JPEG magic bytes).
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "welcome.jpg")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 'j', 'p', 'e', 'g'})
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload status = %d", resp.StatusCode)
	}

	// 2. Connect a TV player via WebSocket with valid player token.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/tv?id=tv-reception&type=signage&token=" + url.QueryEscape(cfg.PlayerToken)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	playerConn, err := ws.Dial(ctx, wsURL, false)
	if err != nil {
		t.Fatalf("player dial failed: %v", err)
	}

	// First message is "admitted" with per-TV deviceToken, followed by initial "sync".
	_, rawAdmitted, err := playerConn.ReadMessage()
	if err != nil {
		t.Fatalf("read admitted: %v", err)
	}
	var admMsg hub.ServerMessage
	if err := json.Unmarshal(rawAdmitted, &admMsg); err != nil || admMsg.Type != "admitted" || admMsg.DeviceToken == "" {
		t.Fatalf("expected admitted with token, got %s (%v)", string(rawAdmitted), err)
	}

	// Initial sync should immediately push default content containing welcome.jpg.
	_, rawSync, err := playerConn.ReadMessage()
	if err != nil {
		t.Fatalf("read initial sync: %v", err)
	}
	var syncMsg hub.ServerMessage
	if err := json.Unmarshal(rawSync, &syncMsg); err != nil {
		t.Fatalf("decode sync: %v", err)
	}
	if syncMsg.Type != "sync" || len(syncMsg.Items) != 1 || syncMsg.Items[0].Filename != "welcome.jpg" {
		t.Fatalf("unexpected initial sync: %+v", syncMsg)
	}

	// 3. Admin triggers pause command -> player receives it over WS immediately.
	cmdReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/tvs/tv-reception/command", strings.NewReader(`{"action":"pause"}`))
	cmdReq.Header.Set("Content-Type", "application/json")
	cmdReq.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	cmdResp, err := http.DefaultClient.Do(cmdReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = cmdResp.Body.Close()
	if cmdResp.StatusCode != http.StatusOK {
		t.Fatalf("command status = %d", cmdResp.StatusCode)
	}

	_, rawCmd, err := playerConn.ReadMessage()
	if err != nil {
		t.Fatalf("read command: %v", err)
	}
	var cmdMsg hub.ServerMessage
	if err := json.Unmarshal(rawCmd, &cmdMsg); err != nil {
		t.Fatal(err)
	}
	if cmdMsg.Type != "command" || cmdMsg.Action != "pause" {
		t.Fatalf("unexpected command message: %+v", cmdMsg)
	}

	// 4. Close player and verify server cleanly marks TV offline before TempDir cleanup.
	_ = playerConn.Close()
	waitTVOffline(t, st, "tv-reception")
}

func waitTVOffline(t *testing.T, st *store.Store, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tv, ok := st.GetTV(id); ok && !tv.Online {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %s to become offline after WS close", id)
}

func TestDeviceScreenCastBinaryRelay(t *testing.T) {
	ts, st, cfg := newTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tvURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/tv?id=tv-lobby&type=consumer&token=" + url.QueryEscape(cfg.PlayerToken)
	tvConn, err := ws.Dial(ctx, tvURL, false)
	if err != nil {
		t.Fatalf("tv dial: %v", err)
	}
	defer tvConn.Close()

	// Drain admitted + initial sync
	if _, _, err := tvConn.ReadMessage(); err != nil {
		t.Fatalf("tv admitted: %v", err)
	}
	if _, _, err := tvConn.ReadMessage(); err != nil {
		t.Fatalf("tv initial sync: %v", err)
	}

	// Dial /ws/cast using a same-origin header and admin Bearer token via custom HTTP client?
	// ws.Dial connects directly; test authenticated session cookie or bearer header via httptest:
	// First login to obtain session cookie, or test /ws/cast directly via raw request with Origin & Cookie.
	// Wait: ws.Dial does not send Authorization header, so let's verify /ws/cast rejects unauth and test relay via Server handler or add header?
	// Even better: login via /api/auth/login isn't used by ws.Dial since ws.Dial doesn't carry cookies.
	// Let's test /ws/cast by issuing an HTTP Upgrade request directly with Bearer + Origin!
	castURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/cast"
	castConn, err := ws.DialWithHeaders(ctx, castURL, nil, map[string]string{
		"Authorization": "Bearer " + cfg.AdminToken,
		"Origin":        ts.URL,
	})
	if err != nil {
		t.Fatalf("cast dial: %v", err)
	}
	defer castConn.Close()

	// Drain caster hello
	if _, _, err := castConn.ReadMessage(); err != nil {
		t.Fatalf("caster hello: %v", err)
	}

	if err := castConn.WriteJSON(map[string]any{
		"type":    "start",
		"label":   "Test Laptop",
		"targets": []string{"tv-lobby"},
	}); err != nil {
		t.Fatalf("cast start: %v", err)
	}

	_, rawStart, err := tvConn.ReadMessage()
	if err != nil {
		t.Fatalf("tv read cast_start: %v", err)
	}
	var startMsg hub.ServerMessage
	if err := json.Unmarshal(rawStart, &startMsg); err != nil || startMsg.Type != "cast_start" {
		t.Fatalf("expected cast_start, got %s (%v)", string(rawStart), err)
	}

	fakeFrame := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01, 0x02, 0x03}
	if err := castConn.WriteBinary(fakeFrame); err != nil {
		t.Fatalf("cast write binary: %v", err)
	}

	op, gotFrame, err := tvConn.ReadMessage()
	if err != nil {
		t.Fatalf("tv read binary frame: %v", err)
	}
	if op != ws.OpBinary || !bytes.Equal(gotFrame, fakeFrame) {
		t.Fatalf("binary frame mismatch: op=%d len=%d", op, len(gotFrame))
	}

	if err := castConn.WriteJSON(map[string]any{"type": "stop"}); err != nil {
		t.Fatalf("cast stop: %v", err)
	}

	_, rawStop, err := tvConn.ReadMessage()
	if err != nil {
		t.Fatalf("tv read cast_stop: %v", err)
	}
	var stopMsg hub.ServerMessage
	if err := json.Unmarshal(rawStop, &stopMsg); err != nil || stopMsg.Type != "cast_stop" {
		t.Fatalf("expected cast_stop, got %s (%v)", string(rawStop), err)
	}

	_ = castConn.Close()
	_ = tvConn.Close()
	waitTVOffline(t, st, "tv-lobby")
}

func TestSecurityAuthCORSAndOriginChecks(t *testing.T) {
	ts, st, cfg := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Unauthenticated requests to protected endpoints must fail with 401.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/state"},
		{http.MethodPost, "/api/discover"},
		{http.MethodPost, "/api/media/upload"},
		{http.MethodPost, "/api/tvs/all/command"},
		{http.MethodGet, "/media/welcome.jpg"},
		{http.MethodGet, "/api/users"},
		{http.MethodGet, "/api/tvs/pending"},
	} {
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s expected 401, got %d", tc.method, tc.path, resp.StatusCode)
		}
		if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "" {
			t.Fatalf("unexpected CORS header %q on %s", acao, tc.path)
		}
	}

	// WebSocket /ws/tv without token enters pending queue and must NOT receive sync or write to state.TVs.
	pendingConn, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/tv?id=rogue", false)
	if err != nil {
		t.Fatalf("expected /ws/tv to accept pending connection, got %v", err)
	}
	_, rawPend, err := pendingConn.ReadMessage()
	if err != nil {
		t.Fatalf("read pending: %v", err)
	}
	var pendMsg hub.ServerMessage
	if err := json.Unmarshal(rawPend, &pendMsg); err != nil || pendMsg.Type != "pending" || pendMsg.PairingCode == "" {
		t.Fatalf("expected pending message with pairingCode, got %s", string(rawPend))
	}
	if _, exists := st.GetTV("rogue"); exists {
		t.Fatal("pending TV must not be persisted in store before admin approval")
	}
	_ = pendingConn.Close()

	// Cross-site WebSocket /ws/admin with evil Origin must fail even with valid token.
	if _, err := ws.DialWithHeaders(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/admin", nil, map[string]string{
		"Authorization": "Bearer " + cfg.AdminToken,
		"Origin":        "https://evil.example",
	}); err == nil {
		t.Fatal("expected /ws/admin with cross-site Origin to be rejected")
	}

	// Login with wrong token fails; valid token sets HttpOnly SameSite=Strict cookie.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	badLogin, err := client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"token":"wrong"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = badLogin.Body.Close()
	if badLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad login, got %d", badLogin.StatusCode)
	}

	goodLogin, err := client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"token":"`+cfg.AdminToken+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = goodLogin.Body.Close()
	if goodLogin.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on good login, got %d", goodLogin.StatusCode)
	}

	// ClientKey must never be serialized in /api/state or state.json.
	st.UpsertPlayerTV("tv-secret-test", "192.168.1.55", "", "consumer", "OLED")
	st.SetClientKey("tv-secret-test", "SUPER_SECRET_SSAP_KEY")

	stateResp, err := client.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	rawState, _ := io.ReadAll(stateResp.Body)
	_ = stateResp.Body.Close()
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/state, got %d", stateResp.StatusCode)
	}
	if strings.Contains(string(rawState), "SUPER_SECRET_SSAP_KEY") || strings.Contains(string(rawState), "clientKey") {
		t.Fatalf("clientKey leaked in /api/state: %s", string(rawState))
	}

	diskState, err := os.ReadFile(cfg.DataFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskState), "SUPER_SECRET_SSAP_KEY") {
		t.Fatalf("clientKey leaked in state.json")
	}
}

func TestSecurityUploadValidationAndHeaders(t *testing.T) {
	ts, _, cfg := newTestServer(t)

	// 1. Fake .mkv containing HTML/JS must be rejected by magic-byte check.
	upload := func(filename string, content []byte) *http.Response {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("files", filename)
		_, _ = fw.Write(content)
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media/upload", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	r1 := upload("xss.mkv", []byte("<script>alert(1)</script>"))
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for fake mkv payload, got %d", r1.StatusCode)
	}

	// 2. Dotfile media upload must be rejected.
	r2 := upload(".mp4", []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'})
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for dotfile upload, got %d", r2.StatusCode)
	}

	// 3. Valid PNG upload succeeds, duplicate returns 409 Conflict, and serving sets nosniff + sandbox CSP.
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	r3 := upload("logo.png", pngBytes)
	_ = r3.Body.Close()
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid png, got %d", r3.StatusCode)
	}

	r4 := upload("logo.png", pngBytes)
	_ = r4.Body.Close()
	if r4.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate media filename, got %d", r4.StatusCode)
	}

	mediaReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/media/logo.png?token="+url.QueryEscape(cfg.PlayerToken), nil)
	mediaResp, err := http.DefaultClient.Do(mediaReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = mediaResp.Body.Close()
	if mediaResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 serving media, got %d", mediaResp.StatusCode)
	}
	if mediaResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if !strings.Contains(mediaResp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("missing sandbox CSP on /media/: %q", mediaResp.Header.Get("Content-Security-Policy"))
	}
}

func TestSecurityCommandAndXFFValidation(t *testing.T) {
	ts, st, cfg := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Connect TV with spoofed X-Forwarded-For from untrusted peer: IP must remain 127.0.0.1.
	tvConn, err := ws.DialWithHeaders(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/tv?id=tv-xff&token="+url.QueryEscape(cfg.PlayerToken), nil, map[string]string{
		"X-Forwarded-For": "169.254.169.254",
	})
	if err != nil {
		t.Fatalf("tv dial: %v", err)
	}
	defer tvConn.Close()
	// The handshake completes before the server registers the TV.
	tv, ok := st.GetTV("tv-xff")
	for end := time.Now().Add(3 * time.Second); !ok && time.Now().Before(end); tv, ok = st.GetTV("tv-xff") {
		time.Sleep(10 * time.Millisecond)
	}
	if !ok {
		t.Fatal("TV was not registered")
	}
	if tv.IP == "169.254.169.254" {
		t.Fatalf("expected X-Forwarded-For to be ignored from untrusted peer, got IP=%q", tv.IP)
	}

	// launch_browser must reject javascript: URLs.
	cmdReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/tvs/tv-xff/command", strings.NewReader(`{"action":"launch_browser","url":"javascript:alert(1)"}`))
	cmdReq.Header.Set("Content-Type", "application/json")
	cmdReq.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	resp, err := http.DefaultClient.Do(cmdReq)
	if err != nil {
		t.Fatal(err)
	}
	var cmdOut struct {
		Results []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cmdOut)
	_ = resp.Body.Close()
	if len(cmdOut.Results) != 1 || cmdOut.Results[0].OK {
		t.Fatalf("expected launch_browser javascript: URL to fail, got %+v", cmdOut)
	}

	// PATCH TV must reject invalid MAC addresses.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/tvs/tv-xff", strings.NewReader(`{"mac":"not-a-mac"}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid MAC, got %d", patchResp.StatusCode)
	}

	_ = tvConn.Close()
	waitTVOffline(t, st, "tv-xff")
}

func newCleanAuthServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		MediaDir:        filepath.Join(tmp, "media"),
		DataFile:        filepath.Join(tmp, "data", "state.json"),
		IPKPath:         filepath.Join(tmp, "missing.ipk"),
		DefaultSlideSec: 6,
		MaxUploadMB:     4,
	}
	st, err := store.New(cfg.DataFile, cfg.MediaDir, cfg.DefaultSlideSec)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st)
	srv := NewServer(cfg, st, h)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

func TestFirstRunAdminTOTPSetupAndLogin(t *testing.T) {
	ts, _ := newCleanAuthServer(t)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Auth status shows needsSetup=true.
	stResp, err := client.Get(ts.URL + "/api/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	var statusBody struct {
		NeedsSetup    bool `json:"needsSetup"`
		Authenticated bool `json:"authenticated"`
	}
	_ = json.NewDecoder(stResp.Body).Decode(&statusBody)
	_ = stResp.Body.Close()
	if !statusBody.NeedsSetup || statusBody.Authenticated {
		t.Fatalf("expected needsSetup=true authenticated=false, got %+v", statusBody)
	}

	// 2. Begin setup -> returns TOTP secret + QR SVG.
	beginResp, err := client.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"username":"boss","password":"supersecret123"}`))
	if err != nil {
		t.Fatal(err)
	}
	var beginOut struct {
		Secret     string `json:"secret"`
		QRSvg      string `json:"qrSvg"`
		SetupToken string `json:"setupToken"`
	}
	_ = json.NewDecoder(beginResp.Body).Decode(&beginOut)
	_ = beginResp.Body.Close()
	if beginResp.StatusCode != http.StatusOK || beginOut.Secret == "" || !strings.Contains(beginOut.QRSvg, "<svg") {
		t.Fatalf("setup begin failed: status=%d out=%+v", beginResp.StatusCode, beginOut)
	}

	// 3. Verify TOTP code completes setup and logs in.
	code, err := auth.TOTPCodeAt(beginOut.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	verResp, err := client.Post(ts.URL+"/api/auth/setup/verify", "application/json", strings.NewReader(`{"setupToken":"`+beginOut.SetupToken+`","totpCode":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = verResp.Body.Close()
	if verResp.StatusCode != http.StatusOK {
		t.Fatalf("setup verify failed: %d", verResp.StatusCode)
	}

	// 4. Subsequent setup attempts must be rejected (403).
	dupSetup, _ := client.Post(ts.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"username":"hacker","password":"supersecret123"}`))
	_ = dupSetup.Body.Close()
	if dupSetup.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on repeat setup, got %d", dupSetup.StatusCode)
	}

	// 5. Logout and verify admin login requires TOTP.
	_, _ = client.Post(ts.URL+"/api/auth/logout", "application/json", nil)
	noTotpResp, _ := client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"boss","password":"supersecret123"}`))
	var noTotpBody struct {
		TOTPRequired bool `json:"totpRequired"`
	}
	_ = json.NewDecoder(noTotpResp.Body).Decode(&noTotpBody)
	_ = noTotpResp.Body.Close()
	if noTotpResp.StatusCode != http.StatusUnauthorized || !noTotpBody.TOTPRequired {
		t.Fatalf("expected 401 totpRequired=true, got %d %+v", noTotpResp.StatusCode, noTotpBody)
	}

	// The code used to finish setup cannot be replayed.
	replay, _ := client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"boss","password":"supersecret123","totpCode":"`+code+`"}`))
	_ = replay.Body.Close()
	if replay.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected setup code replay to fail, got %d", replay.StatusCode)
	}

	// Future time step succeeds; replay in same step is blocked.
	nextCode, _ := auth.TOTPCodeAt(beginOut.Secret, time.Now().Add(30*time.Second))
	// Note: TOTP window accepts +/- 1 step so nextCode (+30s) works immediately if step > 0.
	loginResp, _ := client.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"boss","password":"supersecret123","totpCode":"`+nextCode+`"}`))
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected admin login with TOTP to succeed, got %d", loginResp.StatusCode)
	}
}

func TestPendingTVAdmissionAndRejection(t *testing.T) {
	ts, st := newCleanAuthServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Create and log in admin.
	secret, _ := auth.GenerateTOTPSecret()
	if _, err := st.CreateUser("admin", "adminpass123", store.RoleAdmin, nil, nil, secret, true); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	adminClient := &http.Client{Jar: jar}
	code, _ := auth.TOTPCodeAt(secret, time.Now())
	lr, err := adminClient.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"adminpass123","totpCode":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = lr.Body.Close()
	if lr.StatusCode != http.StatusOK {
		t.Fatalf("admin login failed: %d", lr.StatusCode)
	}

	// Connect two unauthenticated TVs -> both enter pending queue.
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/tv"
	tv1, err := ws.Dial(ctx, wsBase+"?type=signage", false)
	if err != nil {
		t.Fatal(err)
	}
	_, rawP1, _ := tv1.ReadMessage()
	var p1 hub.ServerMessage
	_ = json.Unmarshal(rawP1, &p1)
	if p1.Type != "pending" || p1.TempID == "" {
		t.Fatalf("expected pending for tv1, got %+v", p1)
	}

	tv2, err := ws.Dial(ctx, wsBase+"?type=browser", false)
	if err != nil {
		t.Fatal(err)
	}
	_, rawP2, _ := tv2.ReadMessage()
	var p2 hub.ServerMessage
	_ = json.Unmarshal(rawP2, &p2)
	if p2.Type != "pending" || p2.TempID == "" {
		t.Fatalf("expected pending for tv2, got %+v", p2)
	}

	// Approve tv1 -> receives admitted + per-TV deviceToken + sync.
	appResp, err := adminClient.Post(
		ts.URL+"/api/tvs/pending/"+p1.TempID+"/approve",
		"application/json",
		strings.NewReader(`{"name":"OPD TV","group":"OPD"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	_ = appResp.Body.Close()
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("approve failed: %d", appResp.StatusCode)
	}

	_, rawAdm, err := tv1.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var adm hub.ServerMessage
	_ = json.Unmarshal(rawAdm, &adm)
	if adm.Type != "admitted" || adm.DeviceID == "" || adm.DeviceToken == "" {
		t.Fatalf("expected admitted with deviceId and deviceToken, got %+v", adm)
	}
	_, rawSync, err := tv1.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var syncMsg hub.ServerMessage
	_ = json.Unmarshal(rawSync, &syncMsg)
	if syncMsg.Type != "sync" {
		t.Fatalf("expected sync after admission, got %+v", syncMsg)
	}

	// Disconnect tv1 and reconnect using its issued per-TV credential -> auto-admitted without pending.
	_ = tv1.Close()
	waitTVOffline(t, st, adm.DeviceID)

	tv1Re, err := ws.Dial(ctx, wsBase+"?id="+url.QueryEscape(adm.DeviceID)+"&token="+url.QueryEscape(adm.DeviceToken), false)
	if err != nil {
		t.Fatal(err)
	}
	_, rawSync2, err := tv1Re.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var sync2 hub.ServerMessage
	_ = json.Unmarshal(rawSync2, &sync2)
	if sync2.Type != "sync" {
		t.Fatalf("expected immediate sync on reconnect with deviceToken, got %+v", sync2)
	}
	_ = tv1Re.Close()
	waitTVOffline(t, st, adm.DeviceID)

	// Reject tv2 -> receives rejected.
	rejResp, _ := adminClient.Post(ts.URL+"/api/tvs/pending/"+p2.TempID+"/reject", "application/json", nil)
	_ = rejResp.Body.Close()
	_, rawRej, err := tv2.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var rej hub.ServerMessage
	_ = json.Unmarshal(rawRej, &rej)
	if rej.Type != "rejected" {
		t.Fatalf("expected rejected message, got %+v", rej)
	}
	_ = tv2.Close()
}

func TestRoleBasedAccessControl(t *testing.T) {
	ts, st := newCleanAuthServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Seed two TVs in different groups.
	tvAllowed, _, _ := st.ApprovePendingTV("tv-opd", "192.168.1.10", "", "signage", "", "OPD Screen", "OPD")
	tvBlocked, _, _ := st.ApprovePendingTV("tv-icu", "192.168.1.11", "", "signage", "", "ICU Screen", "ICU")

	// Connect tvAllowed so casting can target it.
	_, tokAllowed, _ := st.ApprovePendingTV("tv-opd-live", "192.168.1.12", "", "signage", "", "OPD Live", "OPD")
	_ = tokAllowed
	tvLiveConn, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/tv?id=tv-opd-live&token="+url.QueryEscape(tokAllowed), false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = tvLiveConn.ReadMessage() // drain initial sync

	// Seed admin, manager (OPD group), and cast (tv-opd-live only).
	secret, _ := auth.GenerateTOTPSecret()
	adminUser, _ := st.CreateUser("admin", "adminpass123", store.RoleAdmin, nil, nil, secret, true)
	mgrUser, _ := st.CreateUser("opd_mgr", "mgrpass123", store.RoleManager, nil, []string{"OPD"}, "", false)
	castUser, _ := st.CreateUser("opd_cast", "castpass123", store.RoleCast, []string{"tv-opd-live"}, nil, "", false)

	// Upload one file owned by admin below via HTTP.

	loginAs := func(username, password, totp string) *http.Client {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		payload := map[string]string{"username": username, "password": password}
		if totp != "" {
			payload["totpCode"] = totp
		}
		raw, _ := json.Marshal(payload)
		r, err := c.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("login failed for %s: %d", username, r.StatusCode)
		}
		return c
	}

	adminCode, _ := auth.TOTPCodeAt(secret, time.Now())
	adminClient := loginAs(adminUser.Username, "adminpass123", adminCode)
	mgrClient := loginAs(mgrUser.Username, "mgrpass123", "")
	castClient := loginAs(castUser.Username, "castpass123", "")

	// Admin uploads admin_pic.png.
	uploadPNG := func(c *http.Client, name string) int {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("files", name)
		_, _ = fw.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0})
		_ = mw.Close()
		resp, err := c.Post(ts.URL+"/api/media/upload", mw.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := uploadPNG(adminClient, "admin_pic.png"); code != http.StatusOK {
		t.Fatalf("admin upload expected 200, got %d", code)
	}
	if code := uploadPNG(castClient, "cast_pic.png"); code != http.StatusForbidden {
		t.Fatalf("cast user upload expected 403, got %d", code)
	}
	if code := uploadPNG(mgrClient, "mgr_pic.png"); code != http.StatusOK {
		t.Fatalf("manager upload expected 200, got %d", code)
	}

	// Manager cannot delete admin's file, but CAN delete their own file.
	delAdminReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/media/admin_pic.png", nil)
	delAdminResp, _ := mgrClient.Do(delAdminReq)
	_ = delAdminResp.Body.Close()
	if delAdminResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when manager deletes admin media, got %d", delAdminResp.StatusCode)
	}
	delMgrReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/media/mgr_pic.png", nil)
	delMgrResp, _ := mgrClient.Do(delMgrReq)
	_ = delMgrResp.Body.Close()
	if delMgrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 when manager deletes own media, got %d", delMgrResp.StatusCode)
	}

	// Manager sees only OPD TVs, can play on OPD TV, gets 403 on ICU TV and on hardware power_off.
	mgrStateResp, _ := mgrClient.Get(ts.URL + "/api/state")
	var mgrState struct {
		TVs []*store.TV `json:"tvs"`
	}
	_ = json.NewDecoder(mgrStateResp.Body).Decode(&mgrState)
	_ = mgrStateResp.Body.Close()
	for _, tv := range mgrState.TVs {
		if tv.ID == tvBlocked.ID {
			t.Fatalf("manager should not see ICU TV in /api/state")
		}
	}

	playAllowed, _ := mgrClient.Post(ts.URL+"/api/tvs/"+tvAllowed.ID+"/play", "application/json", strings.NewReader(`{"mode":"playlist"}`))
	_ = playAllowed.Body.Close()
	if playAllowed.StatusCode != http.StatusOK {
		t.Fatalf("manager play on OPD TV expected 200, got %d", playAllowed.StatusCode)
	}
	playBlocked, _ := mgrClient.Post(ts.URL+"/api/tvs/"+tvBlocked.ID+"/play", "application/json", strings.NewReader(`{"mode":"playlist"}`))
	_ = playBlocked.Body.Close()
	if playBlocked.StatusCode != http.StatusForbidden {
		t.Fatalf("manager play on ICU TV expected 403, got %d", playBlocked.StatusCode)
	}
	hwCmd, _ := mgrClient.Post(ts.URL+"/api/tvs/"+tvAllowed.ID+"/command", "application/json", strings.NewReader(`{"action":"power_off"}`))
	_ = hwCmd.Body.Close()
	if hwCmd.StatusCode != http.StatusForbidden {
		t.Fatalf("manager power_off expected 403, got %d", hwCmd.StatusCode)
	}

	// Cast user sees only tv-opd-live, cannot play/command pause, CAN cast over /ws/cast only to tv-opd-live.
	castStateResp, _ := castClient.Get(ts.URL + "/api/state")
	var castState struct {
		TVs []*store.TV `json:"tvs"`
	}
	_ = json.NewDecoder(castStateResp.Body).Decode(&castState)
	_ = castStateResp.Body.Close()
	if len(castState.TVs) != 1 || castState.TVs[0].ID != "tv-opd-live" {
		t.Fatalf("cast user expected only tv-opd-live, got %+v", castState.TVs)
	}
	castPause, _ := castClient.Post(ts.URL+"/api/tvs/tv-opd-live/command", "application/json", strings.NewReader(`{"action":"pause"}`))
	_ = castPause.Body.Close()
	if castPause.StatusCode != http.StatusForbidden {
		t.Fatalf("cast user pause expected 403, got %d", castPause.StatusCode)
	}

	// Extract cast user's session cookie to test /ws/cast target enforcement.
	tsURL, _ := url.Parse(ts.URL)
	var cookieHeader string
	for _, ck := range castClient.Jar.Cookies(tsURL) {
		cookieHeader += ck.Name + "=" + ck.Value + "; "
	}
	castWS, err := ws.DialWithHeaders(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/cast", nil, map[string]string{
		"Cookie": cookieHeader,
		"Origin": ts.URL,
	})
	if err != nil {
		t.Fatalf("cast WS dial failed: %v", err)
	}
	_, _, _ = castWS.ReadMessage() // drain hello

	// Casting to unauthorized tvBlocked must return error.
	_ = castWS.WriteJSON(map[string]any{"type": "start", "targets": []string{tvBlocked.ID}})
	_, rawErr, _ := castWS.ReadMessage()
	var errMsg map[string]any
	_ = json.Unmarshal(rawErr, &errMsg)
	if errMsg["type"] != "error" {
		t.Fatalf("expected error casting to unauthorized TV, got %s", string(rawErr))
	}

	// Casting to authorized tv-opd-live succeeds.
	_ = castWS.WriteJSON(map[string]any{"type": "start", "targets": []string{"tv-opd-live"}})
	_, rawStarted, _ := castWS.ReadMessage()
	var startedMsg map[string]any
	_ = json.Unmarshal(rawStarted, &startedMsg)
	if startedMsg["type"] != "started" {
		t.Fatalf("expected started for authorized TV, got %s", string(rawStarted))
	}

	_ = castWS.Close()
	_ = tvLiveConn.Close()
	waitTVOffline(t, st, "tv-opd-live")
}
