package collector

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func TestReadOpenPorts(t *testing.T) {
	root := t.TempDir()
	if ports := New(root, root, "", "test").readOpenPorts(); ports != nil {
		t.Fatalf("sin /proc/net/tcp no se sabe: %v", ports)
	}
	if err := os.MkdirAll(filepath.Join(root, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, "net", name), []byte(tcpHeader+content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 0.0.0.0:22, 127.0.0.1:5432 y 127.0.0.53:53 (solo la máquina), una conexión establecida al 22, 10.0.0.5:6379.
	write("tcp", `   0: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1
   1: 0100007F:1538 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 2 1
   2: 3500007F:0035 00000000:0000 0A 00000000:00000000 00:00000000 00000000   101        0 3 1
   3: 0500000A:C350 0971CB00:0016 01 00000000:00000000 00:00000000 00000000     0        0 4 1
   4: 0500000A:18EB 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 5 1
`)
	// [::]:22 y [::]:80, [::1]:631 y ::ffff:127.0.0.1:9000 (solo la máquina).
	write("tcp6", `   0: 00000000000000000000000000000000:0016 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 1 1
   1: 00000000000000000000000000000000:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 2 1
   2: 00000000000000000000000001000000:0277 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 3 1
   3: 0000000000000000FFFF00000100007F:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 4 1
`)
	if ports := New(root, root, "", "test").readOpenPorts(); !slices.Equal(ports, []int{22, 80, 6379}) {
		t.Fatalf("puertos inesperados: %v", ports)
	}
}

func TestWatchSSHKeepsShortSessionsUntilDelivered(t *testing.T) {
	sessions := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(sessions, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	collector := New("", "", filepath.Join(sessions, "missing"), "test")
	collector.WatchSSH()
	if collector.sshSessions != nil {
		t.Fatal("sin systemd-logind no se sabe quién entró")
	}

	collector = New("", "", sessions, "test")
	collector.WatchSSH()
	if collector.sshSessions == nil || len(collector.sshSessions) != 0 {
		t.Fatal("sin sesiones se envía una lista vacía")
	}
	write("3", "# This is private data. Do not parse.\nUID=0\nUSER=root\nACTIVE=1\nREMOTE=1\nTYPE=tty\nCLASS=user\nREMOTE_HOST=203.0.113.9\nSERVICE=sshd\nLEADER=812\n")
	write("4", "UID=1000\nUSER=abel\nREMOTE=0\nSERVICE=login\n")
	collector.WatchSSH()
	collector.WatchSSH()
	if err := os.Remove(filepath.Join(sessions, "3")); err != nil {
		t.Fatal(err)
	}
	collector.WatchSSH()
	if !slices.Equal(collector.sshSessions, []SSHSession{{User: "root", From: "203.0.113.9"}}) {
		t.Fatalf("sesiones inesperadas: %v", collector.sshSessions)
	}
	collector.Delivered()
	collector.WatchSSH()
	if len(collector.sshSessions) != 0 {
		t.Fatalf("ya se envió: %v", collector.sshSessions)
	}
}
