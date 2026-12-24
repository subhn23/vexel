package lg

import (
	"bufio"
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DiscoveredTV describes an LG webOS TV found via SSDP multicast on the LAN.
type DiscoveredTV struct {
	IP       string `json:"ip"`
	USN      string `json:"usn"`
	Location string `json:"location"`
	Model    string `json:"model"`
}

// DiscoverSSDP sends an SSDP M-SEARCH multicast for LG webOS TVs and collects replies.
func DiscoverSSDP(ctx context.Context, wait time.Duration) ([]DiscoveredTV, error) {
	if wait <= 0 {
		wait = 2 * time.Second
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	msearch := strings.Join([]string{
		"M-SEARCH * HTTP/1.1",
		"HOST: 239.255.255.250:1900",
		`MAN: "ssdp:discover"`,
		"MX: 2",
		"ST: urn:lge-com:service:webos-second-screen:1",
		"USER-AGENT: Vexel/1.0 UPnP/1.1",
		"",
		"",
	}, "\r\n")

	dst := &net.UDPAddr{IP: net.ParseIP("239.255.255.250"), Port: 1900}
	if _, err := conn.WriteToUDP([]byte(msearch), dst); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(wait)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetReadDeadline(deadline)

	seen := make(map[string]DiscoveredTV)
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			break
		}
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		headers := parseSSDPHeaders(string(buf[:n]))
		ip := addr.IP.String()
		usn := headers["usn"]
		loc := headers["location"]
		key := usn
		if key == "" {
			key = ip
		}
		if _, exists := seen[key]; exists {
			continue
		}
		model := fetchFriendlyName(ctx, loc, addr.IP)
		seen[key] = DiscoveredTV{
			IP:       ip,
			USN:      usn,
			Location: loc,
			Model:    model,
		}
	}

	out := make([]DiscoveredTV, 0, len(seen))
	for _, tv := range seen {
		out = append(out, tv)
	}
	return out, nil
}

func parseSSDPHeaders(raw string) map[string]string {
	res := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.TrimSpace(line[idx+1:])
		res[k] = v
	}
	return res
}

type ssdpRootXML struct {
	Device struct {
		FriendlyName string `xml:"friendlyName"`
		ModelName    string `xml:"modelName"`
	} `xml:"device"`
}

var ssdpHTTPClient = &http.Client{
	Timeout: 1500 * time.Millisecond,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func isSafeSSDPTarget(location string, expectedIP net.IP) bool {
	u, err := url.Parse(location)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	targetIP := net.ParseIP(u.Hostname())
	if targetIP == nil || expectedIP == nil || !targetIP.Equal(expectedIP) {
		return false
	}
	if targetIP.IsLoopback() || targetIP.IsUnspecified() || targetIP.IsMulticast() || targetIP.IsLinkLocalUnicast() {
		return false
	}
	return true
}

func fetchFriendlyName(ctx context.Context, location string, expectedIP net.IP) string {
	if !isSafeSSDPTarget(location, expectedIP) {
		return ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, location, nil)
	if err != nil {
		return ""
	}
	resp, err := ssdpHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return ""
	}
	var root ssdpRootXML
	if err := xml.Unmarshal(body, &root); err != nil {
		return ""
	}
	if root.Device.FriendlyName != "" {
		return root.Device.FriendlyName
	}
	return root.Device.ModelName
}
