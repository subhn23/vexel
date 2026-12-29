package lg

import (
	"context"
	"errors"
	"strings"
)

// BrowserAppID is the TV's built-in web browser.
const BrowserAppID = "com.webos.app.browser"

var buttons = func() map[string]bool {
	set := map[string]bool{}
	for _, name := range strings.Fields(`UP DOWN LEFT RIGHT ENTER BACK EXIT HOME MENU INFO GUIDE LIST
		INPUT_HUB VOLUMEUP VOLUMEDOWN MUTE CHANNELUP CHANNELDOWN PLAY PAUSE STOP REWIND FASTFORWARD
		RED GREEN YELLOW BLUE 0 1 2 3 4 5 6 7 8 9`) {
		set[name] = true
	}
	return set
}()

// IsButton reports whether name is a remote-control key we send.
func IsButton(name string) bool { return buttons[name] }

// App is an installed app.
type App struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Input is an external input such as HDMI 1.
type Input struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	AppID     string `json:"appId"`
	Connected bool   `json:"connected"`
}

// Status is what a TV is doing right now. Fields a model does not report stay empty.
type Status struct {
	Power  string `json:"power"` // "Active", "Screen Off", "Active Standby", ...
	AppID  string `json:"appId"`
	Volume *int   `json:"volume,omitempty"`
	Muted  bool   `json:"muted"`
}

// On reports whether the TV is showing a picture. Models without a power state
// drop off the network in standby, so an unknown state counts as on.
func (s Status) On() bool {
	return s.Power == "" || s.Power == "Active" || s.Power == "Screen Saver"
}

// Details describes the TV itself.
type Details struct {
	Model  string  `json:"model"`
	WebOS  string  `json:"webos"`
	MAC    string  `json:"-"`
	Inputs []Input `json:"inputs"`
	Apps   []App   `json:"apps"`
}

// ignoreRefusal keeps going when a model does not support a request.
func ignoreRefusal(err error) error {
	var refused *RequestError
	if errors.As(err, &refused) {
		return nil
	}
	return err
}

// Power returns the TV's power state, empty when the model does not report one.
func (s *Session) Power(ctx context.Context) (string, error) {
	var res struct {
		State      string `json:"state"`
		Processing string `json:"processing"`
	}
	err := s.Request(ctx, "com.webos.service.tvpower/power/getPowerState", nil, &res)
	if res.State == "Active" && res.Processing != "" && !strings.Contains(res.Processing, "Screen Saver") {
		return res.Processing, nil // e.g. "Request Power Off"
	}
	return res.State, ignoreRefusal(err)
}

// ForegroundApp returns the app on screen.
func (s *Session) ForegroundApp(ctx context.Context) (string, error) {
	var res struct {
		AppID string `json:"appId"`
	}
	err := s.Request(ctx, "com.webos.applicationManager/getForegroundAppInfo", nil, &res)
	return res.AppID, err
}

// Status reads the TV's current state.
func (s *Session) Status(ctx context.Context) (Status, error) {
	var st Status
	var err error
	if st.Power, err = s.Power(ctx); err != nil {
		return st, err
	}
	if st.AppID, err = s.ForegroundApp(ctx); ignoreRefusal(err) != nil {
		return st, err
	}
	// Newer versions nest the values under volumeStatus.
	var vol struct {
		Volume *int `json:"volume"`
		Muted  bool `json:"muted"`
		Nested *struct {
			Volume *int `json:"volume"`
			Muted  bool `json:"muteStatus"`
		} `json:"volumeStatus"`
	}
	if err := s.Request(ctx, "audio/getVolume", nil, &vol); ignoreRefusal(err) != nil {
		return st, err
	}
	st.Volume, st.Muted = vol.Volume, vol.Muted
	if vol.Nested != nil {
		st.Volume, st.Muted = vol.Nested.Volume, vol.Nested.Muted
	}
	return st, nil
}

