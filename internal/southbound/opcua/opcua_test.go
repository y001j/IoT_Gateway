package opcua

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"testing"
	"time"

	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"github.com/y001j/iot-gateway/internal/model"
)

type testServer struct {
	srv  *server.Server
	temp *server.Node
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startServer(t *testing.T, port int, temp float64) *testServer {
	t.Helper()
	s := server.New(
		server.EndPoint("127.0.0.1", port),
		server.EnableSecurity("None", ua.MessageSecurityModeNone),
		server.EnableAuthMode(ua.UserTokenTypeAnonymous),
	)
	ns := server.NewNodeNameSpace(s, "test")
	n := ns.AddNewVariableStringNode("temp", temp)
	ns.AddNewVariableStringNode("running", true)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &testServer{srv: s, temp: n}
}

func (s *testServer) set(t *testing.T, v float64, source time.Time) {
	t.Helper()
	dv := &ua.DataValue{Value: ua.MustVariant(v), SourceTimestamp: source, ServerTimestamp: time.Now()}
	dv.UpdateMask()
	if err := s.temp.SetAttribute(ua.AttributeIDValue, dv); err != nil {
		t.Fatal(err)
	}
	s.srv.ChangeNotification(s.temp.ID())
}

func newAdapter(t *testing.T, port int, extra string) *Adapter {
	t.Helper()
	a := &Adapter{}
	cfg := fmt.Sprintf(`{"name":"ua","type":"opcua","endpoint":"opc.tcp://127.0.0.1:%d","interval":"100ms","timeout":"2s"%s,"nodes":[
		{"node_id":"ns=1;s=temp","key":"temperature","tags":{"unit":"C"}},
		{"node_id":"ns=1;s=running","key":"running","device_id":"pump"},
		{"node_id":"ns=1;s=missing","key":"missing"}]}`, port, extra)
	if err := a.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	a.probe = 200 * time.Millisecond
	return a
}

func waitPoint(t *testing.T, ch <-chan model.Point, match func(model.Point) bool) model.Point {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case p := <-ch:
			if match(p) {
				return p
			}
		case <-deadline:
			t.Fatal("等待数据点超时")
		}
	}
}

func valueIs(key string, v interface{}) func(model.Point) bool {
	return func(p model.Point) bool { return p.Key == key && p.Value == v }
}

