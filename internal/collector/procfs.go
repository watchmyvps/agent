package collector

// Parsers de archivos de /proc. Son funciones puras sobre texto para poder probarlas con ejemplos.

import (
	"bufio"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type cpuTimes struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
}

// El tiempo "guest" ya viene incluido en user, por eso no se suma.
func (t cpuTimes) total() uint64 {
	return t.user + t.nice + t.system + t.idle + t.iowait + t.irq + t.softirq + t.steal
}

// parseProcStat lee /proc/stat: tiempos de CPU total, por núcleo, y la hora de arranque (btime).
func parseProcStat(content string) (total cpuTimes, cores []cpuTimes, bootTime int64, err error) {
	foundTotal := false
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		switch {
		case fields[0] == "cpu":
			total = parseCPUFields(fields[1:])
			foundTotal = true
		case strings.HasPrefix(fields[0], "cpu"):
			cores = append(cores, parseCPUFields(fields[1:]))
		case fields[0] == "btime" && len(fields) > 1:
			bootTime, _ = strconv.ParseInt(fields[1], 10, 64)
		}
	}
	if !foundTotal {
		return total, nil, 0, errors.New("/proc/stat has no cpu line")
	}
	return total, cores, bootTime, nil
}

func parseCPUFields(fields []string) cpuTimes {
	values := make([]uint64, 8)
	for i := 0; i < len(values) && i < len(fields); i++ {
		values[i], _ = strconv.ParseUint(fields[i], 10, 64)
	}
	return cpuTimes{values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7]}
}

type cpuUsage struct {
	busyPct, iowaitPct, stealPct float64
}

// cpuUsageBetween calcula el uso entre dos lecturas. iowait cuenta como inactivo: la CPU está esperando al disco.
func cpuUsageBetween(previous, current cpuTimes) cpuUsage {
	delta := float64(current.total()) - float64(previous.total())
	if delta <= 0 {
		return cpuUsage{}
	}
	idle := float64(current.idle+current.iowait) - float64(previous.idle+previous.iowait)
	return cpuUsage{
		busyPct:   clampPct((delta - idle) / delta * 100),
		iowaitPct: clampPct((float64(current.iowait) - float64(previous.iowait)) / delta * 100),
		stealPct:  clampPct((float64(current.steal) - float64(previous.steal)) / delta * 100),
	}
}

type memInfo struct {
	total, available, swapTotal, swapFree uint64
}

// parseMeminfo lee /proc/meminfo (valores en kB) y devuelve bytes.
func parseMeminfo(content string) (memInfo, error) {
	values := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		key, rest, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err == nil {
			values[key] = kb * 1024
		}
	}
	info := memInfo{
		total:     values["MemTotal"],
		available: values["MemAvailable"],
		swapTotal: values["SwapTotal"],
		swapFree:  values["SwapFree"],
	}
	if info.total == 0 {
		return info, errors.New("/proc/meminfo has no MemTotal")
	}
	// Kernels anteriores a 3.14 no tienen MemAvailable: se aproxima como lo hacía `free`.
	if _, ok := values["MemAvailable"]; !ok {
		info.available = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	return info, nil
}

func parseLoadavg(content string) ([3]float64, error) {
	var load [3]float64
	fields := strings.Fields(content)
	if len(fields) < 3 {
		return load, errors.New("/proc/loadavg has an unexpected format")
	}
	for i := range load {
		load[i], _ = strconv.ParseFloat(fields[i], 64)
	}
	return load, nil
}

type netTotals struct {
	rx, tx uint64
}

// Interfaces que duplican tráfico que ya pasa por la interfaz física (Docker, VPNs, bridges).
var virtualInterfacePrefixes = []string{"lo", "docker", "br-", "veth", "virbr", "vnet", "cni", "flannel", "cali", "kube", "tun", "tap", "wg", "tailscale", "zt"}

// parseNetDev suma bytes recibidos y enviados de las interfaces reales en /proc/net/dev.
func parseNetDev(content string) netTotals {
	var totals netTotals
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		name, rest, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		if hasAnyPrefix(name, virtualInterfacePrefixes) {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(fields[0], 10, 64)
		tx, _ := strconv.ParseUint(fields[8], 10, 64)
		totals.rx += rx
		totals.tx += tx
	}
	return totals
}

// parseVmstatOOM devuelve el contador oom_kill (kernel 4.13+).
func parseVmstatOOM(content string) (uint64, bool) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && fields[0] == "oom_kill" {
			value, err := strconv.ParseUint(fields[1], 10, 64)
			return value, err == nil
		}
	}
	return 0, false
}

type mountEntry struct {
	device, mountPoint, fsType string
}

func parseMounts(content string) []mountEntry {
	var entries []mountEntry
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		entries = append(entries, mountEntry{device: fields[0], mountPoint: unescapeMountPath(fields[1]), fsType: fields[2]})
	}
	return entries
}

// /proc/mounts escapa espacios y tabs como \040 y \011.
func unescapeMountPath(path string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(path)
}

