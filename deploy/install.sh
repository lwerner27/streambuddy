#!/usr/bin/env bash
set -euo pipefail

# StreamBuddy Linux bare-metal / Proxmox LXC installer & updater.
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/lwerner27/streambuddy/main/deploy/install.sh | sudo bash

REPO="lwerner27/streambuddy"
BIN_PATH="/usr/local/bin/streambuddy-server"
SERVICE_PATH="/etc/systemd/system/streambuddy.service"
ENV_PATH="/etc/streambuddy.env"

if [[ "${EUID}" -ne 0 ]]; then
  echo "Error: please run as root (e.g. curl -fsSL ... | sudo bash)" >&2
  exit 1
fi

for cmd in curl systemctl; do
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "Error: required command '${cmd}' not found." >&2
    exit 1
  fi
done

# Detect CPU architecture
case "$(uname -m)" in
  x86_64|amd64)  ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "Error: unsupported architecture '$(uname -m)' (supported: amd64, arm64)" >&2
    exit 1
    ;;
esac

DOWNLOAD_URL="https://github.com/${REPO}/releases/latest/download/streambuddy-server-linux-${ARCH}"
TMP_BIN="$(mktemp)"
trap 'rm -f "${TMP_BIN}"' EXIT

echo "==> Downloading latest StreamBuddy server (${ARCH})..."
curl -fL --progress-bar "${DOWNLOAD_URL}" -o "${TMP_BIN}"
install -m 0755 "${TMP_BIN}" "${BIN_PATH}"

# Create dedicated unprivileged system user
if ! id -u streambuddy >/dev/null 2>&1; then
  echo "==> Creating 'streambuddy' system user..."
  useradd --system --no-create-home --shell /usr/sbin/nologin streambuddy
fi

# Install systemd unit
echo "==> Installing systemd service (${SERVICE_PATH})..."
cat <<'EOF' > "${SERVICE_PATH}"
[Unit]
Description=StreamBuddy WebRTC SFU Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=streambuddy
Group=streambuddy
EnvironmentFile=-/etc/streambuddy.env
ExecStart=/usr/local/bin/streambuddy-server
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
chmod 0644 "${SERVICE_PATH}"

# Create environment file on first install (never overwrite existing config)
CREATED_ENV=0
if [[ ! -f "${ENV_PATH}" ]]; then
  echo "==> Creating ${ENV_PATH}..."
  cat <<'EOF' > "${ENV_PATH}"
STREAM_ADDR=:8080
STREAM_PASSWORD=
STREAM_UDP_MUX_PORT=50000
STREAM_TRUST_PROXY=true
# STREAM_PUBLIC_IP=
EOF
  chmod 0600 "${ENV_PATH}"
  chown streambuddy:streambuddy "${ENV_PATH}"
  CREATED_ENV=1
fi

# Open firewall ports automatically if ufw is installed and active
if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
  echo "==> Configuring ufw rules (8080/tcp, 50000/udp)..."
  ufw allow 8080/tcp comment "StreamBuddy WebSocket signaling" >/dev/null
  ufw allow 50000/udp comment "StreamBuddy WebRTC media" >/dev/null
fi

systemctl daemon-reload
systemctl enable streambuddy.service >/dev/null

# Start/restart automatically only if STREAM_PASSWORD is already configured
if grep -Eq '^[[:space:]]*STREAM_PASSWORD=.+' "${ENV_PATH}"; then
  echo "==> Restarting streambuddy service..."
  systemctl restart streambuddy.service
  systemctl status streambuddy.service --no-pager
  echo ""
  echo "StreamBuddy is installed and running!"
else
  echo ""
  echo "StreamBuddy binary and systemd service are installed!"
  echo ""
  echo "Next steps:"
  echo "  1. Set a password (min 8 chars) in ${ENV_PATH}:"
  echo "       sudo nano ${ENV_PATH}"
  echo "  2. Start the service:"
  echo "       sudo systemctl start streambuddy"
  echo "  3. Verify it's running:"
  echo "       sudo systemctl status streambuddy"
  if [[ "${CREATED_ENV}" -eq 1 ]]; then
    echo ""
    echo "Tip: if using a separate reverse proxy host with ufw, you can tighten port 8080:"
    echo "  sudo ufw delete allow 8080/tcp && sudo ufw allow from <proxy-ip> to any port 8080 proto tcp"
  fi
fi
