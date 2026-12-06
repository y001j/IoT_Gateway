package services

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

// AlertService 告警服务接口
type AlertService interface {
	GetAlerts(req *models.AlertListRequest) ([]models.Alert, int, error)
	GetAlert(id string) (*models.Alert, error)
	CreateAlert(alert *models.AlertCreateRequest) (*models.Alert, error)
	UpdateAlert(id string, req *models.AlertUpdateRequest) (*models.Alert, error)
	DeleteAlert(id string) error
	AcknowledgeAlert(id string, userID string, comment string) error
	ResolveAlert(id string, userID string, comment string) error
	// ResolveByDedupKey 解决去重键对应的未解决告警，返回告警 ID；没有未解决告警时返回空字符串。
	// sourceAlertID 不为空时，只解决 Data["source_alert_id"] 与之相同的告警（迟到的恢复事件不会误解决新告警）
	ResolveByDedupKey(dedupKey, sourceAlertID, userID, comment string) (string, error)
	GetAlertStats() (*models.AlertStats, error)
	GetAlertRules() ([]models.AlertRule, error)
	CreateAlertRule(rule *models.AlertRuleCreateRequest) (*models.AlertRule, error)
	UpdateAlertRule(id string, rule *models.AlertRuleUpdateRequest) (*models.AlertRule, error)
	DeleteAlertRule(id string) error
	TestAlertRule(id string, data map[string]interface{}) (*models.AlertRuleTestResponse, error)
	GetNotificationChannels() ([]models.NotificationChannel, error)
	CreateNotificationChannel(channel *models.NotificationChannelCreateRequest) (*models.NotificationChannel, error)
	UpdateNotificationChannel(id string, channel *models.NotificationChannelUpdateRequest) (*models.NotificationChannel, error)
	DeleteNotificationChannel(id string) error
	TestNotificationChannel(id string) error
	// DeliveryChannels 返回通知渠道的完整配置（包括密码等敏感字段），只供发送通知使用，不要返回给 API
	DeliveryChannels() ([]models.NotificationChannel, error)
	// SetNotifier 设置通知发送器：新告警和告警解决时按渠道配置发送通知
	SetNotifier(n AlertNotifier)
	// RecordNotification 记录一次通知的投递结果（保存在告警的 Data["notifications"] 中）
	RecordNotification(alertID string, rec models.NotificationRecord)
	// Close 把未保存的告警写入数据库并停止后台协程
	Close() error
}

// AlertNotifier 告警通知发送器（notificationService 实现）
type AlertNotifier interface {
	// NotifyAlert 发送通知，event 为 created 或 resolved
	NotifyAlert(alert models.Alert, event string)
	TestChannel(channelID string) error
}

// alertService 告警服务实现
type alertService struct {
	alerts               map[string]*models.Alert
	alertRules           map[string]*models.AlertRule
	notificationChannels map[string]*models.NotificationChannel
	mu                   sync.RWMutex      // 添加读写锁保护
	alertSubscriber      *AlertSubscriber  // NATS告警订阅器
	idCounter            int64             // ID计数器，确保唯一性
	natsConn             *nats.Conn        // 告警变更事件发布到 FrontendAlertSubject，WebSocket 转发给前端
	dedupIndex           map[string]string // 去重键 -> 未解决告警 ID
	maxAlerts            int               // 本地告警数量上限，超出时先淘汰最早的已解决告警

	// 持久化：告警批量延迟写入，通知渠道和告警规则立即写入
	store     AlertRecordStore
	dirty     map[string]bool // 待写入的告警 ID -> 是否删除
	flushCh   chan struct{}
	flushStop chan struct{}
	flushDone chan struct{}
	closeOnce sync.Once

	notifier AlertNotifier
}

// defaultMaxAlerts 内存中最多保留的告警数（告警存储在内存里，以前没有上限，规则频繁触发时内存持续增长）
const defaultMaxAlerts = 10000

// levelRank 告警级别的严重程度，合并告警时保留更严重的级别
func levelRank(level string) int {
	switch level {
	case "critical":
		return 4
	case "error":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	}
	return 0
}

// FrontendAlertSubject 告警创建/更新/解决/删除事件的主题，WebSocket 处理器订阅后推送给前端刷新列表和统计
const FrontendAlertSubject = "iot.frontend.alerts"

