package rules

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

// alertCollector 收集告警触发和恢复事件
type alertCollector struct {
	triggered *nats.Subscription
	resolved  *nats.Subscription
}

func newAlertCollector(t *testing.T, nc *nats.Conn) *alertCollector {
	t.Helper()
	tr, _ := nc.SubscribeSync("iot.alerts.triggered")
	rs, _ := nc.SubscribeSync(AlertResolvedSubject)
	nc.Flush()
	return &alertCollector{triggered: tr, resolved: rs}
}

// count 等待片刻后返回目前收到的消息数
func pending(t *testing.T, nc *nats.Conn, sub *nats.Subscription) int {
	t.Helper()
	nc.Flush()
	time.Sleep(50 * time.Millisecond)
	n, _, _ := sub.Pending()
	return n
}

func nextAlert(t *testing.T, sub *nats.Subscription) Alert {
	t.Helper()
	msg, err := sub.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatalf("未收到告警消息: %v", err)
	}
	var a Alert
	if err := json.Unmarshal(msg.Data, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAlertThrottleAcceptsNumberSeconds(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	c := newAlertCollector(t, nc)
	h := NewBuiltinAlertHandler(nc)
	defer h.Close()
	rule := &Rule{ID: "r", Name: "r"}
	cfg := map[string]interface{}{"level": "warning", "throttle": 3600.0} // 数字按秒（以前被静默忽略）
	for i := 0; i < 5; i++ {
		if r, err := h.Execute(context.Background(), pt("d", "k", 1.0, model.TypeFloat), rule, cfg); err != nil || !r.Success {
			t.Fatalf("执行失败: %v %+v", err, r)
		}
	}
	if n := pending(t, nc, c.triggered); n != 1 {
		t.Fatalf("节流 1 小时内应只告警一次, got %d", n)
	}
}

func TestAlertConditionOnInputPoint(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	c := newAlertCollector(t, nc)
	h := NewBuiltinAlertHandler(nc)
	defer h.Close()
	rule := &Rule{ID: "r", Name: "r"}
	cfg := map[string]interface{}{"condition": map[string]interface{}{"field": "value", "operator": "gt", "value": 40.0}}
	for _, v := range []float64{10, 50, 20} {
		h.Execute(context.Background(), pt("d", "k", v, model.TypeFloat), rule, cfg)
	}
	if n := pending(t, nc, c.triggered); n != 1 {
		t.Fatalf("只有满足 condition 的点告警, got %d", n)
	}
	// 条件里的字段可以是标签（例如聚合结果的 agg_max）
	p := pt("d", "k_stats", 1.0, model.TypeFloat)
	p.AddTag("agg_max", "45.5")
	cfg2 := map[string]interface{}{"condition": map[string]interface{}{"field": "agg_max", "operator": "gt", "value": 40}}
	h.Execute(context.Background(), p, rule, cfg2)
	if n := pending(t, nc, c.triggered); n != 2 {
		t.Fatalf("按标签数值比较应告警, got %d", n)
	}
}

func TestAlertForDurationAndResolveOnRecover(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	c := newAlertCollector(t, nc)
	h := NewBuiltinAlertHandler(nc)
	defer h.Close()
	rule := &Rule{ID: "hot", Name: "高温"}
	cfg := map[string]interface{}{
		"level": "critical", "message": "{{.DeviceID}} 温度 {{.Value}}",
		"for": "150ms", "resolve_on_recover": true,
		"condition": map[string]interface{}{"field": "value", "operator": "gt", "value": 40.0},
	}
	exec := func(v float64) *ActionResult {
		r, err := h.Execute(context.Background(), pt("d1", "temp", v, model.TypeFloat), rule, cfg)
		if err != nil || !r.Success {
			t.Fatalf("执行失败: %v %+v", err, r)
		}
		return r
	}

	// 条件成立但未持续 150ms：不告警；中途恢复会重新计时
	exec(50)
	exec(10)
	time.Sleep(160 * time.Millisecond)
	exec(50)
	if n := pending(t, nc, c.triggered); n != 0 {
		t.Fatalf("条件中断后应重新计时, got %d", n)
	}
	time.Sleep(160 * time.Millisecond)
	r := exec(55)
	fired := nextAlert(t, c.triggered)
	if fired.Level != "critical" || fired.Message != "d1 温度 55" || r.Output.(map[string]interface{})["alert_id"] != fired.ID {
		t.Fatalf("告警内容错误: %+v", fired)
	}
	// 持续异常不再重复告警
	for i := 0; i < 5; i++ {
		exec(60)
	}
	if n := pending(t, nc, c.triggered); n != 0 {
		t.Fatalf("告警期间不应重复告警, got %d", n)
	}
	// 恢复：发布恢复事件，ID 与触发时一致
	exec(20)
	res := nextAlert(t, c.resolved)
	if res.ID != fired.ID || res.Status != "resolved" || res.DeviceID != "d1" || res.Key != "temp" {
		t.Fatalf("恢复事件错误: %+v", res)
	}
	// 恢复后再次异常：重新计时、再次告警
	exec(70)
	time.Sleep(160 * time.Millisecond)
	exec(70)
	if again := nextAlert(t, c.triggered); again.ID == fired.ID {
		t.Fatal("再次告警应是新的告警 ID")
	}
	// 其他设备互不影响
	h.Execute(context.Background(), pt("d2", "temp", 10.0, model.TypeFloat), rule, cfg)
	if n := pending(t, nc, c.resolved); n != 0 {
		t.Fatalf("其他设备不应产生恢复事件, got %d", n)
	}
}

// 告警条件写在规则上时，规则不匹配（数据恢复正常）也应发布恢复事件
func TestAlertResolveWhenRuleNoLongerMatches(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	c := newAlertCollector(t, nc)
	s := newTestService()
	s.bus = nc
	h := NewBuiltinAlertHandler(nc)
	defer h.Close()
	s.RegisterActionHandler("alert", h)
	rule := &Rule{ID: "hot", Name: "高温", Enabled: true,
		Conditions: &Condition{Field: "value", Operator: "gt", Value: 40.0},
		Actions:    []Action{{Type: "alert", Config: map[string]interface{}{"level": "warning", "resolve_on_recover": true}}}}

	for _, v := range []float64{50, 60, 70} {
		if err := s.processRule(rule, pt("d1", "temp", v, model.TypeFloat)); err != nil {
			t.Fatal(err)
		}
	}
	fired := nextAlert(t, c.triggered)
	if n := pending(t, nc, c.triggered); n != 0 {
		t.Fatalf("持续匹配只应告警一次, got %d", n)
	}
	_ = s.processRule(rule, pt("d1", "temp", 20.0, model.TypeFloat))
	if res := nextAlert(t, c.resolved); res.ID != fired.ID {
		t.Fatalf("恢复事件 ID = %s, 应为 %s", res.ID, fired.ID)
	}
	// 没有告警过的序列不匹配时不发布任何事件
	_ = s.processRule(rule, pt("d2", "temp", 20.0, model.TypeFloat))
	if n := pending(t, nc, c.resolved); n != 0 {
		t.Fatalf("未告警的序列不应产生恢复事件, got %d", n)
	}
}

func TestParseAlertSpecValidation(t *testing.T) {
	bad := []map[string]interface{}{
		{"level": "fatal"},
		{"throttle": "abc"},
		{"for": -5.0},
		{"resolve_on_recover": "yes"},
		{"message": 1},
		{"condition": map[string]interface{}{"type": "unknown"}},
	}
	for _, cfg := range bad {
		if _, err := parseAlertSpec(cfg); err == nil {
			t.Errorf("应校验失败: %v", cfg)
		}
	}
	s, err := parseAlertSpec(map[string]interface{}{"throttle": "60", "for": 30.0, "resolve_on_recover": true})
	if err != nil || s.throttle != time.Minute || s.forDur != 30*time.Second || !s.stateful() {
		t.Fatalf("解析结果错误: %+v %v", s, err)
	}
	if AlertStatefulConfig(map[string]interface{}{"level": "info"}) || !AlertStatefulConfig(map[string]interface{}{"for": "1m"}) ||
		AlertStatefulConfig(map[string]interface{}{"for": ""}) || AlertStatefulConfig(map[string]interface{}{"for": 0.0, "resolve_on_recover": false}) {
		t.Fatal("AlertStatefulConfig 判断错误")
	}
}

func TestAlertHandlerCleanup(t *testing.T) {
	h := NewBuiltinAlertHandler(nil)
	defer h.Close()
	h.tryThrottle("old", time.Hour)
	h.observeTrue(pt("d", "k", 1.0, model.TypeFloat), &Rule{ID: "r"}, &alertSpec{resolveOnRecover: true})
	h.spec(map[string]interface{}{"level": "info"})
	h.cleanup(time.Now().Add(25 * time.Hour))
	if len(h.throttleMap) != 0 || len(h.states) != 0 {
		t.Fatalf("过期记录应清理: %d %d", len(h.throttleMap), len(h.states))
	}
	n := 0
	h.specCache.Range(func(_, _ interface{}) bool { n++; return true })
	if n != 0 {
		t.Fatal("配置缓存应清空")
	}
	h.Close() // 可重复调用
}

func TestMatchedEventsModes(t *testing.T) {
	run := func(extra map[string]interface{}) int {
		_, nc := testutil.StartNATS(t)
		sub, _ := nc.SubscribeSync("iot.rules.matched")
		nc.Flush()
		rule := &Rule{ID: "m", Name: "m", Enabled: true,
			Conditions: &Condition{Field: "value", Operator: "gt", Value: 0},
			Actions:    []Action{{Type: "forward"}}}
		s := startService(t, nc, []*Rule{rule}, extra)
		for i := 1; i <= 20; i++ {
			publishPoint(t, nc, pt("d", "k", float64(i), model.TypeFloat))
		}
		testutil.WaitFor(t, 3*time.Second, func() bool {
			st := s.GetWorkerPoolStats()
			return st != nil && st.CompletedTasks >= 20
		}, "数据点应处理完")
		return pending(t, nc, sub)
	}
	if n := run(nil); n != 20 {
		t.Fatalf("默认每次命中都发布, got %d", n)
	}
	if n := run(map[string]interface{}{"matched_events": "sampled", "matched_event_interval": "1h"}); n != 1 {
		t.Fatalf("sampled 模式每条规则每个间隔只发布一次, got %d", n)
	}
	if n := run(map[string]interface{}{"matched_events": "off"}); n != 0 {
		t.Fatalf("off 模式不发布, got %d", n)
	}
	s := NewRuleEngineService()
	if err := s.Init(map[string]interface{}{"matched_events": "some"}); err == nil {
		t.Fatal("非法的 matched_events 应报错")
	}
	if err := s.Init(map[string]interface{}{"matched_event_interval": "x"}); err == nil {
		t.Fatal("非法的 matched_event_interval 应报错")
	}
}

// 慢 webhook 不阻塞规则处理（以前同步发送，最长阻塞 10 秒）
func TestAlertWebhookDoesNotBlock(t *testing.T) {
	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	h := NewBuiltinAlertHandler(nil)
	defer h.Close()
	cfg := map[string]interface{}{"channels": []interface{}{map[string]interface{}{"type": "webhook", "config": map[string]interface{}{"url": srv.URL}}}}
	start := time.Now()
	r, err := h.Execute(context.Background(), pt("d", "k", 1.0, model.TypeFloat), &Rule{ID: "r"}, cfg)
	if err != nil || !r.Success {
		t.Fatalf("执行失败: %v %+v", err, r)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("慢 webhook 阻塞了规则处理 %v", d)
	}
	testutil.WaitFor(t, 2*time.Second, func() bool { return hits.Load() == 1 }, "webhook 应在后台发送")
}

func TestAlertConditionExpressionString(t *testing.T) {
	spec, err := parseAlertSpec(map[string]interface{}{"condition": "value > 40"})
	if err != nil || spec.cond == nil || spec.cond.Type != "expression" {
		t.Fatalf("字符串条件应解析为表达式: %+v %v", spec, err)
	}
	ev := NewEvaluator()
	hot, _ := ev.Evaluate(spec.cond, model.NewPoint("t", "d", 45.0, model.TypeFloat))
	cold, _ := ev.Evaluate(spec.cond, model.NewPoint("t", "d", 30.0, model.TypeFloat))
	if !hot || cold {
		t.Fatalf("表达式求值错误: %v %v", hot, cold)
	}
	if _, err := parseAlertSpec(map[string]interface{}{"condition": "  "}); err == nil {
		t.Fatalf("空表达式应校验失败")
	}
}

func TestAlertChannelsParsing(t *testing.T) {
	chs, err := parseChannels([]interface{}{"console", map[string]interface{}{"type": "nats", "config": map[string]interface{}{"subject": "a.b"}},
		map[string]interface{}{"type": "webhook", "enabled": false}})
	if err != nil || len(chs) != 2 || chs[0].Type != "console" || chs[1].Config["subject"] != "a.b" {
		t.Fatalf("字符串和对象两种写法、禁用的渠道跳过: %+v %v", chs, err)
	}
	for name, bad := range map[string]interface{}{
		"未知类型":        []interface{}{"websocket"},
		"webhook缺url": []interface{}{map[string]interface{}{"type": "webhook"}},
		"email缺收件人":   []interface{}{map[string]interface{}{"type": "email", "config": map[string]interface{}{"smtp_host": "h", "from": "a@b"}}},
		"sms缺号码":      []interface{}{map[string]interface{}{"type": "sms", "config": map[string]interface{}{"service_url": "http://x"}}},
		"不是数组":        "console",
	} {
		if _, err := parseAlertSpec(map[string]interface{}{"channels": bad}); err == nil {
			t.Errorf("%s: 应校验失败", name)
		}
	}
	if _, err := parseAlertSpec(map[string]interface{}{"notify": []interface{}{"ops", 3}}); err == nil {
		t.Errorf("notify 只能是字符串")
	}
}

func TestAlertSMSChannelAndNotify(t *testing.T) {
	got := make(chan map[string]interface{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- body
	}))
	defer srv.Close()
	_, nc := testutil.StartNATS(t)
	sub, _ := nc.SubscribeSync("iot.alerts.triggered")
	nc.Flush()
	h := NewBuiltinAlertHandler(nc)
	defer h.Close()
	cfg := map[string]interface{}{
		"level": "critical", "message": "{{.DeviceID}} 过热",
		"channels": []interface{}{map[string]interface{}{"type": "sms", "config": map[string]interface{}{
			"service_url": srv.URL, "phone_numbers": []interface{}{"13800000000"}}}},
		"notify": []interface{}{"运维邮件", "ch-2"},
	}
	res, err := h.Execute(context.Background(), model.NewPoint("t", "boiler", 99.0, model.TypeFloat), &Rule{ID: "r", Name: "r"}, cfg)
	if err != nil || !res.Success {
		t.Fatalf("%+v %v", res, err)
	}
	select {
	case body := <-got:
		if body["phone_number"] != "13800000000" || body["message"] != "[CRITICAL] boiler 过热" {
			t.Fatalf("短信内容: %v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("短信渠道应在后台发送")
	}
	msg, err := sub.NextMsg(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var a Alert
	_ = json.Unmarshal(msg.Data, &a)
	if len(a.NotificationChannels) != 2 || a.NotificationChannels[0] != "运维邮件" {
		t.Fatalf("notify 应随告警发布给 Web 告警服务: %+v", a.NotificationChannels)
	}
}
