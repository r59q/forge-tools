package hostspecs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/hostspecs"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbeFromHostAndNvidiaGPU(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "proc/meminfo", "MemTotal:       65536000 kB\nMemFree:        10000000 kB\nMemAvailable:   40960000 kB\n")
	writeFile(t, root, "sys/fs/cgroup/cpu.max", "max 100000\n")
	writeFile(t, root, "sys/fs/cgroup/memory.max", "max\n")
	writeFile(t, root, "dev/nvidia0", "")
	writeFile(t, root, "proc/driver/nvidia/gpus/0000:01:00.0/information", "Model: \t NVIDIA GeForce RTX 4090 \nIRQ: 42\n")

	got := hostspecs.ProbeFrom(root, 32)
	if got.CPUCores != 32 || got.RAMBytes != 65536000*1024 || got.RAMAvailableBytes != 40960000*1024 ||
		!got.GPUAvailable || got.GPUName != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("unexpected specs: %+v", got)
	}
}

func TestProbeFromCgroupV2LimitsAndNoGPU(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "proc/meminfo", "MemTotal:       65536000 kB\nMemAvailable:   50000000 kB\n")
	writeFile(t, root, "sys/fs/cgroup/cpu.max", "400000 100000\n")
	writeFile(t, root, "sys/fs/cgroup/memory.max", "8589934592\n")
	writeFile(t, root, "sys/fs/cgroup/memory.current", "2147483648\n")
	// Virtual DRM adapter (virtio) must not be misreported as a GPU.
	writeFile(t, root, "dev/dri/renderD128", "")
	writeFile(t, root, "sys/class/drm/renderD128/device/vendor", "0x1af4\n")

	got := hostspecs.ProbeFrom(root, 32)
	if got.CPUCores != 4 || got.RAMBytes != 8589934592 || got.RAMAvailableBytes != 6442450944 ||
		got.GPUAvailable || got.GPUName != "" {
		t.Fatalf("unexpected cgroup v2 specs: %+v", got)
	}
}

func TestProbeFromDRMAMDGPU(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "proc/meminfo", "MemTotal:       16384000 kB\nMemFree:        4096000 kB\nBuffers:        1024000 kB\nCached:         2048000 kB\n")
	writeFile(t, root, "dev/dri/renderD128", "")
	writeFile(t, root, "sys/class/drm/renderD128/device/vendor", "0x1002\n")

	got := hostspecs.ProbeFrom(root, 8)
	if got.CPUCores != 8 || got.RAMBytes != 16384000*1024 || got.RAMAvailableBytes != (4096000+1024000+2048000)*1024 ||
		!got.GPUAvailable || got.GPUName != "AMD GPU" {
		t.Fatalf("unexpected AMD DRM specs: %+v", got)
	}
}