// publishAlertEvent 发布告警变更事件（eventType: alert_created/alert_updated/alert_resolved/alert_deleted）。
// 所有来源（规则引擎、系统指标、手动）的告警都经过告警服务，在这里统一发布，前端才能及时刷新统计
func (s *alertService) publishAlertEvent(eventType, alertID string, alert *models.Alert) {
	if s.natsConn == nil {
		return
	}
	ev := map[string]interface{}{
		"type":      eventType,
		"alert_id":  alertID,
		"timestamp": time.Now(),
	}
	if alert != nil {
		cp := *alert
		ev["alert"] = &cp
	}
	data, err := json.Marshal(ev)
	if err != nil {
		log.Warn().Err(err).Msg("序列化告警事件失败")
		return
	}
	if err := s.natsConn.Publish(FrontendAlertSubject, data); err != nil {
		log.Warn().Err(err).Msg("发布告警事件失败")
	}
}

// NewAlertService 创建告警服务（不持久化，不订阅 NATS）
func NewAlertService() AlertService {
	return newAlertService(nil, nil)
}

// NewAlertServiceWithNATS 创建带 NATS 连接的告警服务（不持久化）
func NewAlertServiceWithNATS(natsConn *nats.Conn) AlertService {
	return newAlertService(natsConn, nil)
}

// NewAlertServiceWithStore 创建告警服务：store 不为 nil 时告警、通知渠道、告警规则保存到数据库，启动时加载
func NewAlertServiceWithStore(natsConn *nats.Conn, store AlertRecordStore) AlertService {
	return newAlertService(natsConn, store)
}

func newAlertService(natsConn *nats.Conn, store AlertRecordStore) *alertService {
	s := &alertService{
		alerts:               make(map[string]*models.Alert),
		alertRules:           make(map[string]*models.AlertRule),
		notificationChannels: make(map[string]*models.NotificationChannel),
		natsConn:             natsConn,
		dedupIndex:           make(map[string]string),
		maxAlerts:            defaultMaxAlerts,
		store:                store,
		dirty:                make(map[string]bool),
	}
	// 以前启动时写入两个指向 example.com 的示例通知渠道和两条示例告警规则，现在不再生成
	s.loadFromStore()
	if store != nil {
		s.flushCh = make(chan struct{}, 1)
		s.flushStop = make(chan struct{})
		s.flushDone = make(chan struct{})
		go s.flushLoop()
	}
	if natsConn != nil {
		s.alertSubscriber = NewAlertSubscriber(natsConn)
		if err := s.alertSubscriber.Start(); err != nil {
			log.Error().Err(err).Msg("Failed to start alert subscriber")
		}
	}
	return s
}

// SetNotifier 实现 AlertService
func (s *alertService) SetNotifier(n AlertNotifier) {
	s.mu.Lock()
	s.notifier = n
	s.mu.Unlock()
}

// notifyLocked 在后台发送通知（调用方持有锁；发送器会再次读取告警服务，必须异步调用）
func (s *alertService) notifyLocked(alert *models.Alert, event string) {
	if s.notifier == nil || alert == nil {
		return
	}
	cp := *alert
	n := s.notifier
	go n.NotifyAlert(cp, event)
}

// maxNotificationRecords 每条告警最多保留的通知记录数
const maxNotificationRecords = 20

// RecordNotification 实现 AlertService
func (s *alertService) RecordNotification(alertID string, rec models.NotificationRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.alerts[alertID]
	if !ok {
		return
	}
	var list []interface{}
	if existing, ok := a.Data["notifications"].([]interface{}); ok {
		list = existing
	}
	list = append(list, rec)
	if len(list) > maxNotificationRecords {
		list = list[len(list)-maxNotificationRecords:]
	}
	data := make(map[string]interface{}, len(a.Data)+1)
	for k, v := range a.Data {
		data[k] = v
	}
	data["notifications"] = list
	a.Data = data
	s.markDirtyLocked(a.ID, false)
	s.publishAlertEvent("alert_updated", a.ID, a)
}

