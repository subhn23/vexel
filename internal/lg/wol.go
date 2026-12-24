package lg

import (
	"fmt"
	"net"
)

// SendWOL sends a Wake-on-LAN UDP magic packet to wake a sleeping TV by MAC address.
func SendWOL(macAddr string) error {
	hw, err := net.ParseMAC(macAddr)
	if err != nil {
		return fmt.Errorf("invalid MAC %q: %w", macAddr, err)
	}
	if len(hw) != 6 {
		return fmt.Errorf("expected 6-byte MAC, got %d bytes", len(hw))
	}

	var packet [102]byte
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], hw)
	}

	targets := broadcastTargets()
	var lastErr error
	sent := 0
	for _, target := range targets {
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: target, Port: 9})
		if err != nil {
			lastErr = err
			continue
		}
		_, err = conn.Write(packet[:])
		_ = conn.Close()
		if err != nil {
			lastErr = err
			continue
		}
		sent++
	}

	if sent == 0 && lastErr != nil {
		return lastErr
	}
	return nil
}

func broadcastTargets() []net.IP {
	ips := []net.IP{net.IPv4bcast}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, iface := range ifaces {
		if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || len(ipNet.Mask) != 4 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^ipNet.Mask[i]
			}
			ips = append(ips, bcast)
		}
	}
	return ips
}
