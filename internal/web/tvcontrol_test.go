package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vexel/internal/config"
	"vexel/internal/hub"
	"vexel/internal/lg/lgtest"
	"vexel/internal/store"
	"vexel/internal/ws"
)

type rig struct {
	t   *testing.T
	srv *Server
	st  *store.Store
	ts  *httptest.Server
	tv  *lgtest.TV
}

func newRig(t *testing.T) *rig {
	t.Helper()
	fake, err := lgtest.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	cfg := config.Config{
		ListenAddr: ":8080", MediaDir: filepath.Join(tmp, "media"), DataFile: filepath.Join(tmp, "data", "state.json"),
		DefaultSlideSec: 6, AdminToken: "admin", PlayerToken: "shared", SSAPPort: fake.Port,
	}
	st, err := store.New(cfg.DataFile, cfg.MediaDir, cfg.DefaultSlideSec)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(cfg, st, hub.New(st))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(fake.Close)
	t.Cleanup(func() { // disconnects are saved to disk; let that finish before the folder goes
		for _, tv := range st.ListTVs() {
			waitTVOffline(t, st, tv.ID)
		}
	})
	return &rig{t, srv, st, ts, fake}
}

// addFakeTV registers a TV at the fake TV's address. Discovery is used because
// the API rightly refuses loopback addresses.
func (r *rig) addFakeTV() *store.TV {
	return r.st.UpsertSSDPTV("uuid:fake-tv-with-a-really-long-identifier-0001", "127.0.0.1", "LG Fake")
}

func (r *rig) call(method, path, body string) (int, map[string]any) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.ts.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer admin")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (r *rig) command(id, body string) (ok bool, errText string) {
	r.t.Helper()
	code, out := r.call("POST", "/api/tvs/"+id+"/command", body)
	if code != 200 {
		r.t.Fatalf("command %s: HTTP %d %v", body, code, out)
	}
	res := out["results"].([]any)[0].(map[string]any)
	errText, _ = res["error"].(string)
	return res["ok"].(bool), errText
}

func (r *rig) dialPlayer(query string) (*ws.Conn, func(string) map[string]any) {
	r.t.Helper()
	conn, err := ws.Dial(context.Background(), "ws"+strings.TrimPrefix(r.ts.URL, "http")+"/ws/tv?"+query, false)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { conn.Close() })
	return conn, func(typ string) map[string]any {
		r.t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				r.t.Fatalf("waiting for %q: %v", typ, err)
			}
			var msg map[string]any
			if json.Unmarshal(raw, &msg) == nil && msg["type"] == typ {
				return msg
			}
		}
	}
}

func TestRemoteControlsTV(t *testing.T) {
	r := newRig(t)
	tv := r.addFakeTV()

	if code, _ := r.call("GET", "/api/tvs/"+tv.ID+"/remote", ""); code != http.StatusConflict {
		t.Fatalf("unpaired status = %d, want 409", code)
	}
	if ok, e := r.command(tv.ID, `{"action":"pair"}`); !ok {
		t.Fatalf("pair: %s", e)
	}
	code, out := r.call("GET", "/api/tvs/"+tv.ID+"/remote?details=1", "")
	if code != 200 {
		t.Fatalf("remote: %d %v", code, out)
	}
	details := out["details"].(map[string]any)
	if details["webos"] != "webOSTV 6.0" || len(details["inputs"].([]any)) != 2 || len(details["apps"].([]any)) != 3 {
		t.Fatalf("details = %v", details)
	}
	if v := out["status"].(map[string]any)["volume"]; v != float64(12) {
		t.Fatalf("volume = %v", v)
	}
	if got, _ := r.st.GetTV(tv.ID); got.MAC != "A8:23:FE:01:02:03" {
		t.Fatalf("MAC was not filled in from the TV: %q", got.MAC)
	}

	r.tv.Do(func(s *lgtest.State) { s.LegacyPower = true })
	for _, body := range []string{
		`{"action":"button","value":"UP"}`, `{"action":"button","value":"ENTER"}`,
		`{"action":"tv_volume","value":30}`, `{"action":"tv_mute"}`,
		`{"action":"switch_input","value":"HDMI_2"}`, `{"action":"screen_off"}`,
	} {
		if ok, e := r.command(tv.ID, body); !ok {
			t.Fatalf("%s: %s", body, e)
		}
	}
	time.Sleep(100 * time.Millisecond) // button presses are not acknowledged
	r.tv.Do(func(s *lgtest.State) {
		if strings.Join(s.Buttons, ",") != "UP,ENTER" || s.Volume != 30 || !s.Muted || s.Input != "HDMI_2" || !s.ScreenOff {
			t.Errorf("TV state = %+v", s)
		}
		if s.Prompts != 1 {
			t.Errorf("pairing prompts = %d, want 1", s.Prompts)
		}
	})
	if ok, _ := r.command(tv.ID, `{"action":"button","value":"UP\nname:POWER"}`); ok {
		t.Error("an unknown button name must be refused")
	}

	r.tv.DropConnections()
	if ok, e := r.command(tv.ID, `{"action":"close_app","appId":"com.webos.app.hdmi2"}`); !ok {
		t.Errorf("a dropped connection was not reopened: %s", e)
	}
}