// GetAlerts 获取告警列表
func (s *alertService) GetAlerts(req *models.AlertListRequest) ([]models.Alert, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	alerts := make([]models.Alert, 0)

	// 合并本地告警和规则引擎告警
	allAlerts := make(map[string]*models.Alert)

	// 添加本地告警
	for id, alert := range s.alerts {
		allAlerts[id] = alert
	}

	// 添加规则引擎告警
	if s.alertSubscriber != nil {
		ruleAlerts := s.alertSubscriber.GetAlertStore().GetAlerts()
		for _, alert := range ruleAlerts {
			allAlerts[alert.ID] = alert
		}
	}

	// 应用过滤器
	for _, alert := range allAlerts {
		if req.Level != "" && alert.Level != req.Level {
			continue
		}

		if req.Status != "" && alert.Status != req.Status {
			continue
		}

		if req.Source != "" && alert.Source != req.Source {
			continue
		}

		if req.Search != "" {
			searchTerm := strings.ToLower(req.Search)
			if !strings.Contains(strings.ToLower(alert.Title), searchTerm) &&
				!strings.Contains(strings.ToLower(alert.Description), searchTerm) {
				continue
			}
		}

		// 时间范围过滤
		if !req.StartTime.IsZero() && alert.CreatedAt.Before(req.StartTime) {
			continue
		}

		if !req.EndTime.IsZero() && alert.CreatedAt.After(req.EndTime) {
			continue
		}

		alerts = append(alerts, *alert)
	}

	// 排序
	sort.Slice(alerts, func(i, j int) bool {
		return alerts[i].CreatedAt.After(alerts[j].CreatedAt)
	})

	// 分页
	total := len(alerts)
	start := (req.Page - 1) * req.PageSize
	end := start + req.PageSize

	if start >= total {
		return []models.Alert{}, total, nil
	}
	if end > total {
		end = total
	}

	return alerts[start:end], total, nil
}

// GetAlert 获取单个告警
func (s *alertService) GetAlert(id string) (*models.Alert, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// 先从本地告警查找。返回副本：以前返回内部指针，调用方在锁外读取时与 Resolve/Update 存在数据竞争
	if alert, exists := s.alerts[id]; exists {
		cp := *alert
		return &cp, nil
	}

	// 再从规则引擎告警查找
	if s.alertSubscriber != nil {
		if alert, exists := s.alertSubscriber.GetAlertStore().GetAlert(id); exists {
			return alert, nil
		}
	}

	return nil, fmt.Errorf("告警未找到: %s", id)
}

