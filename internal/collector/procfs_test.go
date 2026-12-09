package collector

import (
	"testing"
)

const procStatSample = `cpu  1000 0 500 8000 300 0 200 0 0 0
cpu0 500 0 250 4000 150 0 100 0 0 0
cpu1 500 0 250 4000 150 0 100 0 0 0
intr 12345
btime 1700000000
processes 999
`

func TestParseProcStat(t *testing.T) {
	total, cores, bootTime, err := parseProcStat(procStatSample)
	if err != nil {
		t.Fatal(err)
	}
	if total.user != 1000 || total.iowait != 300 || len(cores) != 2 || bootTime != 1700000000 {
		t.Fatalf("lectura inesperada: %+v cores=%d boot=%d", total, len(cores), bootTime)
	}
}

func TestCPUUsageBetween(t *testing.T) {
	previous := cpuTimes{user: 100, idle: 900}
	current := cpuTimes{user: 160, system: 20, idle: 900, iowait: 10, steal: 10}
	usage := cpuUsageBetween(previous, current)
	// delta total 100: ocupado 80 (60 user + 20 system), iowait 10 cuenta como inactivo, steal 10 ocupado.
	if usage.busyPct != 90 || usage.iowaitPct != 10 || usage.stealPct != 10 {
		t.Fatalf("uso inesperado: %+v", usage)
	}
	if zero := cpuUsageBetween(current, current); zero.busyPct != 0 {
		t.Fatalf("sin delta debería ser 0: %+v", zero)
	}
}

func TestParseMeminfo(t *testing.T) {
	info, err := parseMeminfo("MemTotal:        2000 kB\nMemFree:          100 kB\nMemAvailable:     500 kB\nSwapTotal:       1000 kB\nSwapFree:         250 kB\n")
	if err != nil {
		t.Fatal(err)
	}
	if info.total != 2000*1024 || info.available != 500*1024 || info.swapFree != 250*1024 {
		t.Fatalf("meminfo inesperado: %+v", info)
	}
	mem := buildMem(info)
	if mem.Pct != 75 || mem.SwapPct != 75 {
		t.Fatalf("porcentajes inesperados: %+v", mem)
	}

	old, _ := parseMeminfo("MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 150 kB\n")
	if old.available != 300*1024 {
		t.Fatalf("kernel viejo sin MemAvailable: %+v", old)
	}
}

func TestParseNetDevSkipsVirtualInterfaces(t *testing.T) {
	content := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 9999 1 0 0 0 0 0 0 9999 1 0 0 0 0 0 0
  eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0
docker0: 5000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0
veth12ab: 5000 1 0 0 0 0 0 0 5000 1 0 0 0 0 0 0
  ens5: 10 1 0 0 0 0 0 0 20 1 0 0 0 0 0 0
`
	totals := parseNetDev(content)
	if totals.rx != 1010 || totals.tx != 2020 {
		t.Fatalf("totales inesperados: %+v", totals)
	}
}

func TestSelectDiskMounts(t *testing.T) {
	content := `overlay / overlay rw 0 0
proc /proc proc rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/vda1 /etc/hosts ext4 rw 0 0
/dev/vda1 /etc/resolv.conf ext4 rw 0 0
/dev/vdb1 /mnt/my\040data ext4 rw 0 0
/dev/loop0 /snap/core/123 squashfs ro 0 0
/dev/vdc /data btrfs rw 0 0
/dev/vdc /data/sub btrfs rw 0 0
server:/export /mnt/nfs nfs4 rw 0 0
overlay /var/lib/docker/overlay2/abc/merged overlay rw 0 0
`
	mounts := selectDiskMounts(parseMounts(content))
	var paths []string
	for _, mount := range mounts {
		paths = append(paths, mount.mountPoint)
	}
	// /etc/hosts sí pasa este filtro (es ext4); el collector lo descarta después porque no es una carpeta.
	want := []string{"/", "/data", "/etc/hosts", "/mnt/my data"}
	if len(paths) != len(want) {
		t.Fatalf("discos inesperados: %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("discos inesperados: %v", paths)
		}
	}
}

func TestParseProcessStatWithTrickyName(t *testing.T) {
	content := "1234 (my (weird) proc) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 1 0 98765 1000000 300 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0"
	stat, err := parseProcessStat(content)
	if err != nil {
		t.Fatal(err)
	}
	if stat.pid != 1234 || stat.name != "my (weird) proc" || stat.ticks != 300 || stat.startTime != 98765 || stat.rssPages != 300 {
		t.Fatalf("stat inesperado: %+v", stat)
	}
}

func TestParseVmstatOOM(t *testing.T) {
	if value, ok := parseVmstatOOM("pgfault 10\noom_kill 3\n"); !ok || value != 3 {
		t.Fatalf("oom_kill inesperado: %d %v", value, ok)
	}
	if _, ok := parseVmstatOOM("pgfault 10\n"); ok {
		t.Fatal("kernels sin oom_kill no deberían reportarlo")
	}
}

func TestTopProcessesGroupsByName(t *testing.T) {
	previous := map[processKey]uint64{{1, 100}: 0, {2, 2000}: 0, {3, 30}: 0}
	processes := []processStat{
		{pid: 1, startTime: 100, name: "php-fpm", ticks: 100, rssPages: 10},
		{pid: 2, startTime: 2000, name: "php-fpm", ticks: 100, rssPages: 10},
		{pid: 3, startTime: 30, name: "postgres", ticks: 50, rssPages: 1000},
		{pid: 4, startTime: 40, name: "nuevo", ticks: 9999, rssPages: 1},
	}
	// 10 s, 2 núcleos: 200 ticks = 2 s de CPU = 10% de la máquina.
	top := topProcesses(processes, previous, 10, 2, 1<<40, 1_700_000_000)
	if len(top) == 0 || top[0].Name != "php-fpm" || top[0].Count != 2 || top[0].CPUPct != 10 {
		t.Fatalf("top inesperado: %+v", top)
	}
	// startTime viene en ticks desde el arranque (100 por segundo); el más nuevo va primero.
	if starts := top[0].Starts; len(starts) != 2 || starts[0] != 1_700_000_020 || starts[1] != 1_700_000_001 {
		t.Fatalf("arranques inesperados: %v", starts)
	}
	for _, process := range top {
		if process.Name == "nuevo" && process.CPUPct != 0 {
			t.Fatalf("un proceso sin lectura anterior no debería sumar CPU: %+v", process)
		}
	}
}

func TestCounterRate(t *testing.T) {
	if rate := counterRate(100, 1100, 10); rate != 100 {
		t.Fatalf("rate inesperado: %v", rate)
	}
	if rate := counterRate(1100, 100, 10); rate != 0 {
		t.Fatalf("contador reiniciado debería dar 0: %v", rate)
	}
}
