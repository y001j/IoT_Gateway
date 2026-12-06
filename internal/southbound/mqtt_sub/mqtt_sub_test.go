package mqtt_sub

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

func TestMQTTSubAdapterReceivesAndParses(t *testing.T) {
	nc, broker := testutil.StartNATSWithMQTT(t)
	a := &MQTTSubAdapter{}
	cfg := fmt.Sprintf(`{"name":"sub","type":"mqtt_sub","broker":%q,"client_id":"sub-test","topics":[
		{"topic":"sensors/temp","key":"temperature","type":"float","path":"data.temp","device_id":"room1","qos":1},
		{"topic":"sensors/state","key":"running","type":"bool","path":"on","device_id":"room1"}]}`, broker)
	if err := a.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Point, 10)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // 等待订阅生效

	// 通过 NATS 发布，NATS 的 MQTT 网关会投递给 MQTT 订阅者（sensors.temp ↔ sensors/temp）
	nc.Publish("sensors.temp", []byte(`{"data":{"temp":23.5}}`))
	nc.Publish("sensors.state", []byte(`{"on":true}`))
	nc.Flush()

	got := map[string]model.Point{}
	deadline := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case p := <-ch:
			got[p.Key] = p
		case <-deadline:
			t.Fatalf("超时，已收到: %+v", got)
		}
	}
	if got["temperature"].Value != 23.5 || got["temperature"].DeviceID != "room1" || got["temperature"].Type != model.TypeFloat {
		t.Fatalf("温度解析错误: %+v", got["temperature"])
	}
	if got["running"].Value != true {
		t.Fatalf("布尔解析错误: %+v", got["running"])
	}

	// Stop 后可再次 Start（以前停止通道只在 Init 中创建，再次 Stop 会 panic）
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestMQTTSubConfigValidation(t *testing.T) {
	a := &MQTTSubAdapter{}
	if err := a.Init(json.RawMessage(`{"name":"x","type":"mqtt_sub","broker":"tcp://127.0.0.1:1883","topics":[]}`)); err == nil {
		t.Fatalf("没有订阅主题时应报错")
	}
	if err := a.Init(json.RawMessage(`{"name":"x","type":"mqtt_sub","topics":[{"topic":"a","key":"k"}]}`)); err == nil {
		t.Fatalf("缺少 broker 时应报错")
	}
}

func TestMQTTSubDeviceTimestamp(t *testing.T) {
	nc, broker := testutil.StartNATSWithMQTT(t)
	a := &MQTTSubAdapter{}
	cfg := fmt.Sprintf(`{"name":"sub","type":"mqtt_sub","broker":%q,"client_id":"sub-ts","topics":[
		{"topic":"ts/a","key":"device","type":"float","path":"v","timestamp_path":"meta.ts","timestamp_format":"unix_ms","qos":1},
		{"topic":"ts/b","key":"fallback","type":"float","path":"v","timestamp_path":"meta.ts"}]}`, broker)
	if err := a.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Point, 2)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop() })
	time.Sleep(300 * time.Millisecond) // 等待订阅生效

	want := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	before := time.Now()
	_ = nc.Publish("ts.a", []byte(fmt.Sprintf(`{"v":1,"meta":{"ts":%d}}`, want.UnixMilli())))
	_ = nc.Publish("ts.b", []byte(`{"v":2}`))
	_ = nc.Flush()

	got := map[string]model.Point{}
	deadline := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case p := <-ch:
			got[p.Key] = p
		case <-deadline:
			t.Fatalf("超时，已收到: %+v", got)
		}
	}
	if !got["device"].Timestamp.Equal(want) {
		t.Errorf("应使用设备时间 %v，得到 %v", want, got["device"].Timestamp)
	}
	if got["fallback"].Timestamp.Before(before) {
		t.Errorf("缺少时间字段应使用网关时间，得到 %v", got["fallback"].Timestamp)
	}
}