// Sistemas de archivos de disco. Se excluyen los de red (nfs, cifs): statfs puede colgarse si el servidor remoto no responde.
var diskFilesystems = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true, "f2fs": true, "jfs": true,
	"reiserfs": true, "vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true, "bcachefs": true,
}

var ignoredMountPrefixes = []string{"/proc", "/sys", "/dev", "/run", "/snap", "/var/lib/docker", "/var/lib/containers", "/var/lib/kubelet"}

const maxDisks = 16

// selectDiskMounts elige los discos a reportar: "/" siempre, más los sistemas de archivos reales,
// sin repetir dispositivo (btrfs y bind mounts aparecen varias veces) y con "/" primero.
func selectDiskMounts(entries []mountEntry) []mountEntry {
	byDevice := map[string]mountEntry{}
	for _, entry := range entries {
		isRoot := entry.mountPoint == "/"
		if !isRoot && (!diskFilesystems[entry.fsType] || hasAnyPathPrefix(entry.mountPoint, ignoredMountPrefixes)) {
			continue
		}
		current, exists := byDevice[entry.device]
		if !exists || isRoot || (current.mountPoint != "/" && len(entry.mountPoint) < len(current.mountPoint)) {
			byDevice[entry.device] = entry
		}
	}
	selected := make([]mountEntry, 0, len(byDevice))
	for _, entry := range byDevice {
		selected = append(selected, entry)
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].mountPoint == "/" || selected[j].mountPoint == "/" {
			return selected[i].mountPoint == "/"
		}
		return selected[i].mountPoint < selected[j].mountPoint
	})
	if len(selected) > maxDisks {
		selected = selected[:maxDisks]
	}
	return selected
}

func parseOSRelease(content string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		if value, found := strings.CutPrefix(scanner.Text(), "PRETTY_NAME="); found {
			return strings.Trim(value, `"'`)
		}
	}
	return "Linux"
}

type processStat struct {
	pid       int
	name      string
	ticks     uint64 // utime + stime
	startTime uint64
	rssPages  int64
	owner     processOwner
}

// parseProcessStat lee /proc/<pid>/stat. El nombre va entre paréntesis y puede contener espacios o ")".
func parseProcessStat(content string) (processStat, error) {
	open := strings.IndexByte(content, '(')
	close := strings.LastIndexByte(content, ')')
	if open < 0 || close < open {
		return processStat{}, errors.New("process stat has an unexpected format")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(content[:open]))
	if err != nil {
		return processStat{}, err
	}
	// Después del nombre: el campo 3 (state) queda en el índice 0, así que utime (14) es el índice 11.
	fields := strings.Fields(content[close+1:])
	if len(fields) < 22 {
		return processStat{}, errors.New("process stat is incomplete")
	}
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	startTime, _ := strconv.ParseUint(fields[19], 10, 64)
	rssPages, _ := strconv.ParseInt(fields[21], 10, 64)
	return processStat{pid: pid, name: content[open+1 : close], ticks: utime + stime, startTime: startTime, rssPages: rssPages}, nil
}

// processOwner dice de quién es un proceso: un contenedor o un servicio de systemd (nunca los dos).
type processOwner struct {
	service   string
	container string
	// Carpeta del contenedor dentro de /sys/fs/cgroup. Vacía con cgroup v1.
	containerPath string
}

// "docker-<id>.scope" (Docker con systemd), "<id>" (Docker sin systemd), "libpod-<id>.scope" (Podman), "cri-containerd-<id>.scope" (Kubernetes).
var containerCgroup = regexp.MustCompile(`^(?:[a-z-]+-)?([0-9a-f]{64})(?:\.scope)?$`)

// El ID que muestra `docker ps`.
const shortContainerID = 12

// parseProcessCgroup lee /proc/<pid>/cgroup. Cada línea es "jerarquía:controladores:ruta"; en cgroup v2 hay una sola, "0::/ruta".
func parseProcessCgroup(content string) processOwner {
	service := ""
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		segments := strings.Split(parts[2], "/")
		for i, segment := range segments {
			if match := containerCgroup.FindStringSubmatch(segment); match != nil {
				owner := processOwner{container: match[1][:shortContainerID]}
				if parts[0] == "0" {
					owner.containerPath = strings.Join(segments[:i+1], "/")
				}
				return owner
			}
			// "user@1000" es la sesión de un usuario, no un servicio.
			if name, found := strings.CutSuffix(segment, ".service"); found && !strings.HasPrefix(name, "user@") {
				service = name
			}
		}
	}
	return processOwner{service: service}
}

// parseKeyedValue busca "clave valor" en archivos como cpu.stat, memory.stat y memory.events. Si no está, 0.
func parseKeyedValue(content, key string) uint64 {
	for _, line := range strings.Split(content, "\n") {
		if name, value, found := strings.Cut(line, " "); found && name == key {
			number, _ := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			return number
		}
	}
	return 0
}

func hasAnyPrefix(value string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

// Como hasAnyPrefix pero respetando carpetas: "/devdata" no coincide con "/dev".
func hasAnyPathPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func clampPct(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
