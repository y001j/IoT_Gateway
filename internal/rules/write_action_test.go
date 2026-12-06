package rules

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
	"github.com/y001j/IoT_Gateway/internal/testutil"
)

func reason(res *ActionResult) interface{} {
	if res == nil {
		return nil
	}
	m, _ := res.Output.(map[string]interface{})
	return m["reason"]
}

// fakePointWriter 记录写入；block 不为 nil 时写入会等待它关闭
type fakePointWriter struct {
	mu     sync.Mutex
	writes []string
	err    error
	block  chan struct{}
}

func (f *fakePointWriter) WritePoint(ctx context.Context, adapter, deviceID, key string, value interface{}) (string, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(value)
	f.writes = append(f.writes, adapter+"|"+deviceID+"/"+key+"="+string(b))
	return "plc", f.err
}

func (f *fakePointWriter) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

// waitWrites 等待写入数量达到 n（写入在后台协程执行）
func waitWrites(t *testing.T, f *fakePointWriter, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if w := f.list(); len(w) >= n {
			time.Sleep(30 * time.Millisecond) // 确认没有多余的写入
			return f.list()
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待 %d 次写入超时: %v", n, f.list())
	return nil
}

func TestParseWriteSpec(t *testing.T) {
	ok := []map[string]interface{}{
		{"device_id": "fan", "key": "on", "value": true},
		{"device_id": "fan", "key": "speed", "value_expression": "value * 0.5", "throttle": 5},
		{"device_id": "{{device_id}}", "key": "out", "value_from_point": true, "reset_value": 0, "on_change": false, "timeout": "3s"},
		{"device_id": "fan", "key": "on", "value": "", "value_expression": "value > 1", "reset_value": ""}, // 表单清空的字段
	}
	for _, c := range ok {
		if _, err := parseWriteSpec(c); err != nil {
			t.Errorf("%v 应合法: %v", c, err)
		}
	}
	bad := map[string]map[string]interface{}{
		"缺少device_id":   {"key": "on", "value": 1},
		"缺少key":         {"device_id": "fan", "value": 1},
		"没有值":           {"device_id": "fan", "key": "on"},
		"多个值来源":         {"device_id": "fan", "key": "on", "value": 1, "value_from_point": true},
		"value为null":    {"device_id": "fan", "key": "on", "value": nil},
		"reset为null":    {"device_id": "fan", "key": "on", "value": 1, "reset_value": nil},
		"on_change类型错误": {"device_id": "fan", "key": "on", "value": 1, "on_change": "yes"},
		"throttle非法":    {"device_id": "fan", "key": "on", "value": 1, "throttle": "abc"},
		"device_id类型错误": {"device_id": 3, "key": "on", "value": 1},
	}
	for name, c := range bad {
		if _, err := parseWriteSpec(c); err == nil {
			t.Errorf("%s: 应校验失败", name)
		}
	}
	if err := ValidateRule(&Rule{ID: "r", Name: "r", Conditions: &Condition{Field: "value", Operator: "gt", Value: 1},
		Actions: []Action{{Type: "write", Config: map[string]interface{}{"key": "on", "value": 1}}}}); err == nil {
		t.Fatalf("ValidateRule 应校验写入动作配置")
	}
}

func TestWriteActionOnChangeAndSources(t *testing.T) {
	fw := &fakePointWriter{}
	h := NewWriteActionHandler(fw)
	defer h.Close()
	rule := &Rule{ID: "r1", Name: "r1"}
	ctx := context.Background()
	p := model.NewPoint("temp", "sensor_1", 85.0, model.TypeFloat)

	cfg := map[string]interface{}{"device_id": "fan_1", "key": "on", "value": true}
	for i := 0; i < 5; i++ {
		res, err := h.Execute(ctx, p, rule, cfg)
		if err != nil || !res.Success {
			t.Fatalf("Execute: %v %+v", err, res)
		}
	}
	if w := waitWrites(t, fw, 1); len(w) != 1 || w[0] != "|fan_1/on=true" {
		t.Fatalf("值不变时只写一次: %v", w)
	}

	// on_change=false：每次都写
	always := map[string]interface{}{"device_id": "fan_1", "key": "pulse", "value": 1, "on_change": false}
	for i := 0; i < 3; i++ {
		h.Execute(ctx, p, rule, always)
	}
	waitWrites(t, fw, 4)

	// 表达式和模板：写到与输入同名的设备
	expr := map[string]interface{}{"device_id": "{{device_id}}", "key": "{{key}}_sp", "value_expression": "value / 5", "adapter": "plc"}
	h.Execute(ctx, p, rule, expr)
	if w := waitWrites(t, fw, 5); w[4] != "plc|sensor_1/temp_sp=17" {
		t.Fatalf("表达式写入: %v", w[4])
	}
	// value_from_point：值变化才写
	from := map[string]interface{}{"device_id": "out", "key": "v", "value_from_point": true}
	h.Execute(ctx, p, rule, from)
	h.Execute(ctx, p, rule, from)
	h.Execute(ctx, model.NewPoint("temp", "sensor_1", 86.0, model.TypeFloat), rule, from)
	if w := waitWrites(t, fw, 7); len(w) != 7 || w[5] != "|out/v=85" || w[6] != "|out/v=86" {
		t.Fatalf("value_from_point: %v", w)
	}

	if _, err := h.Execute(ctx, p, rule, map[string]interface{}{"device_id": "x", "key": "y", "value_expression": "nope("}); err == nil {
		t.Fatalf("表达式错误应返回错误")
	}
}

func TestWriteActionThrottleAndRetry(t *testing.T) {
	fw := &fakePointWriter{err: errors.New("device busy")}
	h := NewWriteActionHandler(fw)
	defer h.Close()
	rule := &Rule{ID: "r", Name: "r"}
	p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
	cfg := map[string]interface{}{"device_id": "fan", "key": "on", "value": true, "throttle": "100ms"}

	h.Execute(context.Background(), p, rule, cfg)
	waitWrites(t, fw, 1)
	// 失败后不记为已写入：节流时间过后会重试
	res, _ := h.Execute(context.Background(), p, rule, cfg)
	if reason(res) != "throttled" {
		t.Fatalf("节流期间应跳过: %+v", res.Output)
	}
	time.Sleep(120 * time.Millisecond)
	fw.mu.Lock()
	fw.err = nil
	fw.mu.Unlock()
	h.Execute(context.Background(), p, rule, cfg)
	waitWrites(t, fw, 2)
	time.Sleep(120 * time.Millisecond)
	if res, _ := h.Execute(context.Background(), p, rule, cfg); reason(res) != "unchanged" {
		t.Fatalf("写入成功后值不变应跳过: %+v", res.Output)
	}
	if st := h.Stats(); st.Written != 1 || st.Failed != 1 {
		t.Fatalf("统计: %+v", st)
	}
}

func TestWriteActionPendingAndClose(t *testing.T) {
	fw := &fakePointWriter{block: make(chan struct{})}
	h := NewWriteActionHandler(fw)
	rule := &Rule{ID: "r", Name: "r"}
	p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
	cfg := map[string]interface{}{"device_id": "fan", "key": "on", "value": true}
	h.Execute(context.Background(), p, rule, cfg)
	if res, _ := h.Execute(context.Background(), p, rule, cfg); reason(res) != "pending" {
		t.Fatalf("同一个值已在排队时应跳过: %+v", res.Output)
	}
	// Close 取消正在执行的写入，不会等到超时
	start := time.Now()
	h.Close()
	h.Close()
	if time.Since(start) > time.Second {
		t.Fatalf("Close 应立即返回")
	}

	none := NewWriteActionHandler(nil)
	defer none.Close()
	if _, err := none.Execute(context.Background(), p, rule, cfg); err == nil {
		t.Fatalf("没有设置写入接口时应返回错误")
	}
}

// 端到端：温度超过 80 打开风扇，回落后关闭（reset_value），重复的数据点不重复写
func TestRuleEngineWriteActionEndToEnd(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	fw := &fakePointWriter{}
	rule := &Rule{ID: "fan_control", Name: "风扇联动", Enabled: true,
		Conditions: &Condition{And: []*Condition{
			{Field: "device_id", Operator: "eq", Value: "sensor_1"},
			{Field: "key", Operator: "eq", Value: "temp"},
			{Field: "value", Operator: "gt", Value: 80},
		}, Type: "and"},
		Actions: []Action{{Type: "write", Config: map[string]interface{}{
			"device_id": "fan_1", "key": "on", "value": true, "reset_value": false}}}}
	dir := t.TempDir()
	data, _ := json.Marshal([]*Rule{rule})
	if err := os.WriteFile(filepath.Join(dir, "r.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewRuleEngineService()
	s.SetPointWriter(fw)
	s.SetRuntime(fakeRuntime{nc})
	if err := s.Init(map[string]interface{}{"enabled": true, "rules_dir": dir, "hot_reload": map[string]interface{}{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())

	send := func(v float64) {
		publishPoint(t, nc, pt("sensor_1", "temp", v, model.TypeFloat))
		time.Sleep(20 * time.Millisecond)
	}
	send(85)
	send(90)
	send(70)
	send(60)
	send(95)
	publishPoint(t, nc, pt("sensor_2", "temp", 99, model.TypeFloat)) // 不匹配的设备不影响
	w := waitWrites(t, fw, 3)
	want := []string{"|fan_1/on=true", "|fan_1/on=false", "|fan_1/on=true"}
	if len(w) != 3 || w[0] != want[0] || w[1] != want[1] || w[2] != want[2] {
		t.Fatalf("写入序列 = %v，期望 %v", w, want)
	}
}

func TestWriteActionOnChangeSuppressesUncertainRepeat(t *testing.T) {
	writer := &fakePointWriter{err: southbound.ErrWriteUncertain}
	h := NewWriteActionHandler(writer)
	defer h.Close()
	rule := &Rule{ID: "r1", Name: "r1"}
	point := model.NewPoint("temp", "sensor", 1, model.TypeInt)
	cfg := map[string]interface{}{"device_id": "plc", "key": "out", "value_from_point": true}
	if _, err := h.Execute(context.Background(), point, rule, cfg); err != nil {
		t.Fatal(err)
	}
	waitWrites(t, writer, 1)
	result, err := h.Execute(context.Background(), point, rule, cfg)
	if err != nil || reason(result) != "unchanged" {
		t.Fatalf("possible delivery must suppress a repeated value: %+v, %v", result, err)
	}
	point.Value = 2
	if _, err := h.Execute(context.Background(), point, rule, cfg); err != nil {
		t.Fatal(err)
	}
	waitWrites(t, writer, 2)
}
