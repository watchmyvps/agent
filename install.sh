#!/bin/sh
# Instala el agente de WatchMyVPS como servicio systemd que corre SIN root.
#
#   curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/install.sh | sudo sh -s -- --token wmv_xxx --endpoint https://<panel>
#   curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/install.sh | sudo sh -s -- --update   # solo cambia el binario
#
# Este script y el binario salen de la misma versión publicada en https://github.com/watchmyvps/agent/releases,
# compilada por GitHub Actions desde ese mismo código.
#
# Opciones:
#   --token TOKEN         server token (the dashboard gives it to you)
#   --endpoint URL        backend URL
#   --update              updates an installed agent; keeps its token and settings
#   --download-base URL   folder with watchmyvps-agent-linux-<arch> and its .sha256 (default: the latest GitHub release)
#   --binary PATH         uses a local binary instead of downloading it (testing)
set -eu

TOKEN=""
ENDPOINT=""
BINARY=""
UPDATE=0
DOWNLOAD_BASE="${WATCHMYVPS_DOWNLOAD_BASE:-https://github.com/watchmyvps/agent/releases/latest/download}"

BIN_PATH=/usr/local/bin/watchmyvps-agent
CONFIG_DIR=/etc/watchmyvps
CONFIG_PATH=$CONFIG_DIR/agent.conf
UNIT_PATH=/etc/systemd/system/watchmyvps-agent.service
SERVICE_USER=watchmyvps

fail() { echo "✗ $*" >&2; exit 1; }
info() { echo "→ $*"; }

download() {
  if command -v curl >/dev/null 2>&1; then curl -fsSL "$1" -o "$2"
  elif command -v wget >/dev/null 2>&1; then wget -qO "$2" "$1"
  else fail "you need curl or wget"; fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --token) TOKEN="${2:-}"; shift 2 ;;
    --endpoint) ENDPOINT="${2:-}"; shift 2 ;;
    --binary) BINARY="${2:-}"; shift 2 ;;
    --update) UPDATE=1; shift ;;
    --download-base) DOWNLOAD_BASE="${2:-}"; shift 2 ;;
    *) fail "unknown option: $1" ;;
  esac
done

[ "$(id -u)" -eq 0 ] || fail "run the installer with sudo"
[ "$(uname -s)" = "Linux" ] || fail "the agent only runs on Linux"
if [ "$UPDATE" -eq 1 ]; then
  [ -f "$CONFIG_PATH" ] || fail "there's no agent installed here; use the install command from the dashboard"
else
  case "$TOKEN" in wmv_*) ;; *) fail "missing --token (it starts with wmv_)" ;; esac
  case "$ENDPOINT" in https://* | http://*) ;; *) fail "missing --endpoint (http or https URL)" ;; esac
fi
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) fail "unsupported architecture: $(uname -m)" ;;
esac

TMP_DIR=$(mktemp -d)
trap 'rm -rf "$TMP_DIR"' EXIT

if [ -n "$BINARY" ]; then
  [ -f "$BINARY" ] || fail "$BINARY doesn't exist"
  cp "$BINARY" "$TMP_DIR/watchmyvps-agent"
else
  FILE="watchmyvps-agent-linux-$ARCH"
  info "Downloading $FILE"
  download "$DOWNLOAD_BASE/$FILE" "$TMP_DIR/watchmyvps-agent"
  download "$DOWNLOAD_BASE/$FILE.sha256" "$TMP_DIR/expected.sha256"
  EXPECTED=$(cut -d' ' -f1 "$TMP_DIR/expected.sha256")
  ACTUAL=$(sha256sum "$TMP_DIR/watchmyvps-agent" | cut -d' ' -f1)
  [ "$EXPECTED" = "$ACTUAL" ] || fail "the binary checksum doesn't match; nothing was installed"
fi

if [ "$UPDATE" -eq 1 ]; then
  info "Installing $BIN_PATH"
  install -m 0755 "$TMP_DIR/watchmyvps-agent" "$BIN_PATH"
  if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl restart watchmyvps-agent
    echo "✓ Agent updated to $("$BIN_PATH" -version)."
  else
    echo "✓ Binary updated to $("$BIN_PATH" -version). systemd wasn't found: restart the agent by hand."
  fi
  exit 0
fi

if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  info "Creating the $SERVICE_USER user (no login, no root permissions)"
  NOLOGIN=$(command -v nologin || echo /bin/false)
  if command -v useradd >/dev/null 2>&1; then
    useradd --system --no-create-home --shell "$NOLOGIN" "$SERVICE_USER"
  else
    adduser -S -D -H -s "$NOLOGIN" "$SERVICE_USER"
  fi
fi
SERVICE_GROUP=$(id -gn "$SERVICE_USER")

info "Installing $BIN_PATH"
install -m 0755 "$TMP_DIR/watchmyvps-agent" "$BIN_PATH"

info "Saving the configuration to $CONFIG_PATH"
mkdir -p "$CONFIG_DIR"
OLD_UMASK=$(umask)
umask 077
cat >"$CONFIG_PATH" <<CONF
WATCHMYVPS_ENDPOINT=$ENDPOINT
WATCHMYVPS_TOKEN=$TOKEN
CONF
umask "$OLD_UMASK"
# Solo root y el agente pueden leer el token.
chown "root:$SERVICE_GROUP" "$CONFIG_PATH"
chmod 0640 "$CONFIG_PATH"

info "Testing the connection"
su -s /bin/sh "$SERVICE_USER" -c "$BIN_PATH -check -config $CONFIG_PATH" || fail "check the token and the endpoint, then run the installer again"

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
  info "Creating the systemd service"
  cat >"$UNIT_PATH" <<UNIT
[Unit]
Description=WatchMyVPS monitoring agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$SERVICE_USER
Group=$SERVICE_GROUP
ExecStart=$BIN_PATH -config $CONFIG_PATH
Restart=always
RestartSec=10
# El agente solo lee /proc y hace HTTPS: todo lo demás queda bloqueado.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictRealtime=true
SystemCallArchitectures=native
CapabilityBoundingSet=
MemoryMax=64M
CPUQuota=10%

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable watchmyvps-agent >/dev/null 2>&1
  systemctl restart watchmyvps-agent
  echo "✓ Done. The agent runs as a service. Logs: journalctl -u watchmyvps-agent -f"
else
  echo "⚠ systemd wasn't found. Start the agent by hand as $SERVICE_USER:"
  echo "  su -s /bin/sh $SERVICE_USER -c '$BIN_PATH -config $CONFIG_PATH'"
fi
