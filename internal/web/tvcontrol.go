package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"vexel/internal/lg"
	"vexel/internal/store"
)

// linkIdle is how long an unused TV connection stays open. Keeping it makes
// remote-control presses immediate instead of a fresh TLS handshake each time.
const linkIdle = 60 * time.Second

// tvLinks holds one control connection per TV.
type tvLinks struct {
	mu     sync.Mutex
	byID   map[string]*tvLink
	wokeAt map[string]time.Time // when we last woke each TV
}

type tvLink struct {
	mu    sync.Mutex // held while the TV is being talked to
	sess  *lg.Session
	ip    string
	timer *time.Timer
}

func (l *tvLinks) get(id string) *tvLink {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byID == nil {
		l.byID = map[string]*tvLink{}
	}
	if l.byID[id] == nil {
		l.byID[id] = &tvLink{}
	}
	return l.byID[id]
}

func (l *tvLinks) drop(id string) {
	l.mu.Lock()
	link := l.byID[id]
	delete(l.byID, id)
	delete(l.wokeAt, id)
	l.mu.Unlock()
	if link != nil {
		go link.closeIdle() // may have to wait for a request in progress
	}
}

func (l *tvLinks) markWoken(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wokeAt == nil {
		l.wokeAt = map[string]time.Time{}
	}
	l.wokeAt[id] = time.Now()
}

func (l *tvLinks) wokenWithin(id string, d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.wokeAt[id]
	return ok && time.Since(at) < d
}

func (l *tvLink) closeIdle() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeLocked()
}

func (l *tvLink) closeLocked() {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.sess != nil {
		l.sess.Close()
		l.sess = nil
	}
}

// withTV runs fn on a paired connection to tv, reusing an open one if possible.
func (s *Server) withTV(ctx context.Context, tv *store.TV, noPrompt bool, fn func(*lg.Session) error) error {
	if tv.IP == "" {
		return errors.New("TV IP address unknown; enter it under Display Identity")
	}
	link := s.links.get(tv.ID)
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.ip != tv.IP {
		link.closeLocked()
		link.ip = tv.IP
	}

	reused := link.sess != nil
	for {
		if link.sess == nil {
			sess, err := lg.Connect(ctx, tv.IP, lg.Options{
				ClientKey:         s.store.GetClientKey(tv.ID),
				PinnedFingerprint: s.store.GetTVFingerprint(tv.ID),
				AllowInsecureWS:   s.cfg.AllowInsecureSSAP,
				NoPrompt:          noPrompt,
				Port:              s.cfg.SSAPPort,
			})
			if errors.Is(err, lg.ErrNotPaired) {
				// The key was revoked. Forget it, or every retry would flash a prompt on the TV.
				s.store.SetClientKey(tv.ID, "")
			}
			if err != nil {
				return err
			}
			s.keepLink(tv.ID, link, sess)
		}
		link.timer.Reset(linkIdle)
		err := fn(link.sess)
		var refused *lg.RequestError
		if err == nil || errors.As(err, &refused) {
			return err
		}
		// The connection failed. One that had been idle may simply be stale.
		link.closeLocked()
		if !reused || ctx.Err() != nil {
			return err
		}
		reused = false
	}
}

func (s *Server) keepLink(id string, link *tvLink, sess *lg.Session) {
	s.store.SetClientKey(id, sess.ClientKey)
	s.store.SetTVFingerprint(id, sess.TLSFingerprint)
	link.sess = sess
	link.timer = time.AfterFunc(linkIdle, link.closeIdle)
}

// pairTV asks for a new pairing, which needs someone to accept it on the TV. The
// old key and certificate are kept unless the new pairing succeeds.
func (s *Server) pairTV(ctx context.Context, tv *store.TV) error {
	if tv.IP == "" {
		return errors.New("TV IP address unknown; enter it under Display Identity")
	}
	link := s.links.get(tv.ID)
	link.mu.Lock()
	link.closeLocked()
	sess, err := lg.Connect(ctx, tv.IP, lg.Options{AllowInsecureWS: s.cfg.AllowInsecureSSAP, Port: s.cfg.SSAPPort})
	if err == nil {
		link.ip = tv.IP
		s.keepLink(tv.ID, link, sess)
	}
	link.mu.Unlock()
	return err
}

// tvCommand is the body of POST /api/tvs/{id}/command.
type tvCommand struct {
	Action string `json:"action"`
	Value  any    `json:"value,omitempty"`
	AppID  string `json:"appId,omitempty"`
	URL    string `json:"url,omitempty"`

	host func(tvIP string) string // address TVs should open the player at
}

var errNoPlayer = errors.New("the player is not connected on this display")

