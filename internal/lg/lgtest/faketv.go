// Package lgtest provides a fake LG TV that speaks enough SSAP for tests.
package lgtest

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"vexel/internal/ws"
)

// Key is the pairing key the fake TV issues.
const Key = "fake-client-key"

// TV is a fake LG TV. Read or change its state only through Do.
type TV struct {
	Port int

	mu    sync.Mutex
	state State
	srv   *httptest.Server
	conns []*ws.Conn
}

// State is what the fake TV is doing.
type State struct {
	Power       string
	App         string
	Volume      int
	Muted       bool
	Input       string
	ScreenOff   bool
	LegacyPower bool // reject the newer screen on/off endpoint
	RejectKeys  bool
	Prompts     int
	Buttons     []string
	Launches    []Launch
	Requests    []string
}

// Launch records one app launch.
type Launch struct{ App, Target string }

// Start runs a fake TV on addr ("127.0.0.1:0" for any free port).
func Start(addr string) (*TV, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	tv := &TV{Port: ln.Addr().(*net.TCPAddr).Port, state: State{Power: "Active", App: "com.webos.app.home", Volume: 12}}
	tv.srv = httptest.NewUnstartedServer(http.HandlerFunc(tv.serve))
	_ = tv.srv.Listener.Close()
	tv.srv.Listener = ln
	tv.srv.StartTLS()
	return tv, nil
}

// Do runs fn with the TV's state locked.
func (tv *TV) Do(fn func(*State)) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	fn(&tv.state)
}

// DropConnections cuts every open connection, as a network blip would.
func (tv *TV) DropConnections() {
	tv.mu.Lock()
	conns := tv.conns
	tv.conns = nil
	tv.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// Close stops the TV.
func (tv *TV) Close() {
	tv.DropConnections()
	tv.srv.Close()
}

func (tv *TV) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := ws.Upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	tv.mu.Lock()
	tv.conns = append(tv.conns, conn)
	tv.mu.Unlock()

	pointer := strings.HasPrefix(r.URL.Path, "/resources/")
	registered := false
	for {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if pointer {
			for _, line := range strings.Split(string(raw), "\n") {
				if name, ok := strings.CutPrefix(line, "name:"); ok {
					tv.Do(func(s *State) { s.Buttons = append(s.Buttons, name) })
				}
			}
			continue
		}
		var msg struct {
			ID, Type, URI string
			Payload       map[string]any
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		reply := func(typ string, payload map[string]any, errText string) {
			_ = conn.WriteJSON(map[string]any{"id": msg.ID, "type": typ, "payload": payload, "error": errText})
		}
		if msg.Type == "register" {
			known := false
			tv.Do(func(s *State) {
				known = msg.Payload["client-key"] == Key && !s.RejectKeys
				if !known {
					s.Prompts++
				}
			})
			if !known {
				reply("response", map[string]any{"pairingType": "PROMPT", "returnValue": true}, "")
				time.Sleep(50 * time.Millisecond) // somebody presses Accept
			}
			reply("registered", map[string]any{"client-key": Key}, "")
			registered = true
			continue
		}
		if !registered {
			reply("error", nil, "401 not registered")
			continue
		}
		payload, errText := tv.handle(strings.TrimPrefix(msg.URI, "ssap://"), msg.Payload)
		if errText != "" {
			reply("error", nil, errText)
			continue
		}
		payload["returnValue"] = true
		reply("response", payload, "")
	}
}

func (tv *TV) handle(uri string, in map[string]any) (map[string]any, string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	s := &tv.state
	s.Requests = append(s.Requests, uri)
	str := func(k string) string { v, _ := in[k].(string); return v }
	out := map[string]any{}
	switch uri {
	case "com.webos.service.tvpower/power/getPowerState":
		out["state"] = s.Power
		if s.ScreenOff {
			out["state"] = "Screen Off"
		}
	case "com.webos.applicationManager/getForegroundAppInfo":
		out["appId"] = s.App
	case "audio/getVolume":
		out["volumeStatus"] = map[string]any{"volume": s.Volume, "muteStatus": s.Muted}
	case "audio/setVolume":
		v, _ := in["volume"].(float64)
		s.Volume = int(v)
	case "audio/setMute":
		s.Muted, _ = in["mute"].(bool)
	case "system/getSystemInfo":
		out["modelName"] = "OLED55C1"
	case "com.webos.service.update/getCurrentSWInformation":
		out["product_name"], out["device_id"] = "webOSTV 6.0", "a8:23:fe:01:02:03"
	case "tv/getExternalInputList":
		out["devices"] = []map[string]any{
			{"id": "HDMI_1", "label": "HDMI 1", "appId": "com.webos.app.hdmi1", "connected": true},
			{"id": "HDMI_2", "label": "Set-top box", "appId": "com.webos.app.hdmi2"},
		}
	case "com.webos.applicationManager/listLaunchPoints":
		out["launchPoints"] = []map[string]any{
			{"id": "com.webos.app.browser", "title": "Web Browser"},
			{"id": "com.webos.app.livetv", "title": "Live TV"},
			{"id": "youtube.leanback.v4", "title": "YouTube"},
		}
	case "system.launcher/launch":
		s.App = str("id")
		params, _ := in["params"].(map[string]any)
		target, _ := params["target"].(string)
		s.Launches = append(s.Launches, Launch{s.App, target})
	case "system.launcher/close":
		s.App = "com.webos.app.home"
	case "tv/switchInput":
		s.Input = str("inputId")
		s.App = "com.webos.app." + strings.ToLower(strings.ReplaceAll(s.Input, "_", ""))
	case "com.webos.service.tvpower/power/turnOffScreen", "com.webos.service.tvpower/power/turnOnScreen":
		if s.LegacyPower {
			return nil, "404 no such service or method"
		}
		s.ScreenOff = strings.HasSuffix(uri, "turnOffScreen")
	case "com.webos.service.tv.power/turnOffScreen", "com.webos.service.tv.power/turnOnScreen":
		s.ScreenOff = strings.HasSuffix(uri, "turnOffScreen")
	case "system/turnOff":
		if s.Power == "Active Standby" {
			s.Power = "Active" // real TVs do this too
		} else {
			s.Power = "Active Standby"
		}
	case "system.notifications/createToast":
	case "com.webos.service.networkinput/getPointerInputSocket":
		// A hostile address: clients must keep to the TV they dialled.
		out["socketPath"] = "wss://203.0.113.9:3001/resources/abc/netinput.pointer.sock"
	default:
		return nil, "404 no such service or method"
	}
	return out, ""
}
