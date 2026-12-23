package sysinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// QueryAMDGPU attempts rocm-smi JSON first, then falls back to Linux /sys/class/drm for AMD GPUs (vendor 0x1002).
func QueryAMDGPU(ctx context.Context) ([]GPUInfo, error) {
	if _, err := exec.LookPath("rocm-smi"); err == nil {
		tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cmd := exec.CommandContext(tctx, "rocm-smi",
			"--showtemp", "--showuse", "--showmeminfo", "vram",
			"--showpower", "--showclocks", "--showproductname", "--showbus", "--json",
		)
		if out, err := cmd.Output(); err == nil {
			if gpus, pErr := ParseRocmSMIJSON(out); pErr == nil && len(gpus) > 0 {
				// Best-effort AMD per-GPU process VRAM lookup.
				pctx, pcancel := context.WithTimeout(ctx, 2500*time.Millisecond)
				if pout, perr := exec.CommandContext(pctx, "rocm-smi", "--showpids", "--showpidgpus", "--json").Output(); perr == nil && len(pout) > 0 {
					attachAMDPids(gpus, pout)
				}
				pcancel()
				return gpus, nil
			}
		}
	}
	return queryDRMGPUByVendor("0x1002", "AMD GPU")
}

// ParseRocmSMIJSON parses `rocm-smi ... --json` output into GPUInfo slices.
func ParseRocmSMIJSON(raw []byte) ([]GPUInfo, error) {
	var root map[string]map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(root))
	for k := range root {
		if strings.HasPrefix(strings.ToLower(k), "card") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []GPUInfo
	for i, k := range keys {
		card := root[k]
		name := firstStr(card, "Card series", "Card Series", "Card model", "Card Model")
		if name == "" {
			name = "AMD Radeon (" + k + ")"
		}
		totBytes := firstFloat(card, "VRAM Total Memory (B)")
		usedBytes := firstFloat(card, "VRAM Total Used Memory (B)")
		totMiB := int(totBytes / (1024 * 1024))
		usedMiB := int(usedBytes / (1024 * 1024))
		freeMiB := 0
		if totMiB > usedMiB {
			freeMiB = totMiB - usedMiB
		}
		g := GPUInfo{
			Index:       i,
			UUID:        "amd-" + k,
			Name:        name,
			UtilPct:     int(firstFloat(card, "GPU use (%)", "GPU Use (%)")),
			MemUsedMiB:  usedMiB,
			MemFreeMiB:  freeMiB,
			MemTotalMiB: totMiB,
			TempC:       int(firstFloat(card, "Temperature (Sensor edge) (C)", "Temperature (Sensor junction) (C)")),
			PowerW:      firstFloat(card, "Average Graphics Package Power (W)", "Current Socket Graphics Package Power (W)"),
			PowerLimitW: firstFloat(card, "Max Graphics Package Power (W)"),
			SMClockMHz:  parseClockMHz(firstStr(card, "sclk clock speed:", "sclk")),
			MemClockMHz: parseClockMHz(firstStr(card, "mclk clock speed:", "mclk")),
			PCIAddress:  firstStr(card, "PCI Bus"),
		}
		g.ModelLoaded = g.MemUsedMiB > 2048
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("rocm-smi returned no card entries")
	}
	return out, nil
}

// QueryIntelGPU attempts `intel_gpu_top -J` first, then falls back to Linux /sys/class/drm for Intel GPUs (vendor 0x8086).
func QueryIntelGPU(ctx context.Context) ([]GPUInfo, error) {
	if _, err := exec.LookPath("intel_gpu_top"); err == nil {
		// intel_gpu_top streams JSON continuously; run briefly with timeout to capture one sample.
		tctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(tctx, "intel_gpu_top", "-J", "-s", "250")
		out, _ := cmd.Output()
		if len(out) > 0 {
			if gpus, pErr := ParseIntelGPUTopJSON(out); pErr == nil && len(gpus) > 0 {
				// Enrich with DRM VRAM/name if present.
				if drm, dErr := queryDRMGPUByVendor("0x8086", "Intel GPU"); dErr == nil && len(drm) > 0 {
					for i := range gpus {
						if i < len(drm) {
							if gpus[i].MemTotalMiB == 0 {
								gpus[i].MemTotalMiB = drm[i].MemTotalMiB
								gpus[i].MemUsedMiB = drm[i].MemUsedMiB
								gpus[i].MemFreeMiB = drm[i].MemFreeMiB
							}
							if gpus[i].PCIAddress == "" {
								gpus[i].PCIAddress = drm[i].PCIAddress
							}
							if gpus[i].TempC == 0 {
								gpus[i].TempC = drm[i].TempC
							}
						}
					}
				}
				return gpus, nil
			}
		}
	}
	return queryDRMGPUByVendor("0x8086", "Intel GPU")
}

