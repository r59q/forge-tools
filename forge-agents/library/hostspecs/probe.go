// Package hostspecs inspects hardware resources available to the current host
// or container (CPU cores, RAM and GPU availability) using standard Linux
// procfs, sysfs and cgroup files without external dependencies.
package hostspecs

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Specs describes hardware resources observed on a host or container.
type Specs struct {
	CPUCores          int32
	RAMBytes          int64
	RAMAvailableBytes int64
	GPUAvailable      bool
	GPUName           string
}

const (
	maxInspectBytes = 64 << 10
	maxGPUNameLen   = 120
)

// Probe reads hardware specifications for the current host or container.
func Probe() Specs {
	return ProbeFrom("/", runtime.NumCPU())
}

// ProbeFrom reads hardware specifications rooted at root with hostCPU logical CPUs.
func ProbeFrom(root string, hostCPU int) Specs {
	cores := probeCPUCores(root, hostCPU)
	total, avail := probeMemory(root)
	gpu, gpuName := probeGPU(root)
	return Specs{
		CPUCores:          cores,
		RAMBytes:          total,
		RAMAvailableBytes: avail,
		GPUAvailable:      gpu,
		GPUName:           gpuName,
	}
}

func probeCPUCores(root string, hostCPU int) int32 {
	if hostCPU < 1 {
		hostCPU = 1
	}
	if limit, ok := readCgroupV2CPULimit(root); ok {
		return clampInt32(min(limit, hostCPU))
	}
	if limit, ok := readCgroupV1CPULimit(root); ok {
		return clampInt32(min(limit, hostCPU))
	}
	return clampInt32(hostCPU)
}

func readCgroupV2CPULimit(root string) (int, bool) {
	raw := readSmallFile(root, "sys/fs/cgroup/cpu.max")
	fields := strings.Fields(raw)
	if len(fields) < 2 || fields[0] == "max" {
		return 0, false
	}
	quota, err1 := strconv.ParseInt(fields[0], 10, 64)
	period, err2 := strconv.ParseInt(fields[1], 10, 64)
	if err1 != nil || err2 != nil || quota <= 0 || period <= 0 {
		return 0, false
	}
	return max(1, int((quota+period-1)/period)), true
}

func readCgroupV1CPULimit(root string) (int, bool) {
	quota, err1 := strconv.ParseInt(strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/cpu/cpu.cfs_quota_us")), 10, 64)
	period, err2 := strconv.ParseInt(strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/cpu/cpu.cfs_period_us")), 10, 64)
	if err1 != nil || err2 != nil || quota <= 0 || period <= 0 {
		return 0, false
	}
	return max(1, int((quota+period-1)/period)), true
}

func probeMemory(root string) (int64, int64) {
	total, avail := readProcMeminfo(root)
	if limit, current, ok := readCgroupMemory(root); ok && limit > 0 && (total == 0 || limit < total) {
		total = limit
		cgroupAvail := max(int64(0), limit-current)
		if avail == 0 || cgroupAvail < avail {
			avail = cgroupAvail
		}
	}
	if avail > total && total > 0 {
		avail = total
	}
	return total, avail
}

func readProcMeminfo(root string) (int64, int64) {
	raw := readSmallFile(root, "proc/meminfo")
	if raw == "" {
		return 0, 0
	}
	var total, avail, free, buffers, cached int64
	for line := range strings.SplitSeq(raw, "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || kb < 0 {
			continue
		}
		bytes := kb * 1024
		switch key {
		case "MemTotal":
			total = bytes
		case "MemAvailable":
			avail = bytes
		case "MemFree":
			free = bytes
		case "Buffers":
			buffers = bytes
		case "Cached":
			cached = bytes
		}
	}
	if avail == 0 && (free > 0 || buffers > 0 || cached > 0) {
		avail = free + buffers + cached
	}
	return total, avail
}

func readCgroupMemory(root string) (int64, int64, bool) {
	if maxRaw := strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/memory.max")); maxRaw != "" && maxRaw != "max" {
		limit, err := strconv.ParseInt(maxRaw, 10, 64)
		if err == nil && limit > 0 {
			current, _ := strconv.ParseInt(strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/memory.current")), 10, 64)
			return limit, max(int64(0), current), true
		}
	}
	limitRaw := strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/memory/memory.limit_in_bytes"))
	limit, err := strconv.ParseInt(limitRaw, 10, 64)
	// Cgroup v1 reports ~2^63 when unlimited; ignore values above 1 PiB.
	if err == nil && limit > 0 && limit < (1<<50) {
		current, _ := strconv.ParseInt(strings.TrimSpace(readSmallFile(root, "sys/fs/cgroup/memory/memory.usage_in_bytes")), 10, 64)
		return limit, max(int64(0), current), true
	}
	return 0, 0, false
}

func probeGPU(root string) (bool, string) {
	if pathExists(root, "dev/nvidia0") || pathExists(root, "dev/nvidiactl") {
		if name := readNvidiaModel(root); name != "" {
			return true, name
		}
		return true, "NVIDIA GPU"
	}
	if pathExists(root, "dev/kfd") {
		return true, "AMD ROCm GPU"
	}
	return probeDRMGPU(root)
}

func readNvidiaModel(root string) string {
	dir := filepath.Join(root, "proc/driver/nvidia/gpus")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		info := readSmallFile(root, filepath.Join("proc/driver/nvidia/gpus", entry.Name(), "information"))
		for line := range strings.SplitSeq(info, "\n") {
			if rest, ok := strings.CutPrefix(line, "Model:"); ok {
				return sanitizeGPUName(rest)
			}
		}
	}
	return ""
}

func probeDRMGPU(root string) (bool, string) {
	entries, err := os.ReadDir(filepath.Join(root, "dev/dri"))
	if err != nil {
		return false, ""
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "renderD") {
			continue
		}
		vendor := strings.ToLower(strings.TrimSpace(readSmallFile(root, filepath.Join("sys/class/drm", entry.Name(), "device/vendor"))))
		switch vendor {
		case "0x10de":
			return true, "NVIDIA GPU"
		case "0x1002":
			return true, "AMD GPU"
		case "0x8086":
			return true, "Intel GPU"
		}
	}
	return false, ""
}

func sanitizeGPUName(raw string) string {
	clean := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, raw)), " ")
	if len(clean) > maxGPUNameLen {
		return strings.TrimSpace(clean[:maxGPUNameLen])
	}
	return clean
}

func pathExists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, rel))
	return err == nil
}

func readSmallFile(root, rel string) string {
	data, err := os.ReadFile(filepath.Join(root, rel)) //nolint:gosec // fixed host probe paths rooted at root.
	if err != nil {
		return ""
	}
	if len(data) > maxInspectBytes {
		data = data[:maxInspectBytes]
	}
	return string(data)
}

func clampInt32(n int) int32 {
	if n < 1 {
		return 1
	}
	if n > 4096 {
		return 4096
	}
	return int32(n)
}
