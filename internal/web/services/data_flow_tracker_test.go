package services

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/y001j/IoT_Gateway/internal/model"
)

// 延迟反映最近的数据（以前是从开始统计起的累计平均），适配器名取数据点的 source 标签（以前误填设备 ID）
func TestDataFlowTrackerLatencyAndSource(t *testing.T) {
	tr := newDataFlowTracker(nil)
	tr.parseEvery = 0
	send := func(age time.Duration) {
		p := model.NewPoint("temp", "dev1", 1.0, model.TypeFloat)
		p.Timestamp = time.Now().Add(-age)
		p.AddTag("source", "modbus")
		data, _ := json.Marshal(p)
		tr.handle(&nats.Msg{Subject: model.DataSubject("dev1", "temp"), Data: data})
	}
	for i := 0; i < 5; i++ {
		send(2 * time.Second) // 早期延迟很大
	}
	for i := 0; i < 30; i++ {
		send(10 * time.Millisecond) // 之后恢复正常
	}
	ms := tr.metrics(time.Minute, time.Now())
	if len(ms) != 1 {
		t.Fatalf("metrics = %+v", ms)
	}
	if ms[0].LatencyMS > 100 {
		t.Fatalf("延迟应反映最近的数据（约 10ms），累计平均会是 ~300ms: %.1f", ms[0].LatencyMS)
	}
	if ms[0].AdapterName != "modbus" || ms[0].DeviceID != "dev1" {
		t.Fatalf("适配器名应来自 source 标签: %+v", ms[0])
	}
}
