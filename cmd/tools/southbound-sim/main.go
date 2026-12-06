// southbound-sim 在一个进程中运行 MQTT、HTTP 和 Modbus TCP 南向数据源。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
)

type settings struct {
	mqttAddr   string
	httpAddr   string
	modbusAddr string
	interval   time.Duration
}

func main() {
	var cfg settings
	flag.StringVar(&cfg.mqttAddr, "mqtt-addr", simulator.MQTT.Address, "MQTT Broker 监听地址，空字符串禁用")
	flag.StringVar(&cfg.httpAddr, "http-addr", simulator.HTTP.Address, "HTTP 监听地址，空字符串禁用")
	flag.StringVar(&cfg.modbusAddr, "modbus-addr", simulator.Modbus.Address, "Modbus TCP 监听地址，空字符串禁用")
	flag.DurationVar(&cfg.interval, "interval", time.Second, "MQTT 发布周期，HTTP 采样周期由网关配置")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, cfg)
	stop()
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg settings) error {
	if cfg.mqttAddr != "" && cfg.interval <= 0 {
		return errors.New("MQTT 发布周期必须大于 0")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	started := 0
	results := make(chan error, 3)
	for _, p := range []struct {
		preset simulator.Preset
		addr   string
	}{{simulator.MQTT, cfg.mqttAddr}, {simulator.HTTP, cfg.httpAddr}, {simulator.Modbus, cfg.modbusAddr}} {
		if p.addr == "" {
			continue
		}
		started++
		go func() {
			err := simulator.Serve(ctx, p.preset.Protocol, p.addr, cfg.interval, func() {})
			if err != nil {
				err = fmt.Errorf("%s 模拟器: %w", p.preset.Protocol, err)
			}
			results <- err
		}()
	}
	if started == 0 {
		return errors.New("请至少启用一种协议")
	}
	var result error
	for range started {
		err := <-results
		if err != nil {
			result = errors.Join(result, err)
		}
		cancel()
	}
	return result
}