// CreateAlert 创建告警
func (s *alertService) CreateAlert(req *models.AlertCreateRequest) (*models.Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 去重：同一键的告警尚未解决时合并到已有告警，不再新建（以前规则每次触发都新建一条，告警数持续增长）
	if req.DedupKey != "" {
		if id, ok := s.dedupIndex[req.DedupKey]; ok {
			if existing, ok := s.alerts[id]; ok && existing.Status != "resolved" {
				now := time.Now()
				existing.Occurrences++
				existing.LastOccurredAt = &now
				existing.UpdatedAt = now
				existing.Description = req.Description
				// 数据更新为最新一次，但保留去重键和通知记录（以前整个覆盖，去重键丢失后
				// 解决告警时清理不了索引，重启后也无法恢复合并）
				merged := withDedupKey(req.Data, req.DedupKey)
				if recs, ok := existing.Data["notifications"]; ok {
					merged["notifications"] = recs
				}
				existing.Data = merged
				if levelRank(req.Level) > levelRank(existing.Level) {
					existing.Level = req.Level
				}
				s.markDirtyLocked(existing.ID, false)
				s.publishAlertEvent("alert_updated", existing.ID, existing)
				cp := *existing
				return &cp, nil
			}
			delete(s.dedupIndex, req.DedupKey)
		}
	}

	// 使用计数器确保ID唯一性，避免纳秒时间戳冲突
	s.idCounter++
	alert := &models.Alert{
		ID:          fmt.Sprintf("alert-%d-%d", time.Now().UnixNano(), s.idCounter),
		Title:       req.Title,
		Description: req.Description,
		Level:       req.Level,
		Status:      "active",
		Source:      req.Source,
		Data:        req.Data,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	if req.DedupKey != "" {
		now := alert.CreatedAt
		alert.Occurrences = 1
		alert.LastOccurredAt = &now
		alert.Data = withDedupKey(alert.Data, req.DedupKey)
		s.dedupIndex[req.DedupKey] = alert.ID
	}
	s.alerts[alert.ID] = alert
	s.markDirtyLocked(alert.ID, false)
	s.evictLocked()
	log.Info().
		Str("alert_id", alert.ID).
		Str("level", alert.Level).
		Str("source", alert.Source).
		Str("title", alert.Title).
		Msg("Alert created successfully")
	s.publishAlertEvent("alert_created", alert.ID, alert)
	s.notifyLocked(alert, "created")

	cp := *alert
	return &cp, nil
}

// UpdateAlert 更新告警
func (s *alertService) UpdateAlert(id string, req *models.AlertUpdateRequest) (*models.Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	alert, exists := s.alerts[id]
	if !exists {
		return nil, fmt.Errorf("告警未找到: %s", id)
	}

	if req.Title != "" {
		alert.Title = req.Title
	}
	if req.Description != "" {
		alert.Description = req.Description
	}
	if req.Level != "" {
		alert.Level = req.Level
	}
	if req.Status != "" {
		alert.Status = req.Status
	}
	if req.Data != nil {
		alert.Data = req.Data
	}

	alert.UpdatedAt = time.Now()
	s.markDirtyLocked(alert.ID, false)
	s.publishAlertEvent("alert_updated", alert.ID, alert)
	cp := *alert
	return &cp, nil
}

// DeleteAlert 删除告警
func (s *alertService) DeleteAlert(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.alerts[id]; !exists {
		return fmt.Errorf("告警未找到: %s", id)
	}
	s.dropDedupLocked(s.alerts[id])
	delete(s.alerts, id)
	s.markDirtyLocked(id, true)
	s.publishAlertEvent("alert_deleted", id, nil)
	return nil
}

// AcknowledgeAlert 确认告警
func (s *alertService) AcknowledgeAlert(id string, userID string, comment string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 先检查本地告警
	if alert, exists := s.alerts[id]; exists {
		now := time.Now()
		alert.Status = "acknowledged"
		alert.AcknowledgedAt = &now
		alert.AcknowledgedBy = userID
		alert.AcknowledgedComment = comment
		alert.UpdatedAt = now
		s.markDirtyLocked(id, false)
		s.publishAlertEvent("alert_updated", id, alert)
		return nil
	}

	// 检查规则引擎告警
	if s.alertSubscriber != nil {
		if alert, exists := s.alertSubscriber.GetAlertStore().GetAlert(id); exists {
			now := time.Now()
			alert.Status = "acknowledged"
			alert.AcknowledgedAt = &now
			alert.AcknowledgedBy = userID
			alert.AcknowledgedComment = comment
			alert.UpdatedAt = now
			s.alertSubscriber.GetAlertStore().UpdateAlert(alert)
			s.publishAlertEvent("alert_updated", id, alert)
			return nil
		}
	}

	return fmt.Errorf("告警未找到: %s", id)
}

// ResolveAlert 解决告警
func (s *alertService) ResolveAlert(id string, userID string, comment string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 先检查本地告警
	if alert, exists := s.alerts[id]; exists {
		now := time.Now()
		alert.Status = "resolved"
		alert.ResolvedAt = &now
		alert.ResolvedBy = userID
		alert.ResolvedComment = comment
		alert.UpdatedAt = now
		s.dropDedupLocked(alert) // 解决后再次触发应新建告警
		s.markDirtyLocked(id, false)
		s.publishAlertEvent("alert_resolved", id, alert)
		s.notifyLocked(alert, "resolved")
		return nil
	}

	// 检查规则引擎告警
	if s.alertSubscriber != nil {
		if alert, exists := s.alertSubscriber.GetAlertStore().GetAlert(id); exists {
			now := time.Now()
			alert.Status = "resolved"
			alert.ResolvedAt = &now
			alert.ResolvedBy = userID
			alert.ResolvedComment = comment
			alert.UpdatedAt = now
			s.alertSubscriber.GetAlertStore().UpdateAlert(alert)
			s.publishAlertEvent("alert_resolved", id, alert)
			return nil
		}
	}

	return fmt.Errorf("告警未找到: %s", id)
}

// ResolveByDedupKey 解决去重键对应的未解决告警（规则引擎发布恢复事件时调用）
func (s *alertService) ResolveByDedupKey(dedupKey, sourceAlertID, userID, comment string) (string, error) {
	s.mu.RLock()
	id, ok := s.dedupIndex[dedupKey]
	if ok && sourceAlertID != "" {
		if a := s.alerts[id]; a == nil || a.Data["source_alert_id"] != sourceAlertID {
			ok = false
		}
	}
	s.mu.RUnlock()
	if !ok {
		return "", nil
	}
	if err := s.ResolveAlert(id, userID, comment); err != nil {
		return "", err
	}
	return id, nil
}

// dedupKeyField 去重键保存在告警 Data 中的字段名（删除/解决/淘汰时据此清理索引）
const dedupKeyField = "dedup_key"

func withDedupKey(data map[string]interface{}, key string) map[string]interface{} {
	out := make(map[string]interface{}, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	out[dedupKeyField] = key
	return out
}

// dropDedupLocked 告警解决或删除时移除其去重索引（调用方持有写锁）
func (s *alertService) dropDedupLocked(alert *models.Alert) {
	if alert == nil || alert.Data == nil {
		return
	}
	key, _ := alert.Data[dedupKeyField].(string)
	if key != "" && s.dedupIndex[key] == alert.ID {
		delete(s.dedupIndex, key)
	}
}

// evictLocked 告警数超过上限时淘汰到上限的 90%：先淘汰最早的已解决告警，仍超出时再淘汰最早的未解决告警
// （调用方持有写锁）。一次淘汰一批，避免每次新建告警都扫描全部告警
func (s *alertService) evictLocked() {
	if s.maxAlerts <= 0 || len(s.alerts) <= s.maxAlerts {
		return
	}
	target := s.maxAlerts * 9 / 10
	list := make([]*models.Alert, 0, len(s.alerts))
	for _, a := range s.alerts {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		ri, rj := list[i].Status == "resolved", list[j].Status == "resolved"
		if ri != rj {
			return ri // 已解决的排在前面，先淘汰
		}
		return list[i].UpdatedAt.Before(list[j].UpdatedAt)
	})
	removed := 0
	for _, a := range list {
		if len(s.alerts) <= target {
			break
		}
		s.dropDedupLocked(a)
		delete(s.alerts, a.ID)
		s.markDirtyLocked(a.ID, true)
		removed++
	}
	log.Warn().Int("removed", removed).Int("remaining", len(s.alerts)).Int("max", s.maxAlerts).
		Msg("告警数量超过上限，已淘汰最早的告警")
}

// GetAlertStats 获取告警统计（修复版本，提高准确性）
func (s *alertService) GetAlertStats() (*models.AlertStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stats := &models.AlertStats{
		Total:        0,
		Active:       0,
		Acknowledged: 0,
		Resolved:     0,
		ByLevel: map[string]int{
			"debug":    0,
			"info":     0,
			"warning":  0,
			"error":    0,
			"critical": 0,
		},
		BySource:     make(map[string]int),
		RecentTrends: []models.AlertTrend{},
	}

	// 合并本地告警和规则引擎告警
	allAlerts := make(map[string]*models.Alert)

	// 添加本地告警（带调试日志）
	localCount := 0
	for id, alert := range s.alerts {
		allAlerts[id] = alert
		localCount++
	}

	// 添加规则引擎告警（带调试日志和错误处理）
	ruleEngineCount := 0
	if s.alertSubscriber != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Error().Interface("panic", r).Msg("Panic occurred while getting rule engine alerts")
				}
			}()

			ruleAlerts := s.alertSubscriber.GetAlertStore().GetAlerts()
			for _, alert := range ruleAlerts {
				// 避免重复ID的告警被覆盖
				if _, exists := allAlerts[alert.ID]; !exists {
					allAlerts[alert.ID] = alert
					ruleEngineCount++
				} else {
					log.Warn().
						Str("alert_id", alert.ID).
						Msg("Duplicate alert ID found, skipping rule engine alert")
				}
			}
		}()
	} else {
		log.Debug().Msg("Alert subscriber is nil, rule engine alerts not included in stats")
	}

	log.Debug().
		Int("local_alerts", localCount).
		Int("rule_engine_alerts", ruleEngineCount).
		Int("total_unique_alerts", len(allAlerts)).
		Msg("Alert stats data sources")

	// 统计总数和状态
	for id, alert := range allAlerts {
		stats.Total++

		// 状态统计
		switch alert.Status {
		case "active":
			stats.Active++
		case "acknowledged":
			stats.Acknowledged++
		case "resolved":
			stats.Resolved++
		default:
			log.Warn().
				Str("alert_id", id).
				Str("unknown_status", alert.Status).
				Msg("Unknown alert status encountered")
			stats.Active++ // 默认作为活跃告警处理
		}

		// 按级别统计（改进处理，支持所有级别）
		if _, exists := stats.ByLevel[alert.Level]; exists {
			stats.ByLevel[alert.Level]++
		} else {
			// 处理未预定义的级别
			stats.ByLevel[alert.Level] = 1
			log.Debug().
				Str("alert_id", id).
				Str("new_level", alert.Level).
				Msg("New alert level encountered")
		}

		// 按来源统计
		stats.BySource[alert.Source]++

		// 调试日志：记录每个告警的详细信息
		log.Debug().
			Str("alert_id", id).
			Str("level", alert.Level).
			Str("status", alert.Status).
			Str("source", alert.Source).
			Str("title", alert.Title).
			Msg("Alert included in statistics")
	}

	// 最近 7 天每天新增的告警数（按创建时间，本地时区自然日）
	stats.RecentTrends = recentAlertTrends(allAlerts, time.Now(), 7)

	// 记录最终统计结果
	log.Info().
		Int("total", stats.Total).
		Int("active", stats.Active).
		Int("acknowledged", stats.Acknowledged).
		Int("resolved", stats.Resolved).
		Interface("by_level", stats.ByLevel).
		Interface("by_source", stats.BySource).
		Msg("Alert statistics calculated")

	return stats, nil
}

