package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/http"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/modbus"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/mqtt_sub"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

func TestSimulatorWithSouthboundAdapters(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addresses := testAddresses(t)
	cfg := settings{
		mqttAddr: addresses[0].String(), httpAddr: addresses[1].String(), modbusAddr: addresses[2].String(),
		interval: 100 * time.Millisecond,
	}
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("模拟器未及时退出")
		}
	})

	for _, addr := range addresses {
		testutil.WaitFor(t, 5*time.Second, func() bool {
			conn, err := net.DialTimeout("tcp", addr.String(), 100*time.Millisecond)
			if err != nil {
				return false
			}
			_ = conn.Close()
			return true
		}, "模拟器未开始监听: "+addr.String())
	}

	v := viper.New()
	v.SetConfigFile("../../../configs/examples/southbound-sim.yaml")
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	instances := v.Get("southbound.adapters").([]interface{})
	if len(instances) != 3 {
		t.Fatalf("适配器实例数 = %d", len(instances))
	}
	points := make(chan model.Point, 128)
	for _, instance := range instances {
		item := instance.(map[string]interface{})
		kind := item["type"].(string)
		config := item["config"].(map[string]interface{})
		config["name"], config["type"] = item["name"], kind
		switch kind {
		case "mqtt_sub":
			config["broker"] = "tcp://" + cfg.mqttAddr
		case "http":
			config["url"] = "http://" + cfg.httpAddr + simulator.TelemetryPath
		case "modbus":
			config["port"] = addresses[2].Port
		}
		adapter, ok := southbound.Create(kind)
		if !ok {
			t.Fatalf("适配器 %s 未注册", kind)
		}
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := adapter.Init(raw); err != nil {
			t.Fatalf("%s 初始化失败: %v", kind, err)
		}
		if err := adapter.Start(ctx, points); err != nil {
			t.Fatalf("%s 启动失败: %v", kind, err)
		}
		t.Cleanup(func() {
			if err := adapter.Stop(); err != nil {
				t.Error(err)
			}
		})
	}
	want := map[string]model.DataType{
		"mqtt_sensor_01/temperature": model.TypeFloat, "mqtt_sensor_01/humidity": model.TypeFloat,
		"mqtt_sensor_01/running":     model.TypeBool,
		"http_sensor_01/temperature": model.TypeFloat, "http_sensor_01/humidity": model.TypeFloat,
		"http_sensor_01/running": model.TypeBool,
		"chiller_1/supply_temp":  model.TypeFloat, "chiller_1/setpoint": model.TypeFloat,
		"chiller_1/pump_on": model.TypeBool,
		"meter_1/voltage":   model.TypeFloat, "meter_1/current": model.TypeFloat,
	}
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	for len(want) > 0 {
		select {
		case point := <-points:
			key := point.DeviceID + "/" + point.Key
			if typ, ok := want[key]; ok {
				if point.Type != typ || point.Value == nil {
					t.Errorf("%s: 收到 %v (%s), 期望 %s", key, point.Value, point.Type, typ)
				}
				delete(want, key)
			}
		case <-timer.C:
			t.Fatalf("未收到点位: %v", want)
		}
	}
}

func testAddresses(t *testing.T) [3]*net.TCPAddr {
	t.Helper()
	var result [3]*net.TCPAddr
	for i := range result {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		result[i] = ln.Addr().(*net.TCPAddr)
	}
	return result
}
