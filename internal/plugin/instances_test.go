package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/internal/model"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/console"
	"github.com/y001j/IoT_Gateway/internal/southbound"
)

// startFailAdapter 初始化成功、启动失败
type startFailAdapter struct{}

func (startFailAdapter) Name() string                                    { return "start_fail" }
func (startFailAdapter) Init(json.RawMessage) error                      { return nil }
func (startFailAdapter) Start(context.Context, chan<- model.Point) error { return errors.New("boom") }
func (startFailAdapter) Stop() error                                     { return nil }

func mockAdapterCfg(name string) map[string]interface{} {
	return map[string]interface{}{"name": name, "type": "test_source",
		"config": map[string]interface{}{"name": name, "type": "test_source", "interval": "50ms",
			"data_points": []interface{}{map[string]interface{}{"device_id": "d", "key": "k", "value": 1.5}}}}
}

// 健康检查按配置的实例统计：没有被配置使用的插件类型不算"未运行"，
// 而初始化失败、启动失败、被停止的实例算作未运行
func TestInstanceStatuses(t *testing.T) {
	southbound.Register("start_fail", func() southbound.Adapter { return startFailAdapter{} })
	t.Cleanup(func() { delete(southbound.Registry, "start_fail") })

	v := viper.New()
	disabled := mockAdapterCfg("mock_off")
	disabled["enabled"] = false
	v.Set("southbound.adapters", []interface{}{
		mockAdapterCfg("mock_a"),
		mockAdapterCfg("mock_b"),
		disabled,
		map[string]interface{}{"name": "unknown_type", "type": "no_such_adapter"},
		map[string]interface{}{"name": "fails_on_start", "type": "start_fail"},
	})
	v.Set("northbound.sinks", []interface{}{
		map[string]interface{}{"name": "console1", "type": "console", "params": map[string]interface{}{}},
		map[string]interface{}{"name": "mqtt_off", "type": "mqtt", "enabled": false},
	})
	dir := t.TempDir()
	ext := map[string]interface{}{"name": "ext-sidecar", "version": "2.0.0", "type": "adapter", "mode": "isp-sidecar", "entry": "sidecar/bin"}
	data, _ := json.Marshal(ext)
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, nil, v)
	if err := m.Init(nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background())

	// 格式错误、缺少名称、重名的条目不计入（Init 会拒绝格式错误的配置，这里启动后再加入）
	adapters, _ := v.Get("southbound.adapters").([]interface{})
	v.Set("southbound.adapters", append(adapters, "格式错误的条目",
		map[string]interface{}{"type": "test_source"}, mockAdapterCfg("mock_a")))

	got := map[string]InstanceStatus{}
	for _, s := range m.InstanceStatuses() {
		got[s.Name] = s
	}
	b := "builtin"
	want := map[string]InstanceStatus{
		"mock_a":         {Name: "mock_a", Type: "test_source", Kind: "adapter", Mode: b, Enabled: true, Running: true},
		"mock_b":         {Name: "mock_b", Type: "test_source", Kind: "adapter", Mode: b, Enabled: true, Running: true},
		"mock_off":       {Name: "mock_off", Type: "test_source", Kind: "adapter", Mode: b},
		"unknown_type":   {Name: "unknown_type", Type: "no_such_adapter", Kind: "adapter", Mode: b, Enabled: true},
		"fails_on_start": {Name: "fails_on_start", Type: "start_fail", Kind: "adapter", Mode: b, Enabled: true},
		"console1":       {Name: "console1", Type: "console", Kind: "sink", Mode: b, Enabled: true, Running: true},
		"mqtt_off":       {Name: "mqtt_off", Type: "mqtt", Kind: "sink", Mode: b},
		"ext-sidecar":    {Name: "ext-sidecar", Type: "sidecar/bin", Kind: "adapter", Mode: "isp-sidecar", Version: "2.0.0", External: true},
	}
	if len(got) != len(want) {
		t.Fatalf("实例列表 = %+v", got)
	}
	for name, w := range want {
		g := got[name]
		// 只有运行中的实例有启动时间
		if (g.StartedAt != nil) != w.Running {
			t.Errorf("%s 启动时间 = %v, running = %v", name, g.StartedAt, w.Running)
		}
		g.StartedAt = nil
		if g != w {
			t.Errorf("%s = %+v, want %+v", name, g, w)
		}
		got[name] = g
	}
	// 只有启用或运行中的实例计入健康状态
	for name, counted := range map[string]bool{"mock_a": true, "fails_on_start": true, "mock_off": false, "ext-sidecar": false} {
		if got[name].Counted() != counted {
			t.Errorf("%s Counted = %v", name, !counted)
		}
	}

	// 实例配置是副本，修改不影响原配置
	cfg, ok := m.InstanceConfig("mock_a")
	if !ok || cfg["type"] != "test_source" {
		t.Fatalf("InstanceConfig = %v %v", cfg, ok)
	}
	cfg["config"].(map[string]interface{})["interval"] = "1h"
	if again, _ := m.InstanceConfig("mock_a"); again["config"].(map[string]interface{})["interval"] != "50ms" {
		t.Fatal("InstanceConfig 应返回副本")
	}
	if _, ok := m.InstanceConfig("ext-sidecar"); ok {
		t.Fatal("不在配置中的插件没有实例配置")
	}

	// 停止的实例显示为未运行
	if err := m.StopPlugin("mock_b"); err != nil {
		t.Fatal(err)
	}
	for _, s := range m.InstanceStatuses() {
		if s.Name == "mock_b" && s.Running {
			t.Fatal("停止后应为未运行")
		}
	}

	// 不在配置中但正在运行的实例（例如外部插件）也会列出
	m.mu.Lock()
	m.adapters["ext"] = startFailAdapter{}
	m.mu.Unlock()
	found := false
	for _, s := range m.InstanceStatuses() {
		if s.Name == "ext" {
			found = s.Running && s.Kind == "adapter" && s.Counted()
		}
	}
	if !found {
		t.Fatal("应列出不在配置中的运行实例")
	}
	m.mu.Lock()
	delete(m.adapters, "ext")
	m.mu.Unlock()
}

// Stop 关闭文件监听器后，后台扫描协程应退出（以前在已关闭的通道上空转）
func TestLoopExitsWhenWatcherClosed(t *testing.T) {
	m := NewManager(t.TempDir(), nil, viper.New())
	if err := m.Init(nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = m.loop(context.Background())
		close(done)
	}()
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("监听器关闭后 loop 应退出")
	}
}
