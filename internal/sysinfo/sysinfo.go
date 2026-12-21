package sysinfo

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GPUInfo holds metrics reported by nvidia-smi for one physical GPU.
type GPUInfo struct {
	Index        int     `json:"index"`
	UUID         string  `json:"uuid"`
	Name         string  `json:"name"`
	UtilPct      int     `json:"util_pct"`
	MemUsedMiB   int     `json:"mem_used_mib"`
	MemFreeMiB   int     `json:"mem_free_mib"`
	MemTotalMiB  int     `json:"mem_total_mib"`
	TempC        int     `json:"temp_c"`
	PowerW       float64 `json:"power_w"`
	PowerLimitW  float64 `json:"power_limit_w"`
	SMClockMHz   int     `json:"sm_clock_mhz"`
	MemClockMHz  int     `json:"mem_clock_mhz"`
	PCIeGen      string  `json:"pcie_gen"`
	PCIeWidth    string  `json:"pcie_width"`
	PCIeGenMax   string  `json:"pcie_gen_max,omitempty"`
	PCIeWidthMax string  `json:"pcie_width_max,omitempty"`
	PCIAddress   string  `json:"pci_address"`
	ModelLoaded  bool    `json:"model_loaded,omitempty"`
}

// SystemInfo holds host CPU, memory, load average, and uptime metrics (works on any Linux host).
type SystemInfo struct {
	Hostname     string  `json:"hostname"`
	CPUPct       float64 `json:"cpu_pct"`
	CPUCores     int     `json:"cpu_cores"`
	MemUsedMiB   int64   `json:"mem_used_mib"`
	MemAvailMiB  int64   `json:"mem_avail_mib"`
	MemTotalMiB  int64   `json:"mem_total_mib"`
	Load1        float64 `json:"load_1"`
	Load5        float64 `json:"load_5"`
	Load15       float64 `json:"load_15"`
	UptimeSec    int64   `json:"uptime_sec"`
}

// Snapshot is the combined GPU + host system telemetry payload.
type Snapshot struct {
	ObservedAt time.Time  `json:"observed_at"`
	Source     string     `json:"source"` // local | http | mock | disabled
	System     SystemInfo `json:"system"`
	GPUs       []GPUInfo  `json:"gpus"`
	GPUError   string     `json:"gpu_error,omitempty"`
	TotalPowerW float64   `json:"total_power_w"`
}

// Collector samples Linux /proc metrics and optional nvidia-smi GPU metrics.
type Collector struct {
	mu       sync.Mutex
	prevIdle uint64
	prevTot  uint64
	hasPrev  bool
}

func NewCollector() *Collector {
	return &Collector{}
}

// Collect gathers current system metrics and tries nvidia-smi if available.
func (c *Collector) Collect(ctx context.Context) Snapshot {
	snap := Snapshot{
		ObservedAt: time.Now().UTC(),
		Source:     "local",
		System:     c.collectSystem(),
		GPUs:       []GPUInfo{},
	}
	gpus, err := QueryNvidiaSMI(ctx)
	if err != nil {
		snap.GPUError = err.Error()
	} else {
		snap.GPUs = append(snap.GPUs, gpus...)
	}
	if amdGPUs, aErr := QueryAMDGPU(ctx); aErr == nil && len(amdGPUs) > 0 {
		snap.GPUs = append(snap.GPUs, amdGPUs...)
		snap.GPUError = ""
	}
	if intelGPUs, iErr := QueryIntelGPU(ctx); iErr == nil && len(intelGPUs) > 0 {
		snap.GPUs = append(snap.GPUs, intelGPUs...)
		snap.GPUError = ""
	}
	for i := range snap.GPUs {
		snap.TotalPowerW += snap.GPUs[i].PowerW
	}
	return snap
}

// QueryNvidiaSMI executes nvidia-smi and parses the CSV output.
func QueryNvidiaSMI(ctx context.Context) ([]GPUInfo, error) {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil, fmt.Errorf("nvidia-smi not installed")
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "nvidia-smi",
		"--query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.free,memory.total,temperature.gpu,power.draw,power.limit,clocks.sm,clocks.mem,pcie.link.gen.current,pcie.link.width.current,pci.bus_id,pcie.link.gen.max,pcie.link.width.max",
		"--format=csv,noheader,nounits",
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi failed: %w", err)
	}
	return ParseNvidiaSMICSV(string(out))
}