func TestSubscribeAndReconnect(t *testing.T) {
	port := freePort(t)
	srv := startServer(t, port, 21.5)
	a := newAdapter(t, port, "")
	ch := make(chan model.Point, 100)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop() })

	p := waitPoint(t, ch, valueIs("temperature", 21.5))
	if p.DeviceID != "ua" || p.Type != model.TypeFloat || p.Quality != 0 {
		t.Fatalf("数据点错误: %+v", p)
	}
	source := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	srv.set(t, 30, source)
	if p = waitPoint(t, ch, valueIs("temperature", 30.0)); !p.Timestamp.Equal(source) {
		t.Fatalf("订阅应使用设备时间 %v，得到 %v", source, p.Timestamp)
	}
	if h, _ := a.Health(); h.Status != "degraded" {
		t.Fatalf("有不存在的节点时应为 degraded: %+v", h)
	}
	if err := a.ConnectionError(); err != nil {
		t.Fatalf("节点错误不算连接异常: %v", err)
	}

	// 服务器重启后自动重连
	if err := srv.srv.Close(); err != nil {
		t.Logf("关闭服务器: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for h, _ := a.Health(); h.Status != "unhealthy"; h, _ = a.Health() {
		if time.Now().After(deadline) {
			t.Fatalf("断线未被发现: %+v", h)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if a.ConnectionError() == nil {
		t.Fatal("断线时应报告连接异常")
	}
	startServer(t, port, 42)
	waitPoint(t, ch, valueIs("temperature", 42.0))
	if err := a.ConnectionError(); err != nil {
		t.Fatalf("重连后应清除连接异常: %v", err)
	}

	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestPollUsesGatewayTime(t *testing.T) {
	port := freePort(t)
	srv := startServer(t, port, 1)
	srv.set(t, 2, time.Now().Add(-time.Hour))
	a := newAdapter(t, port, `,"mode":"poll"`)
	ch := make(chan model.Point, 100)
	before := time.Now()
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop() })

	if p := waitPoint(t, ch, valueIs("temperature", 2.0)); p.Timestamp.Before(before) {
		t.Fatalf("轮询默认应使用网关时间: %v", p.Timestamp)
	}
	if p := waitPoint(t, ch, valueIs("running", true)); p.DeviceID != "pump" {
		t.Fatalf("设备ID错误: %+v", p)
	}
	waitPoint(t, ch, valueIs("temperature", 2.0)) // 值不变也按周期上报
}

func TestStopWhileUnreachable(t *testing.T) {
	a := newAdapter(t, freePort(t), "")
	if err := a.Start(context.Background(), make(chan model.Point, 1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- a.Stop() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop 阻塞")
	}
}

func TestInitValidation(t *testing.T) {
	const nodes = `"nodes":[{"node_id":"ns=2;i=1","key":"a"}]`
	base := `{"name":"ua","type":"opcua","endpoint":"opc.tcp://h:4840",`
	if err := (&Adapter{}).Init(json.RawMessage(base + nodes + `}`)); err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]string{
		"缺少节点":     base + `"nodes":[]}`,
		"地址错误":     `{"name":"ua","type":"opcua","endpoint":"http://h",` + nodes + `}`,
		"节点格式错误":   base + `"nodes":[{"node_id":"Temperature","key":"a"}]}`,
		"重复数据点":    base + `"nodes":[{"node_id":"ns=2;i=1","key":"a"},{"node_id":"ns=2;i=2","key":"a"}]}`,
		"模式错误":     base + `"mode":"push",` + nodes + `}`,
		"策略与模式不匹配": base + `"security_policy":"Basic256Sha256",` + nodes + `}`,
		"缺少证书":     base + `"security_policy":"Basic256Sha256","security_mode":"Sign",` + nodes + `}`,
	} {
		if err := (&Adapter{}).Init(json.RawMessage(cfg)); err == nil {
			t.Errorf("%s: 应当校验失败", name)
		}
	}
}

func TestConvertValue(t *testing.T) {
	for in, want := range map[interface{}]interface{}{
		int16(-3): int64(-3), uint32(7): int64(7), float32(0.1): 0.1, "x": "x", true: true,
	} {
		if got, _, err := convertValue(in); err != nil || got != want {
			t.Errorf("%T(%v): 得到 %v %v", in, in, got, err)
		}
	}
	for _, in := range []interface{}{math.NaN(), []int32{1}, []byte{1}} {
		if _, _, err := convertValue(in); err == nil {
			t.Errorf("%T 应当报错", in)
		}
	}
}

// 节点变坏且没有值时，应沿用最近的值补发异常数据点；恢复后回到正常质量
func TestBadNodeEmitsStaleValue(t *testing.T) {
	port := freePort(t)
	srv := startServer(t, port, 21.5)
	a := newAdapter(t, port, "")
	ch := make(chan model.Point, 100)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop() })
	waitPoint(t, ch, valueIs("temperature", 21.5))

	dv := &ua.DataValue{Status: ua.StatusBadSensorFailure, ServerTimestamp: time.Now()}
	dv.UpdateMask()
	before := time.Now()
	if err := srv.temp.SetAttribute(ua.AttributeIDValue, dv); err != nil {
		t.Fatal(err)
	}
	srv.srv.ChangeNotification(srv.temp.ID())
	p := waitPoint(t, ch, func(p model.Point) bool { return p.Key == "temperature" && p.Quality != 0 })
	if stale, _ := p.GetTag("stale_value"); p.Value != 21.5 || p.Quality != qualityBad || stale != "true" || p.Timestamp.Before(before) {
		t.Fatalf("异常数据点错误: value=%v quality=%d tags=%v ts=%v", p.Value, p.Quality, p.GetTagsCopy(), p.Timestamp)
	}

	srv.set(t, 23, time.Now())
	if p = waitPoint(t, ch, valueIs("temperature", 23.0)); p.Quality != 0 {
		t.Fatalf("恢复后质量应为 0: %d", p.Quality)
	}
}

func TestAuthErrorSlowsRetry(t *testing.T) {
	for _, code := range []ua.StatusCode{ua.StatusBadUserAccessDenied, ua.StatusBadIdentityTokenRejected, ua.StatusBadIdentityTokenInvalid} {
		if !isAuthError(fmt.Errorf("连接服务器失败: %w", code)) {
			t.Errorf("%v 应视为认证失败", code)
		}
	}
	for _, err := range []error{fmt.Errorf("connection refused"), fmt.Errorf("x: %w", ua.StatusBadCertificateUntrusted)} {
		if isAuthError(err) {
			t.Errorf("%v 不应视为认证失败", err)
		}
	}
}
