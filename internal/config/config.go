package config

import (
	"flag"
	"os"
	"strconv"
)

// Config holds runtime configuration for the TV Control Centre server.
type Config struct {
	ListenAddr        string
	TLSListenAddr     string
	MediaDir          string
	DataFile          string
	IPKPath           string
	DefaultSlideSec   int
	SSDPIntervalSec   int
	PublicHost        string
	AdminToken        string
	BrandName         string
	BrandLogo         string
	PlayerToken       string
	MaxUploadMB       int
	AllowInsecureSSAP bool
	RedirectHTTPS     bool
	CORSOrigins       string
	TrustedProxies    string
	SSAPPort          int // LG control port; 0 means the standard 3001 (tests use another)
}

// Load parses flags and environment variables into a Config.
func Load() Config {
	cfg := Config{
		ListenAddr:        envOr("TVCTRL_ADDR", ":8080"),
		TLSListenAddr:     envOr("TVCTRL_TLS_ADDR", ":8443"),
		MediaDir:          envOr("TVCTRL_MEDIA_DIR", "media"),
		DataFile:          envOr("TVCTRL_DATA_FILE", "data/state.json"),
		IPKPath:           envOr("TVCTRL_IPK_PATH", "webos-app/dist/player.ipk"),
		DefaultSlideSec:   envInt("TVCTRL_SLIDE_SEC", 8),
		SSDPIntervalSec:   envInt("TVCTRL_SSDP_SEC", 20),
		PublicHost:        envOr("TVCTRL_PUBLIC_HOST", ""),
		AdminToken:        envOr("TVCTRL_ADMIN_TOKEN", ""),
		BrandName:         envOr("TVCTRL_BRAND_NAME", ""),
		BrandLogo:         envOr("TVCTRL_BRAND_LOGO", ""),
		PlayerToken:       envOr("TVCTRL_PLAYER_TOKEN", ""),
		MaxUploadMB:       envInt("TVCTRL_MAX_UPLOAD_MB", 512),
		AllowInsecureSSAP: envBool("TVCTRL_ALLOW_INSECURE_SSAP", false),
		RedirectHTTPS:     envBool("TVCTRL_REDIRECT_HTTPS", false),
		CORSOrigins:       envOr("TVCTRL_CORS_ORIGINS", ""),
		TrustedProxies:    envOr("TVCTRL_TRUSTED_PROXIES", ""),
	}

	flag.StringVar(&cfg.ListenAddr, "addr", cfg.ListenAddr, "HTTP listen address")
	flag.StringVar(&cfg.TLSListenAddr, "tls-addr", cfg.TLSListenAddr, "HTTPS listen address for LAN screen casting (empty to disable)")
	flag.StringVar(&cfg.MediaDir, "media", cfg.MediaDir, "Directory for videos and photos")
	flag.StringVar(&cfg.DataFile, "data", cfg.DataFile, "Path to persistent JSON state file")
	flag.StringVar(&cfg.IPKPath, "ipk", cfg.IPKPath, "Path to built webOS .ipk package for SI server")
	flag.IntVar(&cfg.DefaultSlideSec, "slide-sec", cfg.DefaultSlideSec, "Default photo slideshow duration in seconds")
	flag.IntVar(&cfg.SSDPIntervalSec, "ssdp-sec", cfg.SSDPIntervalSec, "SSDP discovery interval in seconds (0 to disable)")
	flag.StringVar(&cfg.PublicHost, "public-host", cfg.PublicHost, "Optional DNS/IP host override shown in UI")
	flag.StringVar(&cfg.AdminToken, "admin-token", cfg.AdminToken, "Admin API/UI access token (disabled if empty)")
	flag.StringVar(&cfg.BrandName, "brand-name", cfg.BrandName, "White-label organisation name shown in the UI")
	flag.StringVar(&cfg.BrandLogo, "brand-logo", cfg.BrandLogo, "White-label logo file (svg or png)")
	flag.StringVar(&cfg.PlayerToken, "player-token", cfg.PlayerToken, "TV player /ws/tv and /media token (auto-generated if empty)")
	flag.IntVar(&cfg.MaxUploadMB, "max-upload-mb", cfg.MaxUploadMB, "Maximum media upload size in MiB")
	flag.BoolVar(&cfg.AllowInsecureSSAP, "allow-insecure-ssap", cfg.AllowInsecureSSAP, "Allow cleartext ws://:3000 fallback for legacy LG TVs")
	flag.BoolVar(&cfg.RedirectHTTPS, "redirect-https", cfg.RedirectHTTPS, "Redirect admin/cast HTTP requests to HTTPS when TLS is active")
	flag.StringVar(&cfg.CORSOrigins, "cors-origins", cfg.CORSOrigins, "Comma-separated allowed CORS origins (empty for same-origin only)")
	flag.StringVar(&cfg.TrustedProxies, "trusted-proxies", cfg.TrustedProxies, "Comma-separated reverse-proxy IPs/CIDRs allowed to set X-Forwarded-For")
	flag.Parse()

	return cfg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
