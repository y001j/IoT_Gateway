package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
	"github.com/y001j/IoT_Gateway/internal/testutil"
)

// fakeWriter 支持写入的适配器
type fakeWriter struct {
	name   string
	points []southbound.WritablePoint
	mu     sync.Mutex
	writes []string
	err    error
}

func (f *fakeWriter) Name() string                                    { return f.name }
func (f *fakeWriter) Init(json.RawMessage) error                      { return nil }
func (f *fakeWriter) Start(context.Context, chan<- model.Point) error { return nil }
func (f *fakeWriter) Stop() error                                     { return nil }
func (f *fakeWriter) WritablePoints() []southbound.WritablePoint      { return f.points }
func (f *fakeWriter) WritePoint(_ context.Context, d, k string, v interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, d+"/"+k+"="+toString(v))
	return f.err
}

func toString(v interface{}) string { b, _ := json.Marshal(v); return string(b) }

func newControlManager(t *testing.T) (*Manager, *fakeWriter, *fakeWriter) {
	t.Helper()
	m := NewManager(t.TempDir(), nil, viper.New())
	a := &fakeWriter{name: "a", points: []southbound.WritablePoint{{Adapter: "a", DeviceID: "pump", Key: "on"}, {Adapter: "a", DeviceID: "shared", Key: "sp"}}}
	b := &fakeWriter{name: "b", points: []southbound.WritablePoint{{Adapter: "b", DeviceID: "valve", Key: "pos"}, {Adapter: "b", DeviceID: "shared", Key: "sp"}}}
	m.adapters["a"] = a
	m.adapters["b"] = b
	m.adapters["ro"] = &struct{ southbound.Adapter }{}
	return m, a, b
}

func TestWritePointRouting(t *testing.T) {
	m, a, b := newControlManager(t)
	ctx := context.Background()

	if pts := m.WritablePoints(); len(pts) != 4 || pts[0].DeviceID != "pump" {
		t.Fatalf("可写数据点应汇总并排序: %+v", pts)
	}
	if name, err := m.WritePoint(ctx, "", "valve", "pos", 30); err != nil || name != "b" || len(b.writes) != 1 {
		t.Fatalf("应按 device/key 路由到唯一的适配器: %s %v", name, err)
	}
	if _, err := m.WritePoint(ctx, "", "shared", "sp", 1); !errors.Is(err, ErrAmbiguousPoint) {
		t.Fatalf("多个适配器有同一个点时必须指定适配器: %v", err)
	}
	if name, err := m.WritePoint(ctx, "a", "shared", "sp", 1); err != nil || name != "a" || len(a.writes) != 1 {
		t.Fatalf("指定适配器: %v", err)
	}
	if _, err := m.WritePoint(ctx, "", "nope", "x", 1); !errors.Is(err, southbound.ErrPointNotWritable) {
		t.Fatalf("不存在的点: %v", err)
	}
	if _, err := m.WritePoint(ctx, "ro", "pump", "on", 1); !errors.Is(err, southbound.ErrPointNotWritable) {
		t.Fatalf("不支持写入的适配器: %v", err)
	}
	if _, err := m.WritePoint(ctx, "", "", "on", 1); !errors.Is(err, southbound.ErrInvalidValue) {
		t.Fatalf("缺少 device_id: %v", err)
	}
}

func TestNATSCommandResponder(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	request := func(subject, body string) commandReply {
		t.Helper()
		msg, err := nc.Request(subject, []byte(body), 2*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", subject, err)
		}
		var r commandReply
		if err := json.Unmarshal(msg.Data, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 默认关闭：没有订阅者
	m, a, _ := newControlManager(t)
	m.bus = nc
	m.startCommandResponder()
	if m.cmdSub != nil {
		t.Fatalf("NATS 写入命令默认应关闭")
	}

	v := viper.New()
	v.Set("gateway.commands.enabled", true)
	m.v = v
	m.startCommandResponder()
	defer m.stopCommandResponder()

	// 设备 ID 中的 . 按 EncodeSubjectToken 转义
	a.points = append(a.points, southbound.WritablePoint{Adapter: "a", DeviceID: "line.1", Key: "speed"})
	subj := DefaultCommandSubject + "." + model.EncodeSubjectToken("line.1") + ".speed"
	if r := request(subj, `{"value": 9007199254740993}`); !r.OK || r.Adapter != "a" {
		t.Fatalf("写入命令失败: %+v", r)
	}
	if last := a.writes[len(a.writes)-1]; last != `line.1/speed=9007199254740993` { // float64 会变成 ...992
		t.Fatalf("大整数应保持精确（json.Number）: %s", last)
	}
	if r := request(DefaultCommandSubject+".pump.on", `{"value": true}`); !r.OK {
		t.Fatalf("%+v", r)
	}
	if r := request(DefaultCommandSubject+".nope.x", `{"value": 1}`); r.OK || r.Error == "" {
		t.Fatalf("不可写的点应返回错误: %+v", r)
	}
	if r := request(DefaultCommandSubject+".pump.on", `not json`); r.OK {
		t.Fatalf("非法请求体应返回错误")
	}
	if r := request(DefaultCommandSubject+".pump.on", `{}`); r.OK {
		t.Fatalf("缺少 value 应返回错误")
	}
	a.err = errors.New("device busy")
	if r := request(DefaultCommandSubject+".pump.on", `{"value": 1}`); r.OK || r.Error != "device busy" {
		t.Fatalf("设备错误应原样返回: %+v", r)
	}
	m.stopCommandResponder()
	if _, err := nc.Request(DefaultCommandSubject+".pump.on", []byte(`{"value":1}`), 100*time.Millisecond); err == nil {
		t.Fatalf("停止后不应再响应")
	}
}