// ParseIntelGPUTopJSON parses one JSON object emitted by `intel_gpu_top -J`.
func ParseIntelGPUTopJSON(raw []byte) ([]GPUInfo, error) {
	s := strings.TrimSpace(string(raw))
	// intel_gpu_top -J may emit an unclosed JSON array `[ { ... }, { ... }` when interrupted by timeout.
	idx := strings.IndexByte(s, '{')
	if idx < 0 {
		return nil, fmt.Errorf("intel_gpu_top returned no JSON object")
	}
	depth := 0
	end := -1
	for i := idx; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
			}
		}
		if end > 0 {
			break
		}
	}
	if end <= idx {
		return nil, fmt.Errorf("incomplete intel_gpu_top JSON object")
	}
	var obj struct {
		Frequency struct {
			Actual float64 `json:"actual"`
		} `json:"frequency"`
		Power struct {
			GPU     float64 `json:"GPU"`
			Package float64 `json:"Package"`
		} `json:"power"`
		Engines map[string]struct {
			Busy float64 `json:"busy"`
		} `json:"engines"`
		Clients map[string]struct {
			Name   string `json:"name"`
			PID    string `json:"pid"`
			Memory struct {
				System struct {
					Total string `json:"total"`
				} `json:"system"`
				Local struct {
					Total string `json:"total"`
				} `json:"local"`
			} `json:"memory"`
		} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(s[idx:end]), &obj); err != nil {
		return nil, err
	}
	var maxBusy float64
	for _, e := range obj.Engines {
		if e.Busy > maxBusy {
			maxBusy = e.Busy
		}
	}
	pwr := obj.Power.GPU
	if pwr == 0 {
		pwr = obj.Power.Package
	}
	var procs []GPUProcess
	for _, c := range obj.Clients {
		pid := parseInt(c.PID)
		totB := parseFloat(c.Memory.Local.Total)
		if totB <= 0 {
			totB = parseFloat(c.Memory.System.Total)
		}
		usedMiB := int(totB / (1024 * 1024))
		if totB > 0 && usedMiB == 0 {
			usedMiB = 1
		}
		if pid > 0 || c.Name != "" {
			procs = append(procs, GPUProcess{PID: pid, Name: c.Name, UsedMiB: usedMiB})
		}
	}
	sortGPUProcesses(procs)
	g := GPUInfo{
		Index:      0,
		UUID:       "intel-gpu-0",
		Name:       "Intel GPU",
		UtilPct:    int(maxBusy + 0.5),
		PowerW:     pwr,
		SMClockMHz: int(obj.Frequency.Actual + 0.5),
		Processes:  procs,
	}
	return []GPUInfo{g}, nil
}

func attachAMDPids(gpus []GPUInfo, raw []byte) {
	var root struct {
		System map[string]string `json:"system"`
	}
	if json.Unmarshal(raw, &root) != nil || len(root.System) == 0 {
		return
	}
	for k, v := range root.System {
		if !strings.HasPrefix(k, "PID") {
			continue
		}
		pid := parseInt(strings.TrimPrefix(k, "PID"))
		fields := strings.Fields(v)
		if pid <= 0 || len(fields) < 3 {
			continue
		}
		name := fields[0]
		vramB := parseFloat(fields[2])
		usedMiB := int(vramB / (1024 * 1024))
		if vramB > 0 && usedMiB == 0 {
			usedMiB = 1
		}
		// Attach to GPU 0 when rocm-smi doesn't include explicit GPU mapping in the value.
		gpus[0].Processes = append(gpus[0].Processes, GPUProcess{PID: pid, Name: name, Type: "C", UsedMiB: usedMiB})
	}
	for i := range gpus {
		sortGPUProcesses(gpus[i].Processes)
	}
}