// recentAlertTrends 统计最近 days 天（含今天）每天创建的告警数，按日期升序
func recentAlertTrends(alerts map[string]*models.Alert, now time.Time, days int) []models.AlertTrend {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	trends := make([]models.AlertTrend, days)
	for i := range trends {
		trends[i].Date = today.AddDate(0, 0, i-days+1)
	}
	start := trends[0].Date
	for _, alert := range alerts {
		created := alert.CreatedAt.In(now.Location())
		if created.Before(start) {
			continue
		}
		d := time.Date(created.Year(), created.Month(), created.Day(), 0, 0, 0, 0, now.Location())
		idx := int(d.Sub(start).Hours()/24 + 0.5) // 夏令时日长不是 24 小时，四舍五入
		if idx >= 0 && idx < days {
			trends[idx].Count++
		}
	}
	return trends
}

// GetAlertRules 获取告警规则列表
func (s *alertService) GetAlertRules() ([]models.AlertRule, error) {
	s.mu.RLock()
	rules := make([]models.AlertRule, 0, len(s.alertRules))
	for _, rule := range s.alertRules {
		rules = append(rules, *rule)
	}
	s.mu.RUnlock()

	sort.Slice(rules, func(i, j int) bool {
		return rules[i].CreatedAt.After(rules[j].CreatedAt)
	})

	return rules, nil
}

