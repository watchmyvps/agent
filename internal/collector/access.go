package collector

import (
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Quién puede entrar al servidor y quién está dentro: puertos que escuchan y sesiones de SSH.

// Máximos que acepta el backend: pasarse haría rechazar el envío entero.
const (
	maxOpenPorts   = 1000
	maxSSHSessions = 50
	maxUserLength  = 64
	maxHostLength  = 255
)

// SSHSession es un usuario conectado por SSH y la dirección desde la que entró.
type SSHSession struct {
	User string `json:"user"`
	From string `json:"from"`
}

// readOpenPorts devuelve los puertos TCP que escuchan más allá de la propia máquina, sin repetir y en orden. nil si no se puede leer.
func (c *Collector) readOpenPorts() []int {
	content, err := os.ReadFile(filepath.Join(c.procRoot, "net/tcp"))
	if err != nil {
		return nil
	}
	// Sin IPv6 en el kernel, tcp6 no existe.
	ports := append(parseListeningPorts(string(content)), parseListeningPorts(c.readFile("net/tcp6"))...)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	return ports[:min(maxOpenPorts, len(ports))]
}

// parseListeningPorts saca de /proc/net/tcp (o tcp6) los puertos en LISTEN, sin los que solo escuchan en loopback.
func parseListeningPorts(content string) []int {
	const stateListen = "0A"
	ports := []int{}
	for line := range strings.Lines(content) {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[3] != stateListen {
			continue
		}
		address, portHex, ok := strings.Cut(fields[1], ":")
		port, err := strconv.ParseUint(portHex, 16, 16)
		if !ok || err != nil || port == 0 || isLoopbackHex(address) {
			continue
		}
		ports = append(ports, int(port))
	}
	return ports
}

// isLoopbackHex: el kernel escribe la dirección en palabras de 32 bits con los bytes al revés ("0100007F" es 127.0.0.1).
func isLoopbackHex(address string) bool {
	raw, err := hex.DecodeString(address)
	if err != nil || len(raw)%4 != 0 {
		return false
	}
	for word := range slices.Chunk(raw, 4) {
		slices.Reverse(word)
	}
	ip, ok := netip.AddrFromSlice(raw)
	return ok && ip.Unmap().IsLoopback()
}

// WatchSSH anota las sesiones de SSH abiertas en este momento. Se llama cada pocos segundos: muchas duran menos que un intervalo de envío.
func (c *Collector) WatchSSH() {
	entries, err := os.ReadDir(c.sessionsRoot)
	if err != nil {
		return
	}
	if c.sshSessions == nil {
		c.sshSessions = []SSHSession{}
	}
	for _, entry := range entries {
		// Los .ref son tuberías de systemd: abrirlas dejaría esperando al agente.
		if !entry.Type().IsRegular() {
			continue
		}
		content, err := os.ReadFile(filepath.Join(c.sessionsRoot, entry.Name()))
		if err != nil {
			continue
		}
		session, ok := parseSSHSession(string(content))
		if ok && len(c.sshSessions) < maxSSHSessions && !slices.Contains(c.sshSessions, session) {
			c.sshSessions = append(c.sshSessions, session)
		}
	}
}

// Delivered olvida las sesiones ya enviadas. Si un envío falla, van en el siguiente.
func (c *Collector) Delivered() {
	c.sshSessions = nil
}

// parseSSHSession lee un archivo de /run/systemd/sessions. false si no es una sesión de SSH desde fuera.
func parseSSHSession(content string) (SSHSession, bool) {
	values := map[string]string{}
	for line := range strings.Lines(content) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = strings.Trim(value, `"`)
		}
	}
	user, from := values["USER"], values["REMOTE_HOST"]
	if values["SERVICE"] != "sshd" || user == "" || from == "" {
		return SSHSession{}, false
	}
	return SSHSession{User: user[:min(maxUserLength, len(user))], From: from[:min(maxHostLength, len(from))]}, true
}