func TestPowerOffLeavesStandbyTVAlone(t *testing.T) {
	r := newRig(t)
	tv := r.addFakeTV()
	r.tv.Do(func(s *lgtest.State) { s.Power = "Active Standby" })
	if ok, e := r.command(tv.ID, `{"action":"power_off"}`); !ok {
		t.Fatal(e)
	}
	r.tv.Do(func(s *lgtest.State) {
		if s.Power != "Active Standby" {
			t.Errorf("power off woke the TV: %s", s.Power)
		}
	})
}

func TestAutoLaunch(t *testing.T) {
	r := newRig(t)
	tv := r.addFakeTV()
	try := func() (string, bool) {
		t.Helper()
		cur, _ := r.st.GetTV(tv.ID)
		note, launched, err := r.srv.autoLaunch(context.Background(), cur)
		if err != nil {
			t.Fatal(err)
		}
		return note, launched
	}

	if _, launched := try(); launched {
		t.Fatal("launched on an unpaired TV")
	}
	r.tv.Do(func(s *lgtest.State) {
		if s.Prompts != 0 {
			t.Error("auto-launch must never put a pairing prompt on screen")
		}
	})
	r.command(tv.ID, `{"action":"pair"}`)

	set := func(power, app string) {
		r.tv.Do(func(s *lgtest.State) { s.Power, s.App = power, app })
	}
	set("Active", "youtube.leanback.v4")
	if note, launched := try(); launched || !strings.Contains(note, "youtube") {
		t.Fatalf("interrupted YouTube: %q", note)
	}
	set("Active Standby", "")
	if _, launched := try(); launched {
		t.Fatal("launched on a TV in standby")
	}
	set("Active", "com.webos.app.home")
	if note, launched := try(); !launched {
		t.Fatalf("did not launch from the home screen: %q", note)
	}
	set("Active", "com.webos.app.livetv")
	if _, launched := try(); launched {
		t.Fatal("interrupted live TV")
	}
	r.srv.links.markWoken(tv.ID)
	if note, launched := try(); !launched {
		t.Fatalf("did not launch on a TV we had just woken: %q", note)
	}
	r.tv.Do(func(s *lgtest.State) {
		got := s.Launches[0]
		if got.App != "com.webos.app.browser" || !strings.Contains(got.Target, "/player/?id="+tv.ID) || strings.Contains(got.Target, "localhost") {
			t.Errorf("launch = %+v", got)
		}
	})
}

func TestRevokedPairingIsForgotten(t *testing.T) {
	r := newRig(t)
	tv := r.addFakeTV()
	r.command(tv.ID, `{"action":"pair"}`)
	r.tv.Do(func(s *lgtest.State) { s.RejectKeys = true })
	r.tv.DropConnections()
	if code, _ := r.call("GET", "/api/tvs/"+tv.ID+"/remote", ""); code != http.StatusBadGateway {
		t.Fatalf("status = %d", code)
	}
	if cur, _ := r.st.GetTV(tv.ID); cur.Paired {
		t.Fatal("a revoked key must not be retried")
	}
}

// A player reloading with the shared token must return to its own record.
func TestSharedTokenReloadKeepsRecord(t *testing.T) {
	r := newRig(t)
	_, wait := r.dialPlayer("id=tv-lobby&token=shared&type=consumer")
	first := wait("admitted")
	if _, err := r.st.UpdateTV("tv-lobby", store.TVPatch{Name: "Lobby", Group: "Front"}); err != nil {
		t.Fatal(err)
	}
	for range 3 { // the earlier sockets are still open, as during a real reload
		_, wait = r.dialPlayer("id=tv-lobby&token=shared&type=consumer")
		if again := wait("admitted"); again["deviceId"] != "tv-lobby" || again["deviceToken"] != first["deviceToken"] {
			t.Fatalf("admitted as %v", again)
		}
	}
	tvs := r.st.ListTVs()
	if len(tvs) != 1 || tvs[0].Name != "Lobby" || tvs[0].Group != "Front" {
		t.Fatalf("records = %+v", tvs)
	}
}

// The player connects from another address than the one discovery saw.
func TestApprovalReusesKnownTV(t *testing.T) {
	r := newRig(t)
	seen := r.st.UpsertSSDPTV("uuid:another-tv-with-a-really-long-identifier-0002", "192.168.7.7", "LG Lobby")
	r.st.SetClientKey(seen.ID, "k")
	_, wait := r.dialPlayer("id=" + seen.ID + "&type=browser")
	tempID := wait("pending")["tempId"].(string)

	_, out := r.call("GET", "/api/tvs/pending", "")
	if known := out["pendingTvs"].([]any)[0].(map[string]any)["knownAs"]; known != "LG Lobby" {
		t.Fatalf("knownAs = %v", known)
	}
	r.call("POST", "/api/tvs/pending/"+tempID+"/approve", `{}`)
	if got := wait("admitted")["deviceId"]; got != seen.ID {
		t.Fatalf("admitted as %v, want %s", got, seen.ID)
	}
	tvs := r.st.ListTVs()
	if len(tvs) != 1 || !tvs[0].Paired || tvs[0].Name != "LG Lobby" {
		t.Fatalf("records = %+v", tvs)
	}

	// While that player is connected, a second device cannot take its place.
	_, wait2 := r.dialPlayer("id=" + seen.ID + "&type=browser")
	tempID = wait2("pending")["tempId"].(string)
	r.call("POST", "/api/tvs/pending/"+tempID+"/approve", `{}`)
	if got := wait2("admitted")["deviceId"]; got == seen.ID {
		t.Fatal("a second device displaced a connected TV")
	}
}