// CreateAlertRule 创建告警规则
func (s *alertService) CreateAlertRule(req *models.AlertRuleCreateRequest) (*models.AlertRule, error) {
	rule := &models.AlertRule{
		ID:                   newID("rule"),
		Name:                 req.Name,
		Description:          req.Description,
		Enabled:              req.Enabled,
		Level:                req.Level,
		Condition:            req.Condition,
		NotificationChannels: req.NotificationChannels,
		CreatedAt:            time.Now(),
		UpdatedAt:            time.Now(),
	}
	if err := s.saveConfigRecord(recordKindAlertRule, rule.ID, rule); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.alertRules[rule.ID] = rule
	s.mu.Unlock()
	cp := *rule
	return &cp, nil
}

// UpdateAlertRule 更新告警规则
func (s *alertService) UpdateAlertRule(id string, req *models.AlertRuleUpdateRequest) (*models.AlertRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.alertRules[id]
	if !exists {
		return nil, fmt.Errorf("告警规则未找到: %s", id)
	}
	rule := *existing
	if req.Name != "" {
		rule.Name = req.Name
	}
	if req.Description != "" {
		rule.Description = req.Description
	}
	rule.Enabled = req.Enabled
	if req.Level != "" {
		rule.Level = req.Level
	}
	if req.Condition != nil {
		rule.Condition = req.Condition
	}
	if req.NotificationChannels != nil {
		rule.NotificationChannels = req.NotificationChannels
	}
	rule.UpdatedAt = time.Now()
	if err := s.saveConfigRecord(recordKindAlertRule, id, &rule); err != nil {
		return nil, err
	}
	s.alertRules[id] = &rule
	cp := rule
	return &cp, nil
}

