package lg

import (
	"net"
	"testing"
)

func TestIsSafeSSDPTarget(t *testing.T) {
	lanIP := net.ParseIP("192.168.1.50")

	if !isSafeSSDPTarget("http://192.168.1.50:1900/WebOSDescription.xml", lanIP) {
		t.Fatal("expected matching LAN HTTP URL to be allowed")
	}

	cases := []string{
		"http://127.0.0.1:8080/api/state",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.99:1900/desc.xml",
		"file:///etc/passwd",
		"ftp://192.168.1.50/a",
		"",
	}
	for _, u := range cases {
		if isSafeSSDPTarget(u, lanIP) {
			t.Fatalf("expected SSRF target %q to be rejected", u)
		}
	}
}
