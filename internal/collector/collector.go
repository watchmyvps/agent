// Package collector lee métricas de Linux desde /proc sin dependencias externas ni permisos de root.
package collector

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Payload es lo que se envía al backend (contrato v1, ver backend/src/services/agentpayload.schema.ts).
type Payload struct {
	V         int       `json:"v"`
	Agent     AgentInfo `json:"agent"`
	TS        int64     `json:"ts"`
	IntervalS int       `json:"interval_s"`
	BootTime  int64     `json:"boot_time"`
	CPU       CPU       `json:"cpu"`
	Mem       Mem       `json:"mem"`
	Disks     []Disk    `json:"disks"`
	Net       Net       `json:"net"`
	Procs     []Process `json:"procs"`
	// Solo con cgroup v2 (Ubuntu 22.04, Debian 11 o más nuevos). Vacío si no hay contenedores.
	Containers []Container `json:"containers,omitempty"`
	OOMKills   *uint64     `json:"oom_kills,omitempty"`
	// Puertos TCP que escuchan más allá de la propia máquina. No va si no se pudo leer.
	OpenPorts []int `json:"open_ports,omitzero"`
	// Sesiones de SSH vistas desde el envío anterior. No va si no hay systemd-logind; vacío si nadie entró.
	SSH []SSHSession `json:"ssh,omitzero"`
}