// DeleteAlertRule 删除告警规则
func (s *alertService) DeleteAlertRule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.alertRules[id]; !exists {
		return fmt.Errorf("告警规则未找到: %s", id)
	}
	if err := s.saveConfigRecord(recordKindAlertRule, id, nil); err != nil {
		return err
	}
	delete(s.alertRules, id)
	return nil
}

// TestAlertRule 测试告警规则
func (s *alertService) TestAlertRule(id string, data map[string]interface{}) (*models.AlertRuleTestResponse, error) {
	s.mu.RLock()
	rule, exists := s.alertRules[id]
	s.mu.RUnlock()
	if !exists {
		return nil, fmt.Errorf("告警规则未找到: %s", id)
	}

	response := &models.AlertRuleTestResponse{
		RuleID:    id,
		Triggered: false,
		Message:   "",
		TestedAt:  time.Now(),
	}

	// 简化的规则测试逻辑
	condition := rule.Condition
	if fieldValue, exists := data[condition.Field]; exists {
		switch condition.Operator {
		case "gt":
			if fv, ok := fieldValue.(float64); ok {
				if cv, ok := condition.Value.(float64); ok {
					if fv > cv {
						response.Triggered = true
						response.Message = fmt.Sprintf("字段 %s 的值 %.2f 大于阈值 %.2f", condition.Field, fv, cv)
					}
				}
			}
		case "lt":
			if fv, ok := fieldValue.(float64); ok {
				if cv, ok := condition.Value.(float64); ok {
					if fv < cv {
						response.Triggered = true
						response.Message = fmt.Sprintf("字段 %s 的值 %.2f 小于阈值 %.2f", condition.Field, fv, cv)
					}
				}
			}
		case "eq":
			if fmt.Sprintf("%v", fieldValue) == fmt.Sprintf("%v", condition.Value) {
				response.Triggered = true
				response.Message = fmt.Sprintf("字段 %s 的值 %v 等于 %v", condition.Field, fieldValue, condition.Value)
			}
		}
	}

	if !response.Triggered {
		response.Message = "规则条件未满足，不会触发告警"
	}

	return response, nil
}

// notificationChannelTypes 支持的通知渠道类型
var notificationChannelTypes = map[string]bool{"email": true, "webhook": true, "sms": true, "slack": true, "dingtalk": true}

// maskedValue 敏感字段在 API 中的占位值；更新时传回该值表示沿用原值
const maskedValue = "******"

func isSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"password", "secret", "token", "api_key", "apikey", "access_key"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// maskChannel 返回隐藏了敏感字段的副本（通知渠道接口仅限管理员，但密码也不应原样返回给浏览器）
func maskChannel(c *models.NotificationChannel) models.NotificationChannel {
	cp := *c
	cp.Config = make(map[string]interface{}, len(c.Config))
	for k, v := range c.Config {
		if s, ok := v.(string); ok && s != "" && isSecretKey(k) {
			v = maskedValue
		}
		cp.Config[k] = v
	}
	return cp
}

func validateChannelSettings(typ, minLevel string) error {
	if !notificationChannelTypes[typ] {
		return fmt.Errorf("不支持的通知渠道类型: %s（可选 email、webhook、sms、slack、dingtalk）", typ)
	}
	if minLevel != "" && levelRank(minLevel) == 0 {
		return fmt.Errorf("min_level 无效: %s（可选 info、warning、error、critical）", minLevel)
	}
	return nil
}

