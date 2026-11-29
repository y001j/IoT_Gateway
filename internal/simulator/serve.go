package simulator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"syscall"
	"time"
)

// Preset 是页面和命令行共享的本地联调端点。
type Preset struct {
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Adapter  string `json:"adapter"`
	Type     string `json:"-"`
}

var (
	MQTT   = Preset{"mqtt", "127.0.0.1:1884", "sim_mqtt", "mqtt_sub"}
	HTTP   = Preset{"http", "127.0.0.1:18090", "sim_http", "http"}
	Modbus = Preset{"modbus", "127.0.0.1:1503", "modbus_demo", "modbus"}
)

func Presets() []Preset { return []Preset{Modbus, MQTT, HTTP} }

func FindPreset(protocol string) (Preset, bool) {
	for _, p := range Presets() {
		if p.Protocol == protocol {
			return p, true
		}
	}
	return Preset{}, false
}

// Serve 启动一个协议，地址已经绑定且可接受连接后调用 ready。
func Serve(ctx context.Context, protocol, addr string, interval time.Duration, ready func()) error {
	switch protocol {
	case MQTT.Protocol:
		if interval <= 0 {
			return errors.New("MQTT 发布周期必须大于 0")
		}
		return simulatorListenError(addr, serveMQTT(ctx, addr, interval, ready))
	case HTTP.Protocol, Modbus.Protocol:
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return simulatorListenError(addr, err)
		}
		if protocol == HTTP.Protocol {
			return serveHTTP(ctx, listener, ready)
		}
		log.Printf("Modbus TCP %s（从站 1 冷水机组、从站 2 电表）", listener.Addr())
		ready()
		return ServeModbusTCP(ctx, listener)
	default:
		return fmt.Errorf("未知模拟协议 %q", protocol)
	}
}

func simulatorListenError(addr string, err error) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("监听地址 %s 已被占用: %w", addr, err)
	}
	return err
}
