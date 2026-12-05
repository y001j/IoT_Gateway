package telemetry

import (
	"net"
	"testing"
)

func TestLocalIPs(t *testing.T) {
	ips := LocalIPs()
	if len(ips) > maxLocalIPs {
		t.Fatal(ips)
	}
	for _, s := range ips {
		if ip := net.ParseIP(s); ip == nil || !ip.IsGlobalUnicast() {
			t.Errorf("不应上报 %q", s)
		}
	}
	if !virtualInterface("docker0") || !virtualInterface("utun3") || virtualInterface("eth0") || virtualInterface("wlan0") {
		t.Error("虚拟网卡判断错误")
	}
}