type AgentInfo struct {
	Version  string `json:"version"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
	Kernel   string `json:"kernel"`
}

type CPU struct {
	Pct       float64    `json:"pct"`
	Cores     []float64  `json:"cores"`
	Count     int        `json:"count"`
	IOWaitPct float64    `json:"iowait_pct"`
	StealPct  float64    `json:"steal_pct"`
	Load      [3]float64 `json:"load"`
}

type Mem struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Available uint64  `json:"available"`
	Pct       float64 `json:"pct"`
	SwapTotal uint64  `json:"swap_total"`
	SwapUsed  uint64  `json:"swap_used"`
	SwapPct   float64 `json:"swap_pct"`
}

type Disk struct {
	Mount  string `json:"mount"`
	FSType string `json:"fstype"`
	Total  uint64 `json:"total"`
	Used   uint64 `json:"used"`
	// Lo que pueden usar las apps (el "Avail" de df): menos que Total-Used si hay espacio reservado para root.
	Available uint64   `json:"available"`
	Pct       float64  `json:"pct"`
	InodesPct *float64 `json:"inodes_pct,omitempty"`
}

type Net struct {
	RxBps float64 `json:"rx_bps"`
	TxBps float64 `json:"tx_bps"`
}

// Process agrupa los procesos con el mismo nombre dentro del mismo servicio o contenedor (12 workers de php-fpm se reportan como uno).
type Process struct {
	Name string `json:"name"`
	// De quién es: servicio de systemd ("nginx") o contenedor (ID corto, como en `docker ps`). Vacíos si no es de ninguno.
	Service   string  `json:"service,omitempty"`
	Container string  `json:"container,omitempty"`
	Count     int     `json:"count"`
	CPUPct    float64 `json:"cpu_pct"`
	MemRSS    uint64  `json:"mem_rss"`
	MemPct    float64 `json:"mem_pct"`
	// Unix s en que arrancaron los procesos más nuevos del grupo (máx. 10): el panel ve si el problema empezó justo después.
	Starts []int64 `json:"starts"`
}

// Linux usa 100 ticks por segundo en prácticamente todas las distros (CONFIG_HZ no afecta a /proc).
const clockTicksPerSecond = 100

const topProcessesPerMetric = 5

const newestStartsPerProcess = 10

type processKey struct {
	pid       int
	startTime uint64
}

// Collector guarda la lectura anterior: CPU, red y procesos se calculan como diferencia entre dos lecturas.
type Collector struct {
	procRoot     string
	cgroupRoot   string
	sessionsRoot string
	version      string

	previousAt        time.Time
	previousTotal     cpuTimes
	previousCores     []cpuTimes
	previousNet       netTotals
	previousProcTicks map[processKey]uint64
	// Microsegundos de CPU usados por cada contenedor en la lectura anterior.
	previousContainerCPU map[string]uint64
	primed               bool

	// Vistas por WatchSSH y todavía sin enviar.
	sshSessions []SSHSession
}

func New(procRoot, cgroupRoot, sessionsRoot, version string) *Collector {
	return &Collector{procRoot: procRoot, cgroupRoot: cgroupRoot, sessionsRoot: sessionsRoot, version: version}
}

// Prime toma la lectura base. Sin ella, la primera medición de CPU no tendría con qué compararse.
func (c *Collector) Prime() error {
	total, cores, _, err := c.readProcStat()
	if err != nil {
		return err
	}
	c.previousAt = time.Now()
	c.previousTotal = total
	c.previousCores = cores
	c.previousNet = parseNetDev(c.readFile("net/dev"))
	ticks, processes := c.readProcessTicks()
	c.previousProcTicks = ticks
	_, c.previousContainerCPU = c.readContainers(processes, 0, 1, 0)
	c.primed = true
	return nil
}

// Collect mide todo y deja la lectura actual como base para la siguiente.
func (c *Collector) Collect(interval time.Duration) (*Payload, error) {
	if !c.primed {
		if err := c.Prime(); err != nil {
			return nil, err
		}
		time.Sleep(time.Second)
	}
	now := time.Now()
	elapsed := now.Sub(c.previousAt).Seconds()

	total, cores, bootTime, err := c.readProcStat()
	if err != nil {
		return nil, err
	}
	memory, err := parseMeminfo(c.readFile("meminfo"))
	if err != nil {
		return nil, err
	}
	load, _ := parseLoadavg(c.readFile("loadavg"))
	network := parseNetDev(c.readFile("net/dev"))

	usage := cpuUsageBetween(c.previousTotal, total)
	coreUsage := make([]float64, len(cores))
	if len(cores) == len(c.previousCores) {
		for i := range cores {
			coreUsage[i] = round1(cpuUsageBetween(c.previousCores[i], cores[i]).busyPct)
		}
	}
	cpuCount := max(len(cores), 1)

	payload := &Payload{
		V:         1,
		Agent:     c.agentInfo(),
		TS:        now.Unix(),
		IntervalS: int(interval.Seconds()),
		BootTime:  bootTime,
		CPU: CPU{
			Pct:       round1(usage.busyPct),
			Cores:     coreUsage,
			Count:     cpuCount,
			IOWaitPct: round1(usage.iowaitPct),
			StealPct:  round1(usage.stealPct),
			Load:      [3]float64{round2(load[0]), round2(load[1]), round2(load[2])},
		},
		Mem:   buildMem(memory),
		Disks: c.readDisks(),
		Net: Net{
			RxBps: round1(counterRate(c.previousNet.rx, network.rx, elapsed)),
			TxBps: round1(counterRate(c.previousNet.tx, network.tx, elapsed)),
		},
		Procs: []Process{},
	}
	if oomKills, ok := parseVmstatOOM(c.readFile("vmstat")); ok {
		payload.OOMKills = &oomKills
	}

	currentTicks, processes := c.readProcessTicks()
	payload.Procs = topProcesses(processes, c.previousProcTicks, elapsed, cpuCount, memory.total, bootTime)
	containers, containerCPU := c.readContainers(processes, elapsed, cpuCount, bootTime)
	payload.Containers = containers
	payload.OpenPorts = c.readOpenPorts()
	c.WatchSSH()
	payload.SSH = c.sshSessions

	c.previousAt = now
	c.previousTotal = total
	c.previousCores = cores
	c.previousNet = network
	c.previousProcTicks = currentTicks
	c.previousContainerCPU = containerCPU
	return payload, nil
}

func (c *Collector) readFile(name string) string {
	content, err := os.ReadFile(filepath.Join(c.procRoot, name))
	if err != nil {
		return ""
	}
	return string(content)
}

func (c *Collector) readProcStat() (cpuTimes, []cpuTimes, int64, error) {
	return parseProcStat(c.readFile("stat"))
}

func (c *Collector) agentInfo() AgentInfo {
	hostname, _ := os.Hostname()
	osRelease, err := os.ReadFile("/etc/os-release")
	if err != nil {
		osRelease, _ = os.ReadFile("/usr/lib/os-release")
	}
	return AgentInfo{
		Version:  c.version,
		OS:       parseOSRelease(string(osRelease)),
		Arch:     runtime.GOARCH,
		Hostname: hostname,
		Kernel:   strings.TrimSpace(c.readFile("sys/kernel/osrelease")),
	}
}

func buildMem(memory memInfo) Mem {
	used := memory.total - min(memory.available, memory.total)
	swapUsed := memory.swapTotal - min(memory.swapFree, memory.swapTotal)
	return Mem{
		Total:     memory.total,
		Used:      used,
		Available: memory.available,
		Pct:       round1(percentage(used, memory.total)),
		SwapTotal: memory.swapTotal,
		SwapUsed:  swapUsed,
		SwapPct:   round1(percentage(swapUsed, memory.swapTotal)),
	}
}

func (c *Collector) readDisks() []Disk {
	disks := []Disk{}
	for _, mount := range selectDiskMounts(parseMounts(c.readFile("self/mounts"))) {
		// En contenedores aparecen archivos montados (/etc/hosts, /etc/resolv.conf): no son discos.
		info, err := os.Stat(mount.mountPoint)
		if err != nil || !info.IsDir() {
			continue
		}
		var stats syscall.Statfs_t
		if err := syscall.Statfs(mount.mountPoint, &stats); err != nil || stats.Blocks == 0 {
			continue
		}
		blockSize := uint64(stats.Bsize)
		total := stats.Blocks * blockSize
		used := (stats.Blocks - stats.Bfree) * blockSize
		available := stats.Bavail * blockSize
		disk := Disk{
			Mount:     mount.mountPoint,
			FSType:    mount.fsType,
			Total:     total,
			Used:      used,
			Available: available,
			// Igual que `df`: el espacio reservado para root no cuenta como disponible.
			Pct: round1(percentage(used, used+available)),
		}
		if stats.Files > 0 {
			inodesPct := round1(percentage(stats.Files-stats.Ffree, stats.Files))
			disk.InodesPct = &inodesPct
		}
		disks = append(disks, disk)
	}
	return disks
}

// readProcessTicks lee /proc/<pid>/stat y /proc/<pid>/cgroup de todos los procesos.
func (c *Collector) readProcessTicks() (map[processKey]uint64, []processStat) {
	entries, err := os.ReadDir(c.procRoot)
	ticks := map[processKey]uint64{}
	if err != nil {
		return ticks, nil
	}
	var processes []processStat
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		// El proceso puede terminar entre ReadDir y ReadFile: se ignora.
		content, err := os.ReadFile(filepath.Join(c.procRoot, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		stat, err := parseProcessStat(string(content))
		if err != nil {
			continue
		}
		stat.owner = parseProcessCgroup(c.readFile(filepath.Join(entry.Name(), "cgroup")))
		ticks[processKey{stat.pid, stat.startTime}] = stat.ticks
		processes = append(processes, stat)
	}
	return ticks, processes
}

type processGroup struct {
	name, service, container string
}

// topProcesses agrupa por nombre y dueño (servicio o contenedor) y devuelve los que más CPU y memoria usan (máximo 2×5, sin repetir).
func topProcesses(processes []processStat, previousTicks map[processKey]uint64, elapsedS float64, cpuCount int, memTotal uint64, bootTime int64) []Process {
	pageSize := uint64(os.Getpagesize())
	groups := map[processGroup]*Process{}
	for _, stat := range processes {
		key := processGroup{stat.name, stat.owner.service, stat.owner.container}
		group, exists := groups[key]
		if !exists {
			group = &Process{Name: key.name, Service: key.service, Container: key.container}
			groups[key] = group
		}
		group.Count++
		group.Starts = append(group.Starts, bootTime+int64(stat.startTime/clockTicksPerSecond))
		if stat.rssPages > 0 {
			group.MemRSS += uint64(stat.rssPages) * pageSize
		}
		// Procesos nuevos (sin lectura anterior) no suman CPU hasta la siguiente medición.
		if before, ok := previousTicks[processKey{stat.pid, stat.startTime}]; ok && stat.ticks >= before && elapsedS > 0 {
			group.CPUPct += float64(stat.ticks-before) / clockTicksPerSecond / elapsedS / float64(cpuCount) * 100
		}
	}

	all := make([]*Process, 0, len(groups))
	for _, group := range groups {
		group.CPUPct = round1(clampPct(group.CPUPct))
		group.MemPct = round1(percentage(group.MemRSS, memTotal))
		all = append(all, group)
	}

	selected := []Process{}
	seen := map[*Process]bool{}
	pick := func(less func(a, b *Process) bool) {
		sort.Slice(all, func(i, j int) bool { return less(all[i], all[j]) })
		for _, group := range all[:min(topProcessesPerMetric, len(all))] {
			if !seen[group] && (group.CPUPct > 0 || group.MemRSS > 0) {
				seen[group] = true
				selected = append(selected, *group)
			}
		}
	}
	pick(func(a, b *Process) bool { return a.CPUPct > b.CPUPct })
	pick(func(a, b *Process) bool { return a.MemRSS > b.MemRSS })
	for i := range selected {
		starts := selected[i].Starts
		sort.Slice(starts, func(a, b int) bool { return starts[a] > starts[b] })
		selected[i].Starts = starts[:min(newestStartsPerProcess, len(starts))]
	}
	return selected
}

// counterRate da bytes por segundo; si el contador se reinició (reboot, interfaz nueva) devuelve 0.
func counterRate(previous, current uint64, elapsedS float64) float64 {
	if current < previous || elapsedS <= 0 {
		return 0
	}
	return float64(current-previous) / elapsedS
}

func percentage(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return clampPct(float64(part) / float64(total) * 100)
}

func round1(value float64) float64 { return math.Round(value*10) / 10 }
func round2(value float64) float64 { return math.Round(value*100) / 100 }