// queryDRMGPUByVendor reads basic AMD/Intel GPU stats from /sys/class/drm/card*/device.
func queryDRMGPUByVendor(wantVendor, fallbackName string) ([]GPUInfo, error) {
	cards, err := filepath.Glob("/sys/class/drm/card[0-9]*")
	if err != nil || len(cards) == 0 {
		return nil, fmt.Errorf("no DRM cards found")
	}
	sort.Strings(cards)
	var out []GPUInfo
	idx := 0
	for _, card := range cards {
		// Skip connector entries like card0-DP-1
		if strings.Contains(filepath.Base(card), "-") {
			continue
		}
		devDir := filepath.Join(card, "device")
		vendor := strings.ToLower(strings.TrimSpace(readSysFile(filepath.Join(devDir, "vendor"))))
		if vendor != strings.ToLower(wantVendor) {
			continue
		}
		name := fallbackName
		if uevent := readSysFile(filepath.Join(devDir, "uevent")); uevent != "" {
			for _, ln := range strings.Split(uevent, "\n") {
				if strings.HasPrefix(ln, "PCI_SLOT_NAME=") {
					name = fallbackName + " (" + filepath.Base(card) + ")"
				}
			}
		}
		pciAddr := ""
		if uevent := readSysFile(filepath.Join(devDir, "uevent")); uevent != "" {
			for _, ln := range strings.Split(uevent, "\n") {
				if strings.HasPrefix(ln, "PCI_SLOT_NAME=") {
					pciAddr = strings.TrimSpace(strings.TrimPrefix(ln, "PCI_SLOT_NAME="))
				}
			}
		}
		totBytes := parseFloat(readSysFile(filepath.Join(devDir, "mem_info_vram_total")))
		usedBytes := parseFloat(readSysFile(filepath.Join(devDir, "mem_info_vram_used")))
		totMiB := int(totBytes / (1024 * 1024))
		usedMiB := int(usedBytes / (1024 * 1024))
		freeMiB := 0
		if totMiB > usedMiB {
			freeMiB = totMiB - usedMiB
		}
		util := parseInt(readSysFile(filepath.Join(devDir, "gpu_busy_percent")))
		tempC := 0
		powerW := 0.0
		if hwmons, err := filepath.Glob(filepath.Join(devDir, "hwmon", "hwmon*")); err == nil && len(hwmons) > 0 {
			hw := hwmons[0]
			if tMilli := parseFloat(readSysFile(filepath.Join(hw, "temp1_input"))); tMilli > 0 {
				tempC = int(tMilli / 1000.0)
			}
			if pMicro := parseFloat(readSysFile(filepath.Join(hw, "power1_average"))); pMicro > 0 {
				powerW = pMicro / 1_000_000.0
			} else if pMicro := parseFloat(readSysFile(filepath.Join(hw, "power1_input"))); pMicro > 0 {
				powerW = pMicro / 1_000_000.0
			}
		}
		prefix := "drm"
		if wantVendor == "0x1002" {
			prefix = "amd"
		} else if wantVendor == "0x8086" {
			prefix = "intel"
		}
		g := GPUInfo{
			Index:       idx,
			UUID:        prefix + "-" + filepath.Base(card),
			Name:        name,
			UtilPct:     util,
			MemUsedMiB:  usedMiB,
			MemFreeMiB:  freeMiB,
			MemTotalMiB: totMiB,
			TempC:       tempC,
			PowerW:      powerW,
			PCIAddress:  pciAddr,
			ModelLoaded: usedMiB > 2048,
		}
		out = append(out, g)
		idx++
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no %s found", fallbackName)
	}
	return out, nil
}

func readSysFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "N/A" {
				return s
			}
		}
	}
	return ""
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case float64:
				return x
			case string:
				if f := parseFloat(strings.TrimSpace(x)); f > 0 {
					return f
				}
			}
		}
	}
	return 0
}

func parseClockMHz(s string) int {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "()")
	s = strings.TrimSuffix(strings.ToLower(s), "mhz")
	s = strings.TrimSpace(s)
	if i, err := strconv.Atoi(s); err == nil {
		return i
	}
	return int(parseFloat(s))
}
