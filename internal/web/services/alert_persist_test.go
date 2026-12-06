package services

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

func newTestSQLite(t *testing.T) (*SQLiteStore, string) {
	t.Helper()
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "persist-test-pass")
	path := filepath.Join(t.TempDir(), "auth.db")
	st, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return st, path
}

// 告警、通知渠道、告警规则保存到 SQLite，重启后恢复（以前只在内存中，重启全部丢失）
func TestAlertPersistence(t *testing.T) {
	st, path := newTestSQLite(t)
	svc := NewAlertServiceWithStore(nil, st)

	open1, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "高温", Level: "warning", Source: "rule-engine", DedupKey: "rule:r|d1|t"})
	svc.CreateAlert(&models.AlertCreateRequest{Title: "高温", Level: "critical", Source: "rule-engine", DedupKey: "rule:r|d1|t"}) // 合并
	done, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "已处理", Level: "info", Source: "manual"})
	if err := svc.ResolveAlert(done.ID, "u1", "ok"); err != nil {
		t.Fatal(err)
	}
	gone, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "删掉", Level: "info", Source: "manual"})
	if err := svc.DeleteAlert(gone.ID); err != nil {
		t.Fatal(err)
	}
	ch, err := svc.CreateNotificationChannel(&models.NotificationChannelCreateRequest{Name: "邮件", Type: "email", Enabled: true,
		MinLevel: "error", NotifyResolved: true,
		Config: map[string]interface{}{"smtp_host": "smtp.x", "from": "a@x", "to": "b@x", "password": "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Config["password"] != maskedValue {
		t.Fatalf("接口返回的密码应打码: %v", ch.Config)
	}
	rule, _ := svc.CreateAlertRule(&models.AlertRuleCreateRequest{Name: "r1", Level: "warning", Enabled: true,
		Condition: &models.AlertCondition{Type: "threshold", Field: "t", Operator: "gt", Value: 1.0}})
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// 重启
	st2, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	svc2 := NewAlertServiceWithStore(nil, st2)
	defer svc2.Close()

	a, err := svc2.GetAlert(open1.ID)
	if err != nil || a.Occurrences != 2 || a.Level != "critical" || a.Status != "active" {
		t.Fatalf("未解决的告警应恢复（含合并次数）: %+v %v", a, err)
	}
	if r, _ := svc2.GetAlert(done.ID); r == nil || r.Status != "resolved" || r.ResolvedBy != "u1" {
		t.Fatalf("已解决的告警应恢复: %+v", r)
	}
	if _, err := svc2.GetAlert(gone.ID); err == nil {
		t.Fatal("删除的告警不应恢复")
	}
	// 去重索引恢复：同一键再次触发继续合并
	merged, _ := svc2.CreateAlert(&models.AlertCreateRequest{Title: "高温", Level: "warning", Source: "rule-engine", DedupKey: "rule:r|d1|t"})
	if merged.ID != open1.ID || merged.Occurrences != 3 {
		t.Fatalf("重启后应继续合并到原告警: %+v", merged)
	}
	chs, _ := svc2.DeliveryChannels()
	if len(chs) != 1 || chs[0].Config["password"] != "s3cret" || chs[0].MinLevel != "error" || !chs[0].NotifyResolved {
		t.Fatalf("通知渠道应完整恢复: %+v", chs)
	}
	rules, _ := svc2.GetAlertRules()
	if len(rules) != 1 || rules[0].ID != rule.ID {
		t.Fatalf("告警规则应恢复: %+v", rules)
	}
	// 不再生成示例渠道和规则
	if len(chs) != 1 || len(rules) != 1 {
		t.Fatal("不应生成示例数据")
	}
}

func TestAlertEvictionDeletesFromStore(t *testing.T) {
	st, _ := newTestSQLite(t)
	defer st.Close()
	svc := newAlertService(nil, st)
	svc.maxAlerts = 10
	for i := 0; i < 15; i++ {
		svc.CreateAlert(&models.AlertCreateRequest{Title: "x", Level: "info", Source: "manual"})
	}
	svc.Close()
	recs, _ := st.LoadRecords(recordKindAlert, 0)
	if len(recs) != len(svc.alerts) || len(recs) > 10 {
		t.Fatalf("淘汰的告警也应从数据库删除: db=%d mem=%d", len(recs), len(svc.alerts))
	}
}

func TestChannelMaskedUpdateKeepsSecret(t *testing.T) {
	svc := NewAlertService()
	ch, _ := svc.CreateNotificationChannel(&models.NotificationChannelCreateRequest{Name: "sms", Type: "sms", Enabled: true,
		Config: map[string]interface{}{"service_url": "http://x", "api_secret": "abc", "phone_numbers": "1"}})
	lvl := "warning"
	upd, err := svc.UpdateNotificationChannel(ch.ID, &models.NotificationChannelUpdateRequest{Enabled: true, MinLevel: &lvl,
		Config: map[string]interface{}{"service_url": "http://y", "api_secret": maskedValue, "phone_numbers": "1,2"}})
	if err != nil || upd.Config["api_secret"] != maskedValue || upd.MinLevel != "warning" {
		t.Fatalf("%+v %v", upd, err)
	}
	full, _ := svc.DeliveryChannels()
	if full[0].Config["api_secret"] != "abc" || full[0].Config["service_url"] != "http://y" {
		t.Fatalf("打码的字段应沿用原值，其他字段更新: %v", full[0].Config)
	}
	bad := "fatal"
	if _, err := svc.UpdateNotificationChannel(ch.ID, &models.NotificationChannelUpdateRequest{Enabled: true, MinLevel: &bad}); err == nil {
		t.Fatal("无效的 min_level 应报错")
	}
}

// 新告警按 min_level 和告警指定的渠道自动通知；解决时只通知开启了 notify_resolved 的渠道；投递结果记录在告警上
func TestAlertAutoNotification(t *testing.T) {
	var mu sync.Mutex
	calls := map[string][]string{} // 路径 -> 收到的告警标题
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p map[string]interface{}
		_ = json.Unmarshal(body, &p)
		mu.Lock()
		calls[r.URL.Path] = append(calls[r.URL.Path], p["title"].(string))
		mu.Unlock()
		if r.URL.Path == "/fail" {
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	count := func(path string) int { mu.Lock(); defer mu.Unlock(); return len(calls[path]) }

	svc := NewAlertService()
	ns := NewNotificationService(svc)
	svc.SetNotifier(ns)
	mk := func(name, path, minLevel string, resolved, enabled bool) {
		if _, err := svc.CreateNotificationChannel(&models.NotificationChannelCreateRequest{Name: name, Type: "webhook", Enabled: enabled,
			MinLevel: minLevel, NotifyResolved: resolved, Config: map[string]interface{}{"url": srv.URL + path}}); err != nil {
			t.Fatal(err)
		}
	}
	mk("值班", "/oncall", "error", true, true)   // error 及以上自动通知，解决时也通知
	mk("全部", "/all", "info", false, true)      // 所有级别
	mk("手动", "/manual", "", false, true)       // 只在告警指定时发送
	mk("停用", "/off", "info", true, false)      // 已禁用
	mk("故障", "/fail", "critical", false, true) // 发送失败

	warn, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "警告", Level: "warning", Source: "rule-engine",
		Data: map[string]interface{}{"notify_channels": []interface{}{"手动"}}})
	crit, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "严重", Level: "critical", Source: "rule-engine"})
	testutil.WaitFor(t, 3*time.Second, func() bool {
		return count("/all") == 2 && count("/manual") == 1 && count("/oncall") == 1 && count("/fail") == 1
	}, "按级别和指定渠道发送")
	if count("/off") != 0 {
		t.Fatal("禁用的渠道不应发送")
	}

	if err := svc.ResolveAlert(crit.ID, "u", ""); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 3*time.Second, func() bool { return count("/oncall") == 2 }, "解决时通知开启了 notify_resolved 的渠道")
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if calls["/oncall"][1] != "[已恢复] 严重" || len(calls["/all"]) != 2 {
		t.Fatalf("恢复通知: %v", calls)
	}
	mu.Unlock()

	testutil.WaitFor(t, 3*time.Second, func() bool {
		a, _ := svc.GetAlert(crit.ID)
		recs, _ := a.Data["notifications"].([]interface{})
		return len(recs) == 4 // all + oncall + fail（创建）+ oncall（解决）
	}, "投递结果记录在告警上")
	a, _ := svc.GetAlert(crit.ID)
	failed := 0
	for _, r := range a.Data["notifications"].([]interface{}) {
		if rec, ok := r.(models.NotificationRecord); ok && !rec.Success {
			failed++
			if rec.ChannelName != "故障" || rec.Error == "" {
				t.Fatalf("失败记录: %+v", rec)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("应有 1 条失败记录, got %d", failed)
	}
	if w, _ := svc.GetAlert(warn.ID); len(w.Data["notifications"].([]interface{})) == 0 {
		t.Fatal("warning 告警也应有投递记录")
	}

	// 合并到已有告警的重复触发不再通知
	before := count("/all")
	svc.CreateAlert(&models.AlertCreateRequest{Title: "x", Level: "info", Source: "s", DedupKey: "k"})
	svc.CreateAlert(&models.AlertCreateRequest{Title: "x", Level: "info", Source: "s", DedupKey: "k"})
	testutil.WaitFor(t, 3*time.Second, func() bool { return count("/all") == before+1 }, "新告警通知一次")
	time.Sleep(150 * time.Millisecond)
	if count("/all") != before+1 {
		t.Fatal("合并的重复触发不应再次通知")
	}
}

// 测试渠道会真正发送（以前只打印日志并返回成功）
func TestNotificationChannelTestSends(t *testing.T) {
	hits := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits <- struct{}{} }))
	defer srv.Close()
	svc := NewAlertService()
	svc.SetNotifier(NewNotificationService(svc))
	ok, _ := svc.CreateNotificationChannel(&models.NotificationChannelCreateRequest{Name: "ok", Type: "webhook", Enabled: true,
		Config: map[string]interface{}{"url": srv.URL}})
	bad, _ := svc.CreateNotificationChannel(&models.NotificationChannelCreateRequest{Name: "bad", Type: "email", Enabled: true,
		Config: map[string]interface{}{"smtp_host": "127.0.0.1", "smtp_port": float64(1), "from": "a@x", "to": "b@x"}})
	if err := svc.TestNotificationChannel(ok.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hits:
	case <-time.After(time.Second):
		t.Fatal("应实际发送测试通知")
	}
	if err := svc.TestNotificationChannel(bad.ID); err == nil {
		t.Fatal("SMTP 不可达时测试应失败")
	}
}
