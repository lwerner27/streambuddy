# StreamBuddy

Lightweight, low-latency screen streaming for friends — self-hosted in your homelab.

- **Backend (`server/`)**: Self-contained Go WebRTC SFU powered by [Pion WebRTC v4](https://github.com/pion/webrtc). Each streamer uploads once (video + optional system/app audio), and the server fans out raw RTP packets to all viewers with zero transcoding and automatic keyframe (PLI) requests.
- **Homelab-friendly networking**: All WebRTC media multiplexes over a **single UDP port (`50000/udp`)**, works cleanly behind your existing reverse proxy + DDNS, and lets LAN clients connect directly over LAN while friends connect over WAN.
- **Windows Client (`client/`)**: Minimal Go + [Wails v2](https://wails.io) desktop app using Windows' built-in WebView2 and a ~15 KB vanilla TypeScript UI. Hardware-accelerated WebRTC keeps CPU and RAM usage minimal.

---

## Complete Deployment Guide

### Part 1: Deploy the Server (Homelab)

#### Prerequisites
- A homelab Linux host/VM/LXC with **Docker + Docker Compose** (Option A) or **systemd** (Option B).
- Your existing **DDNS** hostname (e.g. `stream.yourdomain.com`) and **reverse proxy** (Nginx, Nginx Proxy Manager, Caddy, Traefik, etc.).
- Router access to forward **one UDP port (`50000/udp`)** to the homelab host *(not needed if everyone connects over Tailscale/WireGuard)*.

#### Option A: Docker Compose (Recommended)

1. Clone or copy this repository onto your homelab host:
   ```bash
   git clone https://github.com/lwerner27/streambuddy.git
   cd streambuddy
   ```
2. Create `.env` from the template and set a strong shared password:
   ```bash
   cp .env.example .env
   nano .env
   ```
   At minimum, change:
   ```dotenv
   STREAM_PASSWORD=your-secret-group-password
   ```
   Leave `STREAM_PUBLIC_IP` blank if your ISP uses a dynamic IP — STUN will discover it automatically.
3. Build and start the container:
   ```bash
   docker compose up -d
   ```
4. Verify the server is healthy locally:
   ```bash
   curl http://127.0.0.1:8080/health
   # Expected: {"status":"ok"}
   ```

**Updating later:**
```bash
git pull && docker compose up -d --build
```

#### Option B: Bare-Metal Linux / Proxmox LXC (`systemd`)

1. Run the installer script (auto-detects `amd64`/`arm64`, downloads the latest server binary from GitHub Releases, installs the `systemd` service, creates `/etc/streambuddy.env`, and opens `8080/tcp` & `50000/udp` if `ufw` is active):
   ```bash
   curl -fsSL https://raw.githubusercontent.com/lwerner27/streambuddy/main/deploy/install.sh | sudo bash
   ```
2. Set your shared password (at least 8 characters) and start the service:
   ```bash
   sudo nano /etc/streambuddy.env
   sudo systemctl start streambuddy
   ```
3. Check status and logs:
   ```bash
   sudo systemctl status streambuddy
   journalctl -u streambuddy -f
   ```

> **Firewall note**: If `ufw` is active, the script opens `8080/tcp` (signaling) and `50000/udp` (WebRTC media). If your reverse proxy runs on a separate host, you can restrict port 8080 to just that IP:
> ```bash
> sudo ufw delete allow 8080/tcp && sudo ufw allow from <proxy-ip> to any port 8080 proto tcp
> ```

**Updating later** (re-run the exact same command — it preserves `/etc/streambuddy.env` and restarts automatically):
```bash
curl -fsSL https://raw.githubusercontent.com/lwerner27/streambuddy/main/deploy/install.sh | sudo bash
```

---

### Part 2: Configure Reverse Proxy & Router

1. **Reverse Proxy (HTTPS / WSS)**
   Point your domain (e.g. `https://stream.yourdomain.com`) to `http://<homelab-ip>:8080` with **WebSocket upgrades enabled**.

   - **Nginx Proxy Manager**: Add Proxy Host → Forward to `<homelab-ip>:8080` → enable **WebSockets Support** and SSL.
   - **Caddy**:
     ```caddyfile
     stream.yourdomain.com {
         reverse_proxy <homelab-ip>:8080
     }
     ```
   - **Nginx**:
     ```nginx
     location / {
         proxy_pass http://<homelab-ip>:8080;
         proxy_http_version 1.1;
         proxy_set_header Upgrade $http_upgrade;
         proxy_set_header Connection "upgrade";
         proxy_set_header Host $host;
         proxy_read_timeout 3600s;
     }
     ```
   - **Traefik**: Standard HTTP router to port `8080` (WebSockets work automatically).

2. **Router Port Forwarding (WebRTC Media)**
   Forward **one** UDP port on your home router:
   - **External `50000/UDP` → `<homelab-ip>:50000/UDP`**

   *(If you use Tailscale/WireGuard instead of exposing publicly, skip both reverse-proxy exposure and UDP port forwarding — friends can connect directly to `http://<tailscale-ip>:8080`.)*

3. **Verify External Reachability**
   From outside your network (or any browser), visit:
   ```
   https://stream.yourdomain.com/health
   ```
   You should see `{"status":"ok"}`.

---

### Part 3: Install & Use the Windows Client

Every merge to `main` automatically publishes a new `StreamBuddy-windows-amd64.zip` on the [**Latest Release**](https://github.com/lwerner27/streambuddy/releases/latest) page.

#### Install (or Update) via PowerShell
Open **PowerShell** on Windows and run:

```powershell
$dir = "$env:LOCALAPPDATA\StreamBuddy"
New-Item -ItemType Directory -Force -Path $dir | Out-Null
Invoke-WebRequest -Uri "https://github.com/lwerner27/streambuddy/releases/latest/download/StreamBuddy-windows-amd64.zip" -OutFile "$dir\StreamBuddy.zip"
Expand-Archive -Path "$dir\StreamBuddy.zip" -DestinationPath $dir -Force
Remove-Item "$dir\StreamBuddy.zip"
Start-Process "$dir\StreamBuddy.exe"
```

Re-run the same command anytime to update to the latest version. You can also download `StreamBuddy-windows-amd64.zip` manually from the [**Latest Release**](https://github.com/lwerner27/streambuddy/releases/latest) page and extract `StreamBuddy.exe` anywhere (right-click → **Pin to Start** or **Pin to taskbar** if desired).

> **WebView2 requirement**: Windows 11 and updated Windows 10 already include Microsoft Edge WebView2. If an older Windows 10 PC prompts for it, download the Evergreen WebView2 Runtime from Microsoft.

#### First Launch & Usage

1. **First Launch Prompts**
   - **Windows SmartScreen**: Because this is a self-built unsigned `.exe`, Windows may show *"Windows protected your PC"*. Click **More info → Run anyway**.
   - **Windows Defender Firewall**: If prompted, click **Allow access** so WebRTC UDP media can connect.
2. **Connect to Your Server**
   - **Server Address**: `stream.yourdomain.com` (automatically connects over encrypted `wss://`; for local/Tailscale HTTP use `http://<ip>:8080`).
   - **Display Name**: Your nickname.
   - **Server Password**: Your group's `STREAM_PASSWORD`.
   - Keep **Remember server & name** checked so you don't have to retype it next time.
3. **Watch a Stream**
   - Active broadcasts appear under **Live Now** in the left sidebar (with streamer name, `Desktop`/`Window` badge, audio status, and viewer count).
   - Click any stream to tune in. Use the bottom bar for volume, mute, fullscreen, or **Stop Watching**.
4. **Start Your Own Stream**
   - Choose your options under **Your Stream**: toggle **Include audio** and pick a quality preset (`720p · 30 fps`, `1080p · 30 fps`, or `1080p · 60 fps`).
   - Click **Share Desktop** (entire monitor) or **Share Window** (single application window).
   - In the Windows capture picker, select your screen/window and keep **Share audio** checked if you want system/app audio included.
   - While live, you can **Mute Audio / Unmute Audio** without restarting the stream, click **Hide Preview** to save GPU while gaming, or click **Stop** to end the broadcast.
5. **Notification Tray**
   - Minimizing or clicking the close (`X`) button hides StreamBuddy to the Windows notification tray instead of ending your stream.
   - The tray icon switches from **indigo** (idle) to a **red LIVE badge** whenever you are actively streaming, with hover tooltip details.
   - **Left-click** the tray icon to restore the window; **right-click** for quick controls (**Show / Hide**, live status, **Mute / Unmute Stream Audio**, **Hide / Show Local Preview**, **Stop Streaming**, **Stop Watching**, and **Quit StreamBuddy**).

---

## Local Development & Testing

Run the server locally with the built web UI (handy for testing with two browser tabs on macOS/Windows):

```bash
make dev-server
```

Open two tabs at `http://localhost:8080`, connect with password `friends` and two display names, start a stream in one tab, and tune in from the other.

Run the Go SFU integration test suite (with race detector):

```bash
make test
```

---

## Configuration Reference

| Flag | Env Var | Default | Description |
|---|---|---|---|
| `--addr` | `STREAM_ADDR` | `:8080` | HTTP/WebSocket listen address |
| `--password` | `STREAM_PASSWORD` | *(required)* | Shared password required to join (min 8 chars outside `--dev`) |
| `--dev` | `STREAM_DEV` | `false` | Local dev mode (relaxes password & origin checks) |
| `--public-ip` | `STREAM_PUBLIC_IP` | *(empty)* | Optional static public IPv4 (leave blank to auto-discover via STUN) |
| `--udp-mux-port` | `STREAM_UDP_MUX_PORT` | `50000` | Single multiplexed UDP port for all streams (`0` to disable) |
| `--udp-min-port` / `--udp-max-port` | `STREAM_UDP_MIN_PORT` / `STREAM_UDP_MAX_PORT` | `0` | Ephemeral UDP port range (only used when `udp-mux-port=0`) |
| `--trust-proxy` | `STREAM_TRUST_PROXY` | `false` (`true` in Docker Compose) | Trust `X-Real-IP` / `X-Forwarded-For` from reverse proxy for login rate limiting |
| `--allowed-origins` | `STREAM_ALLOWED_ORIGINS` | *(empty)* | Extra allowed WebSocket origins (Wails desktop + same-host are always allowed) |
| `--max-clients` | `STREAM_MAX_CLIENTS` | `50` | Maximum concurrent WebSocket connections |
| `--max-streams` | `STREAM_MAX_STREAMS` | `10` | Maximum concurrent live streams |
| `--stun` | `STREAM_STUN_URLS` | `stun:stun.l.google.com:19302` | Comma-separated STUN URLs |
| `--turn` | `STREAM_TURN_URL` | *(empty)* | Optional TURN relay URL |
| `--turn-user` | `STREAM_TURN_USER` | *(empty)* | Optional TURN username |
| `--turn-pass` | `STREAM_TURN_PASS` | *(empty)* | Optional TURN credential |
| `--web-dir` | `STREAM_WEB_DIR` | *(empty)* | Optional static directory to serve web UI (set `/srv/web` in Docker to enable) |
| `--tls-cert` / `--tls-key` | `STREAM_TLS_CERT` / `STREAM_TLS_KEY` | *(empty)* | Optional TLS certificate & key |

---

## Troubleshooting

- **Can't connect / WebSocket error**: Confirm `https://stream.yourdomain.com/health` responds `ok` and that WebSocket upgrades are enabled on your reverse proxy (and `proxy_read_timeout` is high if using Nginx).
- **Connects and shows live streams, but video stays black**: Verify `50000/UDP` is forwarded on your router to the homelab host and allowed through the host firewall (`ufw allow 50000/udp`). If your ISP uses CGNAT, use Tailscale or configure a TURN server (`STREAM_TURN_URL`).
- **Stream has video but no audio**: Make sure **Include audio** is checked in StreamBuddy *and* **Share audio** is checked in the Windows capture picker dialog.
- **Note on Cloudflare Tunnels / Proxied DNS (orange cloud)**: Cloudflare proxies HTTP/WebSockets only — not WebRTC UDP traffic. Use DNS-only (grey cloud) for the domain if relying on `50000/UDP`, or forward `50000/UDP` directly on your router.