// GetNotificationChannels 获取通知渠道列表（敏感字段打码）
func (s *alertService) GetNotificationChannels() ([]models.NotificationChannel, error) {
	s.mu.RLock()
	channels := make([]models.NotificationChannel, 0, len(s.notificationChannels))
	for _, channel := range s.notificationChannels {
		channels = append(channels, maskChannel(channel))
	}
	s.mu.RUnlock()
	sort.Slice(channels, func(i, j int) bool { return channels[i].CreatedAt.Before(channels[j].CreatedAt) })
	return channels, nil
}

// DeliveryChannels 实现 AlertService
func (s *alertService) DeliveryChannels() ([]models.NotificationChannel, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	channels := make([]models.NotificationChannel, 0, len(s.notificationChannels))
	for _, c := range s.notificationChannels {
		channels = append(channels, *c)
	}
	return channels, nil
}

// CreateNotificationChannel 创建通知渠道
func (s *alertService) CreateNotificationChannel(req *models.NotificationChannelCreateRequest) (*models.NotificationChannel, error) {
	if err := validateChannelSettings(req.Type, req.MinLevel); err != nil {
		return nil, err
	}
	now := time.Now()
	channel := &models.NotificationChannel{
		ID:             newID("channel"),
		Name:           req.Name,
		Type:           req.Type,
		Enabled:        req.Enabled,
		Config:         req.Config,
		MinLevel:       req.MinLevel,
		NotifyResolved: req.NotifyResolved,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if channel.Config == nil {
		channel.Config = map[string]interface{}{}
	}
	if err := s.saveConfigRecord(recordKindChannel, channel.ID, channel); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.notificationChannels[channel.ID] = channel
	s.mu.Unlock()
	masked := maskChannel(channel)
	return &masked, nil
}

// UpdateNotificationChannel 更新通知渠道
func (s *alertService) UpdateNotificationChannel(id string, req *models.NotificationChannelUpdateRequest) (*models.NotificationChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.notificationChannels[id]
	if !exists {
		return nil, fmt.Errorf("通知渠道未找到: %s", id)
	}
	channel := *existing
	if req.Name != "" {
		channel.Name = req.Name
	}
	if req.Type != "" {
		channel.Type = req.Type
	}
	channel.Enabled = req.Enabled
	if req.Config != nil {
		cfg := make(map[string]interface{}, len(req.Config))
		for k, v := range req.Config {
			if v == maskedValue { // 打码的敏感字段沿用原值
				v = existing.Config[k]
			}
			cfg[k] = v
		}
		channel.Config = cfg
	}
	if req.MinLevel != nil {
		channel.MinLevel = *req.MinLevel
	}
	if req.NotifyResolved != nil {
		channel.NotifyResolved = *req.NotifyResolved
	}
	if err := validateChannelSettings(channel.Type, channel.MinLevel); err != nil {
		return nil, err
	}
	channel.UpdatedAt = time.Now()
	if err := s.saveConfigRecord(recordKindChannel, id, &channel); err != nil {
		return nil, err
	}
	s.notificationChannels[id] = &channel
	masked := maskChannel(&channel)
	return &masked, nil
}

// DeleteNotificationChannel 删除通知渠道
func (s *alertService) DeleteNotificationChannel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.notificationChannels[id]; !exists {
		return fmt.Errorf("通知渠道未找到: %s", id)
	}
	if err := s.saveConfigRecord(recordKindChannel, id, nil); err != nil {
		return err
	}
	delete(s.notificationChannels, id)
	return nil
}

// TestNotificationChannel 向渠道发送一条测试通知（以前只打印日志并返回成功，配置错误也显示"测试成功"）
func (s *alertService) TestNotificationChannel(id string) error {
	s.mu.RLock()
	_, exists := s.notificationChannels[id]
	n := s.notifier
	s.mu.RUnlock()
	if !exists {
		return fmt.Errorf("通知渠道未找到: %s", id)
	}
	if n == nil {
		return fmt.Errorf("通知服务未启用")
	}
	return n.TestChannel(id)
}
