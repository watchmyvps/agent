#!/bin/sh
# Desinstala el agente de WatchMyVPS: servicio, binario, configuración y usuario.
#
#   curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/uninstall.sh | sudo sh
set -eu

[ "$(id -u)" -eq 0 ] || { echo "✗ run the uninstaller with sudo" >&2; exit 1; }

if command -v systemctl >/dev/null 2>&1; then
  systemctl disable --now watchmyvps-agent >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/watchmyvps-agent.service
  systemctl daemon-reload || true
fi
rm -f /usr/local/bin/watchmyvps-agent
rm -rf /etc/watchmyvps
if id watchmyvps >/dev/null 2>&1; then
  userdel watchmyvps 2>/dev/null || deluser watchmyvps 2>/dev/null || true
fi
echo "✓ Agent uninstalled. Remember to delete the server in the dashboard."
