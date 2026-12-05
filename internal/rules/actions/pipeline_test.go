package actions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/rules"
	"github.com/y001j/iot-gateway/internal/testutil"
)

type busRuntime struct{ nc *nats.Conn }

func (b busRuntime) GetBus() *nats.Conn { return b.nc }

// 真实处理器的端到端管道：聚合结果作为告警的输入，按窗口最大值告警，恢复后自动发布恢复事件。
// 以前后续动作拿到的是原始数据点，"聚合 → 告警"无法实现
func TestAggregateThenAlertPipeline(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	triggered, _ := nc.SubscribeSync("iot.alerts.triggered")
	resolved, _ := nc.SubscribeSync(rules.AlertResolvedSubject)
	aggOut, _ := nc.SubscribeSync("iot.rules.aggregate.>")
	nc.Flush()

	rule := &rules.Rule{ID: "temp_window", Name: "温度窗口", Enabled: true,
		Conditions: &rules.Condition{Field: "key", Operator: "eq", Value: "temp"},
		Actions: []rules.Action{
			{Type: "aggregate", Config: map[string]interface{}{
				"window_type": "count", "window_size": 3.0, "functions": []interface{}{"avg", "max"},
				"output_key": "{{.Key}}_win", "forward": true,
			}},
			{Type: "alert", Config: map[string]interface{}{
				"level": "warning", "message": "{{.DeviceID}} 窗口均值 {{.Value}}", "resolve_on_recover": true,
				"condition": map[string]interface{}{"field": "agg_max", "operator": "gt", "value": 40.0},
			}},
		}}
	if err := rules.ValidateRule(rule); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	data, _ := json.Marshal([]*rules.Rule{rule})
	if err := os.WriteFile(filepath.Join(dir, "r.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]interface{}{"enabled": true, "rules_dir": dir, "subject": "iot.data.>",
		"hot_reload": map[string]interface{}{"enabled": false}}
	svc := rules.NewRuleEngineServiceWithConfig(cfg)
	svc.SetRuntime(busRuntime{nc})
	if err := svc.Init(cfg); err != nil {
		t.Fatal(err)
	}
	RegisterBuiltinHandlers(svc, nc)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer svc.Stop(context.Background())

	send := func(vals ...float64) {
		for _, v := range vals {
			p := model.NewPoint("temp", "d1", v, model.TypeFloat)
			b, _ := json.Marshal(p)
			nc.Publish(model.DataSubject("d1", "temp"), b)
		}
		nc.Flush()
	}
	countAfter := func(sub *nats.Subscription) int {
		time.Sleep(300 * time.Millisecond)
		n, _, _ := sub.Pending()
		return n
	}

	// count 窗口是滑动窗口：前两个点窗口未满，聚合不产出结果，后续告警动作也不执行
	send(10, 20)
	if n := countAfter(aggOut); n != 0 {
		t.Fatalf("窗口未满不应产出聚合结果, got %d", n)
	}
	// 窗口 [10 20 30]：max=30，不告警；avg 和 max 都转发（以前只转发第一个函数）
	send(30)
	if n := countAfter(triggered); n != 0 {
		t.Fatalf("窗口最大值未超过阈值不应告警, got %d", n)
	}
	if n, _, _ := aggOut.Pending(); n != 2 {
		t.Fatalf("avg 和 max 都应转发, got %d", n)
	}
	// [20 30 35] 不告警；[30 35 45] max=45 → 告警，告警的输入是聚合结果点；[35 45 38] 仍异常，不重复告警
	send(35, 45, 38)
	msg, err := triggered.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatal("窗口最大值超过阈值应告警")
	}
	var a rules.Alert
	json.Unmarshal(msg.Data, &a)
	if a.Key != "temp_win" || a.Message != "d1 窗口均值 36.6666666667" /* 文字里保留 12 位有效数字，Value 字段仍是原值 */ {
		t.Fatalf("告警应基于聚合结果: %+v", a)
	}
	send(100, 20)
	if n := countAfter(triggered); n != 0 {
		t.Fatalf("告警期间不应重复告警, got %d", n)
	}
	// 窗口回落到阈值以下 → 恢复事件，ID 与告警一致
	send(10, 10, 10)
	rmsg, err := resolved.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatal("恢复后应发布恢复事件")
	}
	var r rules.Alert
	json.Unmarshal(rmsg.Data, &r)
	if r.ID != a.ID || r.Status != "resolved" {
		t.Fatalf("恢复事件错误: %+v", r)
	}
	if n := countAfter(resolved); n != 0 {
		t.Fatalf("只应发布一次恢复事件, got %d", n)
	}
}
