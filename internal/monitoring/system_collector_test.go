package monitoring

import (
	"testing"

	"github.com/shirou/gopsutil/v3/net"
)

// 网络流量不含回环接口（以前汇总全部接口，网关内部 NATS 通信的回环流量占了累计接收量的大部分）
func TestSumNetworkCountersExcludesLoopback(t *testing.T) {
	stats := []net.IOCountersStat{
		{Name: "lo0", BytesRecv: 1000, BytesSent: 1000, PacketsRecv: 10, PacketsSent: 10},
		{Name: "lo", BytesRecv: 500, BytesSent: 500},
		{Name: "en0", BytesRecv: 200, BytesSent: 50, PacketsRecv: 2, PacketsSent: 1},
		{Name: "eth1", BytesRecv: 30, BytesSent: 20, PacketsRecv: 3, PacketsSent: 2},
		{Name: "Loopback Pseudo-Interface 1", BytesRecv: 999},
		{Name: "vlo9", BytesRecv: 7}, // 不是回环（名称只是包含 lo）
	}
	total := sumNetworkCounters(stats, map[string]bool{})
	if total.BytesRecv != 237 || total.BytesSent != 70 || total.PacketsRecv != 5 || total.PacketsSent != 3 {
		t.Fatalf("应只汇总非回环接口: %+v", total)
	}
	// 按接口标志识别的回环接口也排除
	if got := sumNetworkCounters(stats, map[string]bool{"eth1": true}); got.BytesRecv != 207 {
		t.Fatalf("按标志识别的回环接口应排除: %+v", got)
	}
	for name, want := range map[string]bool{"lo": true, "lo0": true, "lo10": true, "local0": false, "loopback0": true, "en0": false} {
		if got := isLoopbackInterface(name, nil); got != want {
			t.Errorf("isLoopbackInterface(%q) = %v", name, got)
		}
	}
}