func (s *Server) runTVCommand(ctx context.Context, tv *store.TV, req tvCommand) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	text, _ := req.Value.(string)
	text = strings.TrimSpace(text)
	onTV := func(fn func(*lg.Session) error) error { return s.withTV(ctx, tv, false, fn) }

	switch req.Action {
	case "stop_cast":
		s.hub.StopCastForTV(tv.ID)
		if !s.hub.SyncTV(tv.ID) {
			return errNoPlayer
		}
		return nil

	case "pause", "resume", "next", "prev", "reload", "mute", "unmute":
		if !s.hub.SendCommand(tv.ID, req.Action, req.Value) {
			return errNoPlayer
		}
		return nil

	case "volume":
		vol, ok := parseVolume(req.Value)
		if !ok {
			return errors.New("volume must be between 0 and 100")
		}
		if !s.hub.SendCommand(tv.ID, req.Action, vol) {
			return errNoPlayer
		}
		return nil

	case "wake":
		return s.wakeTV(tv)

	case "power_off":
		return s.powerOffTV(ctx, tv, false)

	case "launch_browser":
		target := strings.TrimSpace(req.URL)
		if target == "" {
			target = playerURL(req.host(tv.IP), tv.ID)
		} else if !isValidHTTPURL(target) {
			return errors.New("launch_browser url must use http or https with a valid host")
		}
		return onTV(func(c *lg.Session) error {
			return c.Launch(ctx, lg.BrowserAppID, map[string]any{"target": target})
		})

	case "launch_app", "close_app":
		appID := req.AppID
		if appID == "" && req.Action == "launch_app" {
			appID = vexelAppID
		}
		if !isValidAppID(appID) {
			return errors.New("invalid appId")
		}
		return onTV(func(c *lg.Session) error {
			if req.Action == "close_app" {
				return c.CloseApp(ctx, appID)
			}
			return c.Launch(ctx, appID, nil)
		})

	case "toast":
		if text = truncateStr(text, 200); text == "" {
			text = "Connected to Vexel"
		}
		return onTV(func(c *lg.Session) error { return c.Toast(ctx, text) })

	case "pair":
		return s.pairTV(ctx, tv)

	case "button":
		if !lg.IsButton(text) {
			return errors.New("unknown remote-control button")
		}
		return onTV(func(c *lg.Session) error { return c.Button(ctx, text) })

	case "tv_volume":
		vol, ok := parseVolume(req.Value)
		if !ok {
			return errors.New("volume must be between 0 and 100")
		}
		return onTV(func(c *lg.Session) error { return c.SetVolume(ctx, int(vol)) })

	case "tv_mute", "tv_unmute":
		return onTV(func(c *lg.Session) error { return c.SetMute(ctx, req.Action == "tv_mute") })

	case "screen_off", "screen_on":
		return onTV(func(c *lg.Session) error { return c.SetScreen(ctx, req.Action == "screen_on") })

	case "switch_input":
		if text == "" || len(text) > 64 {
			return errors.New("choose an input")
		}
		return onTV(func(c *lg.Session) error { return c.SwitchInput(ctx, text) })
	}
	return errors.New("unknown action")
}

func (s *Server) wakeTV(tv *store.TV) error {
	if tv.MAC == "" {
		return errors.New("MAC address not set for this TV")
	}
	if err := lg.SendWOL(tv.MAC); err != nil {
		return err
	}
	s.links.markWoken(tv.ID)
	return nil
}

// powerOffTV turns a TV off through its player, its control port, or both.
func (s *Server) powerOffTV(ctx context.Context, tv *store.TV, noPrompt bool) error {
	sent := s.hub.SendCommand(tv.ID, "power_off", nil)
	if tv.IP == "" || tv.DisplayType == "signage" {
		if !sent {
			return errNoPlayer
		}
		return nil
	}
	err := s.withTV(ctx, tv, noPrompt, func(c *lg.Session) error { return c.TurnOff(ctx) })
	if err != nil && sent && tv.DisplayType == "consumer" {
		return nil // the packaged app switches the TV off itself; a browser cannot
	}
	return err
}

// handleRemoteStatus reports what a paired TV is doing; ?details=1 adds its
// model, inputs and apps, which take longer to read.
func (s *Server) handleRemoteStatus(w http.ResponseWriter, r *http.Request) {
	tv, ok := s.store.GetTV(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "tv not found"})
		return
	}
	if !tv.Paired {
		writeJSON(w, http.StatusConflict, map[string]string{"error": lg.ErrNotPaired.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	resp := map[string]any{}
	err := s.withTV(ctx, tv, true, func(c *lg.Session) error {
		st, err := c.Status(ctx)
		if err != nil {
			return err
		}
		resp["status"] = st
		if r.URL.Query().Get("details") == "" {
			return nil
		}
		d, err := c.Details(ctx)
		if err != nil {
			return err
		}
		resp["details"] = d
		s.store.FillTVDetails(tv.ID, truncateStr(d.Model, 80), normalizeMAC(d.MAC))
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAddTV(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Group string `json:"group"`
		IP    string `json:"ip"`
		MAC   string `json:"mac"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ip, err := parseTVIP(body.IP)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	mac, err := parseMAC(body.MAC)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	tv, err := s.store.AddTV(truncateStr(strings.TrimSpace(body.Name), 80), truncateStr(strings.TrimSpace(body.Group), 40), ip, mac)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	log.Printf("TV added by address: id=%s ip=%s", tv.ID, ip)
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusCreated, map[string]any{"tv": tv})
}

// parseTVIP accepts an address a TV on the network could have.
func parseTVIP(raw string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(raw)).To4()
	if ip == nil {
		return "", errors.New("enter an IPv4 address such as 192.168.1.50")
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.Equal(net.IPv4bcast) {
		return "", fmt.Errorf("%s cannot be a TV's address", ip)
	}
	return ip.String(), nil
}

// parseMAC accepts an empty value or a 6-byte MAC address.
func parseMAC(raw string) (string, error) {
	mac := normalizeMAC(raw)
	if mac == "" && strings.TrimSpace(raw) != "" {
		return "", errors.New("invalid 6-byte MAC address")
	}
	return mac, nil
}

func playerURL(host, tvID string) string {
	return fmt.Sprintf("http://%s/player/?id=%s&type=browser", host, url.QueryEscape(tvID))
}
