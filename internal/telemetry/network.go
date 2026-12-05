package telemetry

import (
	"net"
	"slices"
	"strings"
)

const maxLocalIPs = 8

// 容器、网桥、隧道等虚拟网卡的地址对定位设备没有帮助
var virtualPrefixes = []string{"docker", "veth", "br-", "virbr", "cni", "flannel", "cali", "utun", "tun", "awdl", "llw", "bridge", "vmnet"}

// LocalIPs 本机物理网卡上的地址（内网地址）。公网地址由接收端从连接上读取
func LocalIPs() []string {
	ips := []string{}
	interfaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || virtualInterface(i.Name) {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
				ips = append(ips, n.IP.String())
			}
		}
	}
	// IPv4 排在前面，超出数量时优先保留
	slices.SortStableFunc(ips, func(a, b string) int {
		return strings.Count(a, ":") - strings.Count(b, ":")
	})
	return ips[:min(len(ips), maxLocalIPs)]
}

func virtualInterface(name string) bool {
	return slices.ContainsFunc(virtualPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}
