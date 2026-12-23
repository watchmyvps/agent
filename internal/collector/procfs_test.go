package collector

import (
	"os"
	"path/filepath"
	"strings"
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

func TestParseProcessCgroup(t *testing.T) {
	id := strings.Repeat("3e3e6c510448", 6)[:64]
	cases := map[string]processOwner{
		"0::/system.slice/nginx.service\n":                                         {service: "nginx"},
		"0::/system.slice/system-postgresql.slice/postgresql@16-main.service\n":    {service: "postgresql@16-main"},
		"0::/user.slice/user-1000.slice/session-3.scope\n":                         {},
		"0::/user.slice/user-1000.slice/user@1000.service/init.scope\n":            {},
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/bot.service\n": {service: "bot"},
		"0::/\n": {},
		"":       {},
		"0::/system.slice/docker-" + id + ".scope\n":                               {container: "3e3e6c510448", containerPath: "/system.slice/docker-" + id + ".scope"},
		"0::/docker/" + id + "\n":                                                  {container: "3e3e6c510448", containerPath: "/docker/" + id},
		"0::/machine.slice/libpod-" + id + ".scope/container\n":                    {container: "3e3e6c510448", containerPath: "/machine.slice/libpod-" + id + ".scope"},
		"0::/kubepods.slice/kubepods-pod1.slice/cri-containerd-" + id + ".scope\n": {container: "3e3e6c510448", containerPath: "/kubepods.slice/kubepods-pod1.slice/cri-containerd-" + id + ".scope"},
		// cgroup v1: se sabe de quién es, pero las cifras del contenedor están en otras rutas y no se leen.
		"4:memory:/docker/" + id + "\n1:name=systemd:/docker/" + id + "\n0::/system.slice/containerd.service\n": {container: "3e3e6c510448"},
		"4:memory:/system.slice/nginx.service\n1:name=systemd:/system.slice/nginx.service\n":                    {service: "nginx"},
	}
	for content, expected := range cases {
		if owner := parseProcessCgroup(content); owner != expected {
			t.Errorf("%q: %+v, se esperaba %+v", content, owner, expected)
		}
	}
}

func TestTopProcessesSeparatesOwners(t *testing.T) {
	processes := []processStat{
		{pid: 1, startTime: 1, name: "node", rssPages: 10, owner: processOwner{container: "aaaaaaaaaaaa"}},
		{pid: 2, startTime: 1, name: "node", rssPages: 30, owner: processOwner{container: "bbbbbbbbbbbb"}},
		{pid: 3, startTime: 1, name: "node", rssPages: 20, owner: processOwner{service: "shop-api"}},
	}
	memory := map[processOwner]uint64{}
	for _, process := range topProcesses(processes, nil, 10, 1, 1<<40, 0) {
		memory[processOwner{service: process.Service, container: process.Container}] = process.MemRSS / uint64(os.Getpagesize())
	}
	if len(memory) != 3 || memory[processOwner{container: "aaaaaaaaaaaa"}] != 10 || memory[processOwner{container: "bbbbbbbbbbbb"}] != 30 || memory[processOwner{service: "shop-api"}] != 20 {
		t.Fatalf("cada dueño debería ir aparte: %+v", memory)
	}
}

func TestReadContainers(t *testing.T) {
	root := t.TempDir()
	write := func(container string, files map[string]string) {
		if err := os.MkdirAll(filepath.Join(root, container), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(root, container, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("limited", map[string]string{
		"memory.current": "1000\n", "memory.stat": "anon 700\ninactive_file 300\n", "memory.max": "2000\n",
		"memory.events": "oom 2\noom_kill 1\n", "cpu.stat": "usage_usec 6000000\nuser_usec 1\n",
	})
	write("free", map[string]string{"memory.current": "100\n", "memory.max": "max\n"})
	processes := []processStat{
		{startTime: 900, owner: processOwner{container: "limited", containerPath: "/limited"}},
		{startTime: 500, owner: processOwner{container: "limited", containerPath: "/limited"}},
		{startTime: 500, owner: processOwner{container: "free", containerPath: "/free"}},
		{startTime: 500, owner: processOwner{container: "gone", containerPath: "/gone"}},
		{startTime: 500, owner: processOwner{service: "nginx"}},
	}
	c := New("/proc", root, "", "test")
	c.previousContainerCPU = map[string]uint64{"limited": 1_000_000}
	// 5 s de CPU en 10 s con 2 núcleos: 25% de la máquina.
	containers, usage := c.readContainers(processes, 10, 2, 1_700_000_000)
	if len(containers) != 2 || usage["limited"] != 6_000_000 {
		t.Fatalf("contenedores inesperados: %+v %v", containers, usage)
	}
	limited, free := containers[0], containers[1]
	if limited.Mem != 700 || limited.MemLimit == nil || *limited.MemLimit != 2000 || limited.OOMKills != 1 || limited.CPUPct != 25 || limited.StartedAt != 1_700_000_005 {
		t.Fatalf("contenedor con límite inesperado: %+v", limited)
	}
	if free.MemLimit != nil || free.CPUPct != 0 {
		t.Fatalf("sin límite ni lectura anterior: %+v", free)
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