func TestManualIPAndGroups(t *testing.T) {
	r := newRig(t)
	code, out := r.call("POST", "/api/tvs", `{"name":"Ward","group":"OPD","ip":"192.168.7.20","mac":"aa:bb:cc:dd:ee:ff"}`)
	if code != http.StatusCreated {
		t.Fatalf("add: %d %v", code, out)
	}
	id := out["tv"].(map[string]any)["id"].(string)
	if code, _ := r.call("POST", "/api/tvs", `{"ip":"192.168.7.20"}`); code != http.StatusConflict {
		t.Fatalf("duplicate address = %d", code)
	}
	for _, bad := range []string{"nope", "127.0.0.1", "169.254.1.1", "224.0.0.1", ""} {
		if code, _ := r.call("POST", "/api/tvs", `{"ip":"`+bad+`"}`); code != http.StatusBadRequest {
			t.Errorf("ip %q = %d, want 400", bad, code)
		}
	}
	r.call("PATCH", "/api/tvs/"+id, `{"ip":"192.168.7.21"}`)
	defer r.st.SetOffline(id) // these players never really connect
	defer r.st.SetOffline("tv-cafe")
	r.st.UpsertPlayerTV(id, "172.17.0.1", "", "browser", "") // Docker's gateway, not the TV
	if tv, _ := r.st.GetTV(id); tv.IP != "192.168.7.21" || !tv.IPManual {
		t.Fatalf("a typed address was overwritten: %+v", tv)
	}
	r.call("PATCH", "/api/tvs/"+id, `{"ip":""}`)
	r.st.UpsertPlayerTV(id, "192.168.7.30", "", "browser", "")
	if tv, _ := r.st.GetTV(id); tv.IP != "192.168.7.30" {
		t.Fatalf("automatic detection was not restored: %+v", tv)
	}

	other := r.st.UpsertPlayerTV("tv-cafe", "192.168.7.40", "", "browser", "")
	if code, out := r.call("POST", "/api/tvs/group:opd/play", `{"mode":"playlist","mediaIds":["a.mp4","b.jpg"]}`); code != 200 || out["count"] != float64(1) {
		t.Fatalf("group play: %d %v", code, out)
	}
	if tv, _ := r.st.GetTV(id); tv.Override == nil || len(tv.Override.MediaIDs) != 2 {
		t.Fatal("the group's TV did not get the playlist")
	}
	if tv, _ := r.st.GetTV(other.ID); tv.Override != nil {
		t.Fatal("a TV outside the group was changed")
	}
	if code, _ := r.call("POST", "/api/tvs/group:none/play", `{}`); code != http.StatusNotFound {
		t.Fatalf("unknown group = %d", code)
	}
}

func TestPublicHost(t *testing.T) {
	for in, want := range map[string]string{
		"control.lan:8080": "control.lan:8080", "http://10.0.0.5:9000/": "10.0.0.5:9000", " tv.example ": "tv.example", "": "",
	} {
		if got, err := parsePublicHost(in); err != nil || got != want {
			t.Errorf("parsePublicHost(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"localhost:8080", "127.0.0.1", "https://x", "a b", "x/path", "x:0", "x:", "ftp://x", "u@x", `x"y`} {
		if got, err := parsePublicHost(in); err == nil {
			t.Errorf("parsePublicHost(%q) = %q, want an error", in, got)
		}
	}

	r := newRig(t)
	req := httptest.NewRequest("GET", "http://localhost:8080/", nil)
	if got := r.srv.publicHost(req, ""); strings.HasPrefix(got, "localhost") && len(localIPv4s()) > 0 {
		t.Errorf("a TV would be sent to %q", got)
	}
	if got := r.srv.publicHost(httptest.NewRequest("GET", "https://control.lan:8443/", nil), ""); got != "control.lan:8080" {
		t.Errorf("HTTPS console gives %q, want the HTTP port", got)
	}
	if code, out := r.call("PUT", "/api/settings", `{"publicHost":"tv.lan:81","timeZone":"Asia/Kolkata"}`); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	if got := r.srv.publicHost(req, ""); got != "tv.lan:81" {
		t.Errorf("saved host ignored: %q", got)
	}
	if code, _ := r.call("PUT", "/api/settings", `{"timeZone":"Mars/Base"}`); code != http.StatusBadRequest {
		t.Errorf("bad zone = %d", code)
	}
}
