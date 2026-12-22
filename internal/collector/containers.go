package collector

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Container es lo que usa un contenedor. El nombre no se envía: solo lo da Docker, y leerlo equivale a tener permisos de root.
type Container struct {
	ID string `json:"id"`
	// Porcentaje de toda la máquina, igual que en los procesos.
	CPUPct float64 `json:"cpu_pct"`
	Mem    uint64  `json:"mem"`
	// Límite de memoria del contenedor. No se envía si no tiene.
	MemLimit *uint64 `json:"mem_limit,omitempty"`
	// Procesos que cerró el sistema desde que arrancó el contenedor. Vuelve a 0 si se reinicia.
	OOMKills uint64 `json:"oom_kills"`
	// Unix s en que arrancó: si cambia, el contenedor se reinició.
	StartedAt int64 `json:"started_at"`
}

const maxContainers = 100

// readContainers mide cada contenedor con procesos vivos y devuelve también su CPU acumulada, para comparar en la siguiente lectura.
func (c *Collector) readContainers(processes []processStat, elapsedS float64, cpuCount int, bootTime int64) ([]Container, map[string]uint64) {
	paths := map[string]string{}
	firstStart := map[string]uint64{}
	for _, process := range processes {
		id := process.owner.container
		if process.owner.containerPath == "" {
			continue
		}
		if start, seen := firstStart[id]; !seen || process.startTime < start {
			firstStart[id] = process.startTime
		}
		paths[id] = process.owner.containerPath
	}

	containers := []Container{}
	cpuUsage := map[string]uint64{}
	for id, path := range paths {
		dir := filepath.Join(c.cgroupRoot, path)
		// El contenedor puede terminar mientras se lee: se ignora.
		current, err := os.ReadFile(filepath.Join(dir, "memory.current"))
		if err != nil {
			continue
		}
		read := func(name string) string {
			content, _ := os.ReadFile(filepath.Join(dir, name))
			return string(content)
		}
		container := Container{
			ID:        id,
			OOMKills:  parseKeyedValue(read("memory.events"), "oom_kill"),
			StartedAt: bootTime + int64(firstStart[id]/clockTicksPerSecond),
		}
		used, _ := strconv.ParseUint(strings.TrimSpace(string(current)), 10, 64)
		// Igual que `docker stats`: la caché de archivos que se puede liberar no cuenta.
		container.Mem = used - min(used, parseKeyedValue(read("memory.stat"), "inactive_file"))
		// Sin límite, el archivo dice "max" y no se puede convertir.
		if limit, err := strconv.ParseUint(strings.TrimSpace(read("memory.max")), 10, 64); err == nil {
			container.MemLimit = &limit
		}
		cpuUsage[id] = parseKeyedValue(read("cpu.stat"), "usage_usec")
		if before, ok := c.previousContainerCPU[id]; ok {
			container.CPUPct = round1(clampPct(counterRate(before, cpuUsage[id], elapsedS) / 1e6 / float64(cpuCount) * 100))
		}
		containers = append(containers, container)
	}
	sort.Slice(containers, func(i, j int) bool { return containers[i].Mem > containers[j].Mem })
	return containers[:min(maxContainers, len(containers))], cpuUsage
}
