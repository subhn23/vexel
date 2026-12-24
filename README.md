# Vexel

A zero-dependency Go Control Centre + unified LG webOS TV & Signage player app.

---

## Quick Start (Local Test)

1. Start the Go Control Centre:
   ```bash
   cd vexel
   go run ./cmd/server
   ```
2. Open the **Admin Control Centre** in your browser:
   `http://localhost:8080`
3. Upload videos (`.mp4`, `.webm`) or photos (`.jpg`, `.png`, `.webp`), configure **Default Content**, and click **Open Test Player** (or visit `http://localhost:8080/player/`).

---

## Deploying to LG TVs (No Static TV IPs)

### 1. Give the Go Server a DNS Name on Your Shared Wi-Fi DNS
Create a local DNS record on your router / Pi-hole / dnsmasq / local DNS server pointing `control.lan` (or any internal hostname) to the machine running this Go server.

Update `webos-app/config.js`:
```js
window.TVCTRL_CONFIG = {
  serverUrl: "http://control.lan:8080"
};
```

### 2. Package the Unified webOS `.ipk`
Install LG's webOS CLI (`npm install -g @webos-tools/cli`) and run:
```bash
./webos-app/scripts/package-ipk.sh
```
This outputs `webos-app/dist/player.ipk`, which Go also serves automatically at `http://control.lan:8080/app/player.ipk`.

### 3. Install on Displays

#### Option A: LG webOS Signage Displays (Recommended for 24/7 Signage)
1. On the Signage display: **Settings → EZ Settings → SI Server Setting**.
2. Set:
   - **FQDN:** `ON`
   - **SI Server URL:** `http://control.lan:8080/app/player.ipk`
   - **Application Launch Mode:** `Local`
   - **Application Type:** `IPK`
   - **Local Application Upgrade:** `Remote`
3. Trigger **Remote** upgrade and power-cycle the display. It auto-boots into the player with zero interaction.

#### Option B: Consumer LG webOS TVs
- **Sideloaded `.ipk`:** Enable **Developer Mode** on the TV and install via `ares-install webos-app/dist/player.ipk`. (Remember to extend the 1,000-hour Developer Mode timer periodically via `ares-launch com.palmdts.devmode -p extend=true`, or publish privately via LG Seller Lounge.)
- **Zero-sideloading Browser Mode:** Enable **LG Connect Apps** on the TV, click **Scan LG TVs (SSDP)** in the Control Centre, and click **Launch Browser Player** to open `http://control.lan:8080/player/` in the TV's built-in browser.
- **Wake-on-LAN / Power Off:** Enable **Mobile TV On → Turn On via Wi-Fi** on the TV and enter its Wi-Fi MAC in the Control Centre inspector.

---

## Configuration Flags / Env Vars

| Flag | Env Var | Default | Purpose |
| :--- | :--- | :--- | :--- |
| `-addr` | `TVCTRL_ADDR` | `:8080` | HTTP/WebSocket listen address |
| `-media` | `TVCTRL_MEDIA_DIR` | `media` | Directory storing videos & photos |
| `-data` | `TVCTRL_DATA_FILE` | `data/state.json` | Persistent TV registry, SSAP keys & playlists |
| `-ipk` | `TVCTRL_IPK_PATH` | `webos-app/dist/player.ipk` | `.ipk` served at `/app/player.ipk` |
| `-slide-sec` | `TVCTRL_SLIDE_SEC` | `8` | Default photo slideshow interval (seconds) |
| `-brand-name` | `TVCTRL_BRAND_NAME` | `""` | White-label organisation name |
| `-brand-logo` | `TVCTRL_BRAND_LOGO` | `""` | White-label logo file (svg or png) |
| `-ssdp-sec` | `TVCTRL_SSDP_SEC` | `20` | SSDP discovery scan interval (`0` disables) |
| `-public-host` | `TVCTRL_PUBLIC_HOST` | `""` | Optional host:port shown in UI (e.g. `control.lan:8080`) |
