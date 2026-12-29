package web

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vexel/internal/store"
)

// publicHost returns the host[:port] a TV should use to reach this server over
// HTTP: the saved setting, else the startup flag, else a working guess. r may be
// nil (background jobs) and tvIP empty.
func (s *Server) publicHost(r *http.Request, tvIP string) string {
	if host := s.store.GetSettings().PublicHost; host != "" {
		return host
	}
	if s.cfg.PublicHost != "" {
		return s.cfg.PublicHost
	}
	port := "8080"
	if _, p, err := net.SplitHostPort(s.cfg.ListenAddr); err == nil {
		port = p
	}
	name := ""
	if r != nil {
		name = strings.Trim(hostOnly(r.Host), "[]")
		if r.TLS == nil && !isLoopbackName(name) {
			return r.Host
		}
	}
	// Over HTTPS the port in the request is the wrong one, and "localhost" means
	// the TV itself, so neither can be passed on as it is.
	if name == "" || isLoopbackName(name) {
		if ip := addressFacing(tvIP); ip != "" {
			name = ip
		} else if name == "" {
			name = "localhost"
		}
	}
	return net.JoinHostPort(name, port)
}

func isLoopbackName(name string) bool {
	ip := net.ParseIP(name)
	return strings.EqualFold(name, "localhost") || (ip != nil && ip.IsLoopback())
}

// addressFacing returns this machine's address on the route to a TV.
func addressFacing(tvIP string) string {
	if ip := net.ParseIP(tvIP); ip != nil && !ip.IsLoopback() {
		// Connecting a UDP socket picks a route without sending anything.
		if conn, err := net.Dial("udp", net.JoinHostPort(tvIP, "9")); err == nil {
			defer conn.Close()
			if local, ok := conn.LocalAddr().(*net.UDPAddr); ok && !local.IP.IsLoopback() {
				return local.IP.String()
			}
		}
	}
	if ips := localIPv4s(); len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// parsePublicHost accepts host or host:port, with an optional http:// in front.
func parsePublicHost(raw string) (string, error) {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	if strings.HasPrefix(strings.ToLower(raw), "https://") {
		return "", errors.New("TVs open the player over http; enter just the host and port, such as control.lan:8080")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	bad := errors.New("enter a host name or IP address with an optional port, such as control.lan:8080")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", bad
	}
	for _, r := range u.Hostname() {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' || r == ':') {
			return "", bad
		}
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", bad
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", bad
	}
	if isLoopbackName(u.Hostname()) {
		return "", errors.New("localhost would make each TV look for the server on itself; enter this server's name or IP address")
	}
	return u.Host, nil
}

func (s *Server) settingsView() map[string]any {
	saved := s.store.GetSettings()
	now := s.store.LocalNow()
	zone, _ := now.Zone()
	return map[string]any{
		"publicHost":     saved.PublicHost,
		"publicHostFlag": s.cfg.PublicHost,
		"timeZone":       saved.TimeZone,
		"serverTime":     now.Format("Mon 15:04"),
		"zone":           zone,
	}
}

func (s *Server) handleSetSettings(w http.ResponseWriter, r *http.Request) {
	var body store.Settings
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	host, err := parsePublicHost(body.PublicHost)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.store.SetSettings(store.Settings{PublicHost: host, TimeZone: strings.TrimSpace(body.TimeZone)}); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.applySchedules()
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
}