// ParseNvidiaSMICSV parses --format=csv,noheader,nounits output from nvidia-smi.
func ParseNvidiaSMICSV(raw string) ([]GPUInfo, error) {
	var gpus []GPUInfo
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 10 {
			continue
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		g := GPUInfo{
			Index:       parseInt(parts[0]),
			UUID:        parts[1],
			Name:        parts[2],
			UtilPct:     parseInt(parts[3]),
			MemUsedMiB:  parseInt(parts[4]),
			MemFreeMiB:  parseInt(parts[5]),
			MemTotalMiB: parseInt(parts[6]),
			TempC:       parseInt(parts[7]),
			PowerW:      parseFloat(parts[8]),
			PowerLimitW: parseFloat(parts[9]),
		}
		if len(parts) > 10 {
			g.SMClockMHz = parseInt(parts[10])
		}
		if len(parts) > 11 {
			g.MemClockMHz = parseInt(parts[11])
		}
		if len(parts) > 12 {
			g.PCIeGen = parts[12]
		}
		if len(parts) > 13 {
			g.PCIeWidth = parts[13]
		}
		if len(parts) > 14 {
			g.PCIAddress = parts[14]
		}
		if len(parts) > 15 {
			g.PCIeGenMax = parts[15]
		}
		if len(parts) > 16 {
			g.PCIeWidthMax = parts[16]
		}
		// Heuristic: GPU is considered loaded if > 2 GiB VRAM is allocated.
		g.ModelLoaded = g.MemUsedMiB > 2048
		gpus = append(gpus, g)
	}
	if len(gpus) == 0 {
		return nil, fmt.Errorf("nvidia-smi returned no GPU rows")
	}
	return gpus, nil
}

func (c *Collector) collectSystem() SystemInfo {
	si := SystemInfo{}
	if h, err := os.Hostname(); err == nil {
		si.Hostname = h
	}
	// CPU % from /proc/stat delta
	if idle, total, cores, ok := readProcStat(); ok {
		si.CPUCores = cores
		c.mu.Lock()
		if c.hasPrev && total > c.prevTot {
			dTotal := float64(total - c.prevTot)
			dIdle := float64(idle - c.prevIdle)
			pct := (1.0 - dIdle/dTotal) * 100.0
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			si.CPUPct = pct
		}
		c.prevIdle = idle
		c.prevTot = total
		c.hasPrev = true
		c.mu.Unlock()
	}
	// Memory from /proc/meminfo
	if tot, avail, ok := readProcMeminfo(); ok {
		si.MemTotalMiB = tot
		si.MemAvailMiB = avail
		si.MemUsedMiB = tot - avail
	}
	// Load averages from /proc/loadavg
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 3 {
			si.Load1 = parseFloat(fields[0])
			si.Load5 = parseFloat(fields[1])
			si.Load15 = parseFloat(fields[2])
		}
	}
	// Uptime from /proc/uptime
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 1 {
			si.UptimeSec = int64(parseFloat(fields[0]))
		}
	}
	return si
}

func readProcStat() (idle, total uint64, cores int, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, 0, false
	}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "cpu ") {
			fields := strings.Fields(line)
			if len(fields) < 5 {
				continue
			}
			var vals []uint64
			for _, f := range fields[1:] {
				v, _ := strconv.ParseUint(f, 10, 64)
				vals = append(vals, v)
				total += v
			}
			idle = vals[3]
			if len(vals) > 4 {
				idle += vals[4] // iowait
			}
			ok = true
		} else if strings.HasPrefix(line, "cpu") && len(line) > 3 && line[3] >= '0' && line[3] <= '9' {
			cores++
		}
	}
	return idle, total, cores, ok
}

func readProcMeminfo() (totalMiB, availMiB int64, ok bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	var totKB, availKB, freeKB int64
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseInt(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			totKB = v
		case "MemAvailable:":
			availKB = v
		case "MemFree:":
			freeKB = v
		}
	}
	if totKB <= 0 {
		return 0, 0, false
	}
	if availKB <= 0 {
		availKB = freeKB
	}
	return totKB / 1024, availKB / 1024, true
}

func parseInt(s string) int {
	if s == "" || s == "[N/A]" || s == "N/A" {
		return 0
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return int(parseFloat(s))
	}
	return v
}

func parseFloat(s string) float64 {
	if s == "" || s == "[N/A]" || s == "N/A" {
		return 0
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}
