package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats-server/v2/server"
)

const topicPrefix = "sim/mqtt_sensor_01/"

func serveMQTT(ctx context.Context, addr string, interval time.Duration, ready func()) error {
	broker, url, stop, err := startBroker(addr)
	if err != nil {
		return err
	}
	defer stop()

	client := mqtt.NewClient(mqtt.NewClientOptions().
		AddBroker(url).
		SetClientID("southbound-sim").
		SetConnectTimeout(3 * time.Second).
		SetAutoReconnect(false))
	token := client.Connect()
	if !token.WaitTimeout(5 * time.Second) {
		return errors.New("连接本地 Broker 超时")
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("连接本地 Broker: %w", err)
	}
	defer client.Disconnect(250)

	start := time.Now()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	log.Printf("MQTT %s（主题 %s#）", url, topicPrefix)
	if err := publishTelemetry(client, sample(start, start)); err != nil {
		return err
	}
	ready()
	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if err := publishTelemetry(client, sample(time.Now(), start)); err != nil {
			return err
		}
		if !broker.Running() {
			return errors.New("本地 Broker 已退出")
		}
	}
}

func publishTelemetry(client mqtt.Client, data telemetry) error {
	for _, reading := range []struct {
		key   string
		value any
	}{
		{"temperature", data.Temperature},
		{"humidity", data.Humidity},
		{"running", data.Running},
	} {
		payload, err := json.Marshal(struct {
			Value     any       `json:"value"`
			Timestamp time.Time `json:"timestamp"`
		}{reading.value, data.Timestamp})
		if err != nil {
			return err
		}
		token := client.Publish(topicPrefix+reading.key, 1, true, payload)
		if !token.WaitTimeout(3 * time.Second) {
			return fmt.Errorf("发布 %s 超时", reading.key)
		}
		if err := token.Error(); err != nil {
			return fmt.Errorf("发布 %s: %w", reading.key, err)
		}
	}
	return nil
}

// startBroker 使用独立的 NATS 内嵌 MQTT 入口作为本地测试 Broker。
func startBroker(addr string) (*server.Server, string, func(), error) {
	// NATS 在 MQTT 绑定失败时可能终止进程，先检查地址。
	probe, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", nil, err
	}
	local := probe.Addr().(*net.TCPAddr)
	_ = probe.Close()

	state, err := os.MkdirTemp("", "southbound-sim-mqtt-")
	if err != nil {
		return nil, "", nil, err
	}
	removeState := func() {
		if err := os.RemoveAll(state); err != nil {
			log.Printf("清理 MQTT 临时目录失败: %v", err)
		}
	}
	opts := &server.Options{
		ServerName: "southbound-sim",
		Host:       "127.0.0.1", Port: -1, NoSigs: true, NoLog: true,
		JetStream: true, StoreDir: state,
		JetStreamMaxMemory: 64 << 20, JetStreamMaxStore: 64 << 20,
	}
	opts.MQTT.Host, opts.MQTT.Port = local.IP.String(), local.Port
	broker, err := server.NewServer(opts)
	if err != nil {
		removeState()
		return nil, "", nil, err
	}
	stop := func() {
		broker.Shutdown()
		broker.WaitForShutdown()
		removeState()
	}
	go broker.Start()
	if !broker.ReadyForConnections(5 * time.Second) {
		stop()
		return nil, "", nil, errors.New("MQTT Broker 启动超时")
	}
	host := local.IP.String()
	if local.IP.IsUnspecified() {
		host = "127.0.0.1"
		if local.IP.To4() == nil {
			host = "::1"
		}
	}
	url := "tcp://" + net.JoinHostPort(host, strconv.Itoa(local.Port))
	return broker, url, stop, nil
}
