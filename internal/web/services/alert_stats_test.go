package services

import (
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

func TestAlertStatsCountsByStatusLevelSource(t *testing.T) {
	svc := NewAlertService()
	empty, err := svc.GetAlertStats()
	if err != nil {
		t.Fatal(err)
	}
	if empty.Total != 0 {
		t.Fatalf("新建的告警服务不应包含演示告警: %+v", empty)
	}

	a, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "a", Level: "warning", Source: "rule-engine"})
	b, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "b", Level: "critical", Source: "rule-engine"})
	_, _ = svc.CreateAlert(&models.AlertCreateRequest{Title: "c", Level: "critical", Source: "manual"})
	if err := svc.AcknowledgeAlert(a.ID, "u", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResolveAlert(b.ID, "u", ""); err != nil {
		t.Fatal(err)
	}

	st, err := svc.GetAlertStats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Total != 3 || st.Active != 1 || st.Acknowledged != 1 || st.Resolved != 1 {
		t.Fatalf("状态统计错误: %+v", st)
	}
	if st.ByLevel["critical"] != 2 || st.ByLevel["warning"] != 1 {
		t.Fatalf("级别统计错误: %v", st.ByLevel)
	}
	if st.BySource["rule-engine"] != 2 || st.BySource["manual"] != 1 {
		t.Fatalf("来源统计错误: %v", st.BySource)
	}
	if len(st.RecentTrends) != 7 || st.RecentTrends[6].Count != 3 {
		t.Fatalf("趋势应为真实数据，今天至少 3 条: %+v", st.RecentTrends)
	}
}

func TestRecentAlertTrends(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, loc)
	alerts := map[string]*models.Alert{
		"1": {CreatedAt: now.Add(-time.Hour)},                             // 今天
		"2": {CreatedAt: time.Date(2026, 11, 27, 0, 0, 1, 0, loc)},        // 今天
		"3": {CreatedAt: time.Date(2026, 11, 26, 23, 59, 0, 0, loc)},      // 昨天
		"4": {CreatedAt: time.Date(2026, 11, 21, 0, 0, 0, 0, loc)},        // 7 天窗口第一天
		"5": {CreatedAt: time.Date(2026, 11, 20, 23, 0, 0, 0, loc)},       // 窗口外
		"6": {CreatedAt: time.Date(2026, 11, 26, 16, 30, 0, 0, time.UTC)}, // UTC 16:30 = CST 次日 00:30，算今天
	}
	tr := recentAlertTrends(alerts, now, 7)
	want := []int{1, 0, 0, 0, 0, 1, 3}
	for i, w := range want {
		if tr[i].Count != w {
			t.Fatalf("第 %d 天: got %d want %d (%+v)", i, tr[i].Count, w, tr)
		}
	}
	if !tr[0].Date.Equal(time.Date(2026, 11, 21, 0, 0, 0, 0, loc)) {
		t.Fatalf("起始日期错误: %v", tr[0].Date)
	}
}

