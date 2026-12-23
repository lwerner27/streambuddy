#!/usr/bin/env bash
set -euo pipefail

# Installs StreamBuddy SFU as a systemd service on Linux (Debian/Ubuntu/Proxmox LXC).
# Run as root from the repo root (or pass the path to the linux binary as $1).

BIN_SRC="${1:-./bin/streambuddy-server-linux-amd64}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if [[ "${EUID}" -ne 0 ]]; then
  echo "Please run as root (e.g. sudo $0)" >&2
  exit 1
fi

if [[ ! -f "${BIN_SRC}" ]]; then
  echo "Binary not found at ${BIN_SRC}. Build it first with: make build-server-linux" >&2
  exit 1
fi

if ! id -u streambuddy >/dev/null 2>&1; then
  useradd --system --no-create-home --shell /usr/sbin/nologin streambuddy
fi

install -m 0755 "${BIN_SRC}" /usr/local/bin/streambuddy-server
install -m 0644 "${SCRIPT_DIR}/streambuddy.service" /etc/systemd/system/streambuddy.service

if [[ ! -f /etc/streambuddy.env ]]; then
  cat <<'EOF' > /etc/streambuddy.env
STREAM_ADDR=:8080
STREAM_PASSWORD=
STREAM_UDP_MUX_PORT=50000
STREAM_TRUST_PROXY=true
# STREAM_PUBLIC_IP=
EOF
  chmod 0600 /etc/streambuddy.env
  chown streambuddy:streambuddy /etc/streambuddy.env
  echo "Created /etc/streambuddy.env — set STREAM_PASSWORD (min 8 chars) before starting streambuddy!"
fi

systemctl daemon-reload
systemctl enable --now streambuddy.service
systemctl status streambuddy.service --no-pager
