package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
	"github.com/y001j/IoT_Gateway/v3/internal/southbound/modbus"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

// config.yaml 中的 modbus_demo 实例连接模拟器后能采集和写入
func TestRepoModbusDemoWithSimulator(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- simulator.ServeModbusTCP(ctx, ln) }()
	defer func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	}()

	v := viper.New()
	v.SetConfigFile("../../../config.yaml")
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]interface{}
	for _, item := range v.Get("southbound.adapters").([]interface{}) {
		m := item.(map[string]interface{})
		if m["name"] == "modbus_demo" {
			cfg, _ = m["config"].(map[string]interface{})
		}
	}
	if cfg == nil {
		t.Skip("config.yaml 中没有 modbus_demo 实例")
	}
	cfg["port"] = ln.Addr().(*net.TCPAddr).Port
	raw, _ := json.Marshal(cfg)

	a := modbus.NewAdapter().(*modbus.ModbusAdapter)
	if err := a.Init(raw); err != nil {
		t.Fatalf("modbus_demo 配置无效: %v", err)
	}
	ch := make(chan model.Point, 1000)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	defer a.Stop()

	got := map[string]interface{}{}
	collect := func(d time.Duration, done func() bool) {
		timeout := time.After(d)
		for !done() {
			select {
			case p := <-ch:
				got[p.DeviceID+"/"+p.Key] = p.Value
			case <-timeout:
				t.Fatalf("没有采集到预期的数据: %v", got)
			}
		}
	}
	keys := []string{"chiller_1/supply_temp", "chiller_1/setpoint", "chiller_1/frequency", "chiller_1/running",
		"chiller_1/model", "chiller_1/pump_on", "meter_1/voltage", "meter_1/energy"}
	collect(3*time.Second, func() bool {
		for _, k := range keys {
			if got[k] == nil {
				return false
			}
		}
		return true
	})
	if got["chiller_1/model"] != "CH-2000" || got["chiller_1/setpoint"] != 12.0 || got["chiller_1/running"] != true {
		t.Fatalf("读数错误: %v", got)
	}
	if v := got["meter_1/voltage"].(float64); v < 210 || v > 230 {
		t.Fatalf("电压 = %v", v)
	}
	if v := got["chiller_1/supply_temp"].(float64); v < 65 || v > 95 {
		t.Fatalf("出水温度 = %v", v)
	}

	if len(a.WritablePoints()) != 4 {
		t.Fatalf("可写数据点: %+v", a.WritablePoints())
	}
	// 先写水泵线圈，再写保持寄存器，让随后的寄存器刷新读到更新后的运行状态位。
	writes := []struct {
		key   string
		value interface{}
	}{
		{"pump_on", false},
		{"setpoint", 15.5},
		{"remote_mode", true},
		{"frequency", 38.5},
	}
	for _, write := range writes {
		if err := a.WritePoint(ctx, "chiller_1", write.key, write.value); err != nil {
			t.Fatalf("写入 %s: %v", write.key, err)
		}
	}
	// 写入后适配器立即重新采集，不用等 2s 的采集周期
	collect(time.Second, func() bool {
		return got["chiller_1/setpoint"] == 15.5 && got["chiller_1/pump_on"] == false &&
			got["chiller_1/remote_mode"] == true && got["chiller_1/frequency"] == 38.5 && got["chiller_1/running"] == false
	})
	if err := a.WritePoint(ctx, "chiller_1", "setpoint", 40); err == nil {
		t.Fatalf("超出 max 的写入应被拒绝")
	}
}