// 同一去重键的告警未解决期间只保留一条，重复触发累加次数；解决后再次触发新建告警
func TestAlertDedupMergesUntilResolved(t *testing.T) {
	svc := NewAlertService()
	req := func(level, desc string) *models.AlertCreateRequest {
		return &models.AlertCreateRequest{Title: "高温", Description: desc, Level: level, Source: "rule-engine",
			Data: map[string]interface{}{"value": desc}, DedupKey: "rule:r1|d1|temp"}
	}
	first, _ := svc.CreateAlert(req("warning", "41"))
	if first.Occurrences != 1 {
		t.Fatalf("首次触发次数应为 1: %+v", first)
	}
	second, _ := svc.CreateAlert(req("critical", "42"))
	third, _ := svc.CreateAlert(req("warning", "43"))
	if second.ID != first.ID || third.ID != first.ID || third.Occurrences != 3 {
		t.Fatalf("重复触发应合并到同一告警: %+v %+v %+v", first, second, third)
	}
	if third.Level != "critical" || third.Description != "43" || third.Data["value"] != "43" {
		t.Fatalf("合并后应保留更严重的级别并更新最新内容: %+v", third)
	}
	// 其他设备是不同的告警
	other, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "高温", Level: "warning", Source: "rule-engine", DedupKey: "rule:r1|d2|temp"})
	if other.ID == first.ID {
		t.Fatal("不同去重键不应合并")
	}
	// 确认后仍未解决，继续合并
	_ = svc.AcknowledgeAlert(first.ID, "u", "")
	if a, _ := svc.CreateAlert(req("warning", "44")); a.ID != first.ID || a.Occurrences != 4 {
		t.Fatalf("已确认的告警应继续合并: %+v", a)
	}
	if st, _ := svc.GetAlertStats(); st.Total != 2 {
		t.Fatalf("去重后应只有 2 条告警: %+v", st)
	}
	// 解决后再次触发新建
	_ = svc.ResolveAlert(first.ID, "u", "")
	again, _ := svc.CreateAlert(req("info", "45"))
	if again.ID == first.ID || again.Occurrences != 1 || again.Status != "active" {
		t.Fatalf("解决后再次触发应新建告警: %+v", again)
	}
	// 删除后再次触发也新建
	_ = svc.DeleteAlert(again.ID)
	if a, _ := svc.CreateAlert(req("info", "46")); a.ID == again.ID {
		t.Fatal("删除后再次触发应新建告警")
	}
	// 没有去重键的告警（手动、系统）照旧每次新建
	m1, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "m", Level: "info", Source: "manual"})
	m2, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "m", Level: "info", Source: "manual"})
	if m1.ID == m2.ID || m1.Occurrences != 0 {
		t.Fatalf("无去重键的告警不应合并: %+v %+v", m1, m2)
	}
}

// 告警数超过上限时先淘汰最早的已解决告警
func TestAlertEvictionPrefersResolved(t *testing.T) {
	svc := NewAlertService().(*alertService)
	svc.maxAlerts = 10
	var ids []string
	for i := 0; i < 10; i++ {
		a, _ := svc.CreateAlert(&models.AlertCreateRequest{Title: "a", Level: "info", Source: "manual",
			DedupKey: "k" + string(rune('0'+i))})
		ids = append(ids, a.ID)
		time.Sleep(time.Millisecond) // 保证 UpdatedAt 有先后
	}
	// 解决最新的 3 条：它们虽然最新，也应先于未解决告警被淘汰
	for _, id := range ids[7:] {
		_ = svc.ResolveAlert(id, "u", "")
	}
	_, _ = svc.CreateAlert(&models.AlertCreateRequest{Title: "new", Level: "info", Source: "manual"})
	if n := len(svc.alerts); n != 9 {
		t.Fatalf("超过上限后应淘汰到上限的 90%%: got %d", n)
	}
	for _, id := range ids[7:9] {
		if _, err := svc.GetAlert(id); err == nil {
			t.Fatalf("最早的已解决告警 %s 应被淘汰", id)
		}
	}
	for _, id := range ids[:7] {
		if _, err := svc.GetAlert(id); err != nil {
			t.Fatalf("未解决告警 %s 不应被淘汰", id)
		}
	}
	// 再超出且没有已解决告警时淘汰最早的未解决告警，并清理去重索引
	for i := 0; i < 2; i++ {
		_, _ = svc.CreateAlert(&models.AlertCreateRequest{Title: "x", Level: "info", Source: "manual"})
	}
	if _, err := svc.GetAlert(ids[0]); err == nil {
		t.Fatal("没有已解决告警时应淘汰最早的未解决告警")
	}
	if _, ok := svc.dedupIndex["k0"]; ok {
		t.Fatal("被淘汰告警的去重索引应清理")
	}
}