// Details reads the model, webOS version, inputs and installed apps.
func (s *Session) Details(ctx context.Context) (Details, error) {
	d := Details{Inputs: []Input{}, Apps: []App{}}
	var sys struct {
		ModelName string `json:"modelName"`
	}
	if err := s.Request(ctx, "system/getSystemInfo", nil, &sys); ignoreRefusal(err) != nil {
		return d, err
	}
	var sw struct {
		ProductName string `json:"product_name"`
		DeviceID    string `json:"device_id"`
	}
	if err := s.Request(ctx, "com.webos.service.update/getCurrentSWInformation", nil, &sw); ignoreRefusal(err) != nil {
		return d, err
	}
	d.Model, d.WebOS, d.MAC = sys.ModelName, sw.ProductName, sw.DeviceID

	var in struct {
		Devices []Input `json:"devices"`
	}
	if err := s.Request(ctx, "tv/getExternalInputList", nil, &in); ignoreRefusal(err) != nil {
		return d, err
	}
	var apps struct {
		LaunchPoints []App `json:"launchPoints"`
	}
	if err := s.Request(ctx, "com.webos.applicationManager/listLaunchPoints", nil, &apps); ignoreRefusal(err) != nil {
		return d, err
	}
	d.Inputs = append(d.Inputs, in.Devices...)
	d.Apps = append(d.Apps, apps.LaunchPoints...)
	return d, nil
}

// Launch opens an app with optional parameters.
func (s *Session) Launch(ctx context.Context, appID string, params map[string]any) error {
	payload := map[string]any{"id": appID}
	if len(params) > 0 {
		payload["params"] = params
	}
	return s.Request(ctx, "system.launcher/launch", payload, nil)
}

// CloseApp closes an app.
func (s *Session) CloseApp(ctx context.Context, appID string) error {
	return s.Request(ctx, "system.launcher/close", map[string]any{"id": appID}, nil)
}

// TurnOff powers the TV off. A TV already in standby is left alone, because the
// same request can switch it back on.
func (s *Session) TurnOff(ctx context.Context) error {
	power, err := s.Power(ctx)
	if err != nil {
		return err
	}
	switch power {
	case "", "Active", "Screen Off", "Screen Saver":
	default:
		return nil
	}
	err = s.Request(ctx, "system/turnOff", nil, nil)
	var refused *RequestError
	if errors.As(err, &refused) {
		return err
	}
	return nil // a TV going off often drops the connection before replying
}

// SetVolume sets the TV volume (0-100).
func (s *Session) SetVolume(ctx context.Context, volume int) error {
	return s.Request(ctx, "audio/setVolume", map[string]any{"volume": volume}, nil)
}

// SetMute mutes or unmutes the TV.
func (s *Session) SetMute(ctx context.Context, mute bool) error {
	return s.Request(ctx, "audio/setMute", map[string]any{"mute": mute}, nil)
}

// SwitchInput selects an external input by the ID from Details.
func (s *Session) SwitchInput(ctx context.Context, inputID string) error {
	return s.Request(ctx, "tv/switchInput", map[string]any{"inputId": inputID}, nil)
}

// SetScreen turns the panel on or off while the TV keeps running.
func (s *Session) SetScreen(ctx context.Context, on bool) error {
	verb := "turnOffScreen"
	if on {
		verb = "turnOnScreen"
	}
	payload := map[string]any{"standbyMode": "active"}
	err := s.Request(ctx, "com.webos.service.tvpower/power/"+verb, payload, nil)
	var refused *RequestError
	if errors.As(err, &refused) { // webOS 4 and older use another service name
		return s.Request(ctx, "com.webos.service.tv.power/"+verb, payload, nil)
	}
	return err
}

// Toast shows a short message on screen.
func (s *Session) Toast(ctx context.Context, message string) error {
	return s.Request(ctx, "system.notifications/createToast", map[string]any{"message": message}, nil)
}
