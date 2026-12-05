package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/mem"
)

// Hardware 硬件和系统信息。不包含主机名、IP、MAC 或序列号原文
type Hardware struct {
	// Fingerprint 硬件固有标识的哈希，同一块硬件重装系统后不变
	Fingerprint       string `json:"fingerprint"`
	FingerprintSource string `json:"fingerprint_source"`
	Arch              string `json:"arch"`
	OS                string `json:"os"`
	Platform          string `json:"platform"`
	Kernel            string `json:"kernel"`
	CPUModel          string `json:"cpu_model"`
	CPUCores          int    `json:"cpu_cores"`
	MemoryMB          uint64 `json:"memory_mb"`
	DiskGB            uint64 `json:"disk_gb"` // 数据目录所在磁盘
	Board             string `json:"board"`
}

// 厂商未烧录时常见的占位值
var placeholderRe = regexp.MustCompile(`(?i)^([0f\-: ]*|none|unknown|default string|to be filled by o\.e\.m\.|0123456789abcdef|03000200-0400-0500-0006-000700080009)$`)

// probe 读取硬件标识。root 是文件系统根目录，测试时替换
type probe struct{ root string }

func (p probe) read(path string) string {
	data, err := os.ReadFile(filepath.Join(p.root, path)) // #nosec G304 -- 固定的系统信息路径
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(data), "\x00"))
}

func (p probe) glob(pattern string) []string {
	matches, _ := filepath.Glob(filepath.Join(p.root, pattern))
	sort.Strings(matches)
	for i := range matches {
		matches[i], _ = filepath.Rel(p.root, matches[i])
	}
	return matches
}

// hardwareID 按稳定性从高到低返回硬件标识和来源
func (p probe) hardwareID() (value, source string) {
	candidates := []struct {
		source string
		get    func() string
	}{
		{"soc_serial", func() string { return p.read("proc/device-tree/serial-number") }}, // ARM 芯片序列号（RK3588 等）
		{"dmi_uuid", func() string { return p.read("sys/class/dmi/id/product_uuid") }},    // x86 主板，通常需要 root
		{"emmc_cid", p.emmcCID},
		{"platform_uuid", p.platformUUID},
		{"mac", p.physicalMAC},
		{"machine_id", func() string { return p.read("etc/machine-id") }}, // 重装系统会变
	}
	for _, c := range candidates {
		if v := strings.ToLower(c.get()); !placeholderRe.MatchString(v) {
			return v, c.source
		}
	}
	return "", "none"
}

// emmcCID 板载 eMMC 的编号（跳过可插拔的 SD 卡）
func (p probe) emmcCID() string {
	for _, dev := range p.glob("sys/block/mmcblk*/device") {
		if p.read(filepath.Join(dev, "type")) == "MMC" {
			if cid := p.read(filepath.Join(dev, "cid")); cid != "" {
				return cid
			}
		}
	}
	return ""
}

func (p probe) platformUUID() string {
	if p.root != "/" || runtime.GOOS != "darwin" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	m := regexp.MustCompile(`"IOPlatformUUID" = "([^"]+)"`).FindSubmatch(out)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// physicalMAC 取第一块物理网卡的出厂 MAC，忽略虚拟网卡和软件改写的地址
func (p probe) physicalMAC() string {
	// Linux：有 device 链接的是物理网卡
	for _, dev := range p.glob("sys/class/net/*/device") {
		if mac := p.read(filepath.Join(filepath.Dir(dev), "address")); universalMAC(mac) {
			return mac
		}
	}
	if p.root != "/" || runtime.GOOS == "linux" {
		return ""
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	sort.Slice(interfaces, func(i, j int) bool { return interfaces[i].Name < interfaces[j].Name })
	for _, i := range interfaces {
		if i.Flags&net.FlagLoopback == 0 && universalMAC(i.HardwareAddr.String()) {
			return i.HardwareAddr.String()
		}
	}
	return ""
}

func universalMAC(s string) bool {
	mac, err := net.ParseMAC(s)
	// 第一个字节的次低位为 1 表示本地管理地址（虚拟网卡、随机 MAC）
	return err == nil && len(mac) == 6 && mac[0]&0x02 == 0 && !placeholderRe.MatchString(s)
}

// fingerprint 对硬件标识做哈希，原文不离开本机。
// 注意：MAC 等取值范围小，哈希可被穷举还原，只能视为假名化而非匿名化。
func fingerprint(value, source string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("iot-gateway/hardware/v1\x00" + source + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func (p probe) board() string {
	if model := p.read("proc/device-tree/model"); model != "" {
		return model
	}
	vendor, product := p.read("sys/class/dmi/id/sys_vendor"), p.read("sys/class/dmi/id/product_name")
	return strings.TrimSpace(vendor + " " + product)
}

// CollectHardware 收集本机硬件信息，取不到的项留空
func CollectHardware(dataDir string) Hardware {
	p := probe{root: "/"}
	value, source := p.hardwareID()
	h := Hardware{
		Fingerprint: fingerprint(value, source), FingerprintSource: source,
		Arch: runtime.GOARCH, OS: runtime.GOOS, CPUCores: runtime.NumCPU(), Board: p.board(),
	}
	if info, err := cpu.Info(); err == nil && len(info) > 0 {
		h.CPUModel = info[0].ModelName
	}
	if m, err := mem.VirtualMemory(); err == nil {
		h.MemoryMB = m.Total >> 20
	}
	if d, err := disk.Usage(dataDir); err == nil {
		h.DiskGB = d.Total >> 30
	}
	if platform, _, version, err := host.PlatformInformation(); err == nil {
		h.Platform = strings.TrimSpace(platform + " " + version)
	}
	if kernel, err := host.KernelVersion(); err == nil {
		h.Kernel = kernel
	}
	return h
}
