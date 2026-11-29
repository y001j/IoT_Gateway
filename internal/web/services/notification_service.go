package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/notify"
	"github.com/y001j/iot-gateway/internal/web/models"
)

// notificationService 通知服务实现
type notificationService struct {
	alertService AlertService
	httpClient   *http.Client
	sem          chan struct{} // 同时发送的通知数上限
}

// maxConcurrentNotifications 同时发送的通知数上限
const maxConcurrentNotifications = 8

// NewNotificationService 创建通知服务
func NewNotificationService(alertService AlertService) NotificationService {
	return &notificationService{
		alertService: alertService,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		sem: make(chan struct{}, maxConcurrentNotifications),
	}
}

// explicitChannels 告警指定的通知渠道（规则 alert 动作的 notify，保存在 Data["notify_channels"]）
func explicitChannels(alert *models.Alert) map[string]bool {
	out := map[string]bool{}
	switch v := alert.Data["notify_channels"].(type) {
	case []string:
		for _, s := range v {
			out[s] = true
		}
	case []interface{}:
		for _, e := range v {
			if s, ok := e.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

// selectChannels 选择要发送的渠道：告警指定的渠道（ID 或名称），以及级别达到 min_level 的渠道；
// 告警解决时只发送开启了 notify_resolved 的渠道
func selectChannels(channels []models.NotificationChannel, alert *models.Alert, event string) []models.NotificationChannel {
	explicit := explicitChannels(alert)
	var out []models.NotificationChannel
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		want := explicit[ch.ID] || explicit[ch.Name] ||
			(ch.MinLevel != "" && levelRank(alert.Level) >= levelRank(ch.MinLevel))
		if event == "resolved" && !ch.NotifyResolved {
			want = false
		}
		if want {
			out = append(out, ch)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// NotifyAlert 按渠道配置发送通知，并把每个渠道的结果记录到告警上。event 为 created 或 resolved
func (s *notificationService) NotifyAlert(alert models.Alert, event string) {
	channels, err := s.alertService.DeliveryChannels()
	if err != nil {
		log.Warn().Err(err).Msg("获取通知渠道失败")
		return
	}
	targets := selectChannels(channels, &alert, event)
	if len(targets) == 0 {
		return
	}
	msg := alert
	if event == "resolved" {
		msg.Title = "[已恢复] " + alert.Title
	}
	var wg sync.WaitGroup
	for _, ch := range targets {
		ch := ch
		wg.Add(1)
		s.sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-s.sem }()
			err := s.sendToChannel(&ch, &msg)
			rec := models.NotificationRecord{ChannelID: ch.ID, ChannelName: ch.Name, Event: event, Success: err == nil, SentAt: time.Now()}
			if err != nil {
				rec.Error = err.Error()
				log.Warn().Err(err).Str("alert_id", alert.ID).Str("channel", ch.Name).Str("event", event).Msg("发送告警通知失败")
			} else {
				log.Info().Str("alert_id", alert.ID).Str("channel", ch.Name).Str("event", event).Msg("告警通知已发送")
			}
			s.alertService.RecordNotification(alert.ID, rec)
		}()
	}
	wg.Wait()
}

// SendNotification 发送通知
func (s *notificationService) SendNotification(channelID string, alert *models.Alert) error {
	// 获取通知渠道的完整配置（GetNotificationChannels 返回的敏感字段已打码，不能用于发送）
	channels, err := s.alertService.DeliveryChannels()
	if err != nil {
		return fmt.Errorf("获取通知渠道失败: %w", err)
	}

	var channel *models.NotificationChannel
	for _, ch := range channels {
		if ch.ID == channelID {
			channel = &ch
			break
		}
	}

	if channel == nil {
		return fmt.Errorf("通知渠道 %s 不存在", channelID)
	}

	if !channel.Enabled {
		return fmt.Errorf("通知渠道 %s 已禁用", channelID)
	}
	return s.sendToChannel(channel, alert)
}

// sendToChannel 按渠道类型发送
func (s *notificationService) sendToChannel(channel *models.NotificationChannel, alert *models.Alert) error {
	switch channel.Type {
	case "email":
		return s.sendEmailNotification(channel, alert)
	case "webhook":
		return s.sendWebhookNotification(channel, alert)
	case "sms":
		return s.sendSMSNotification(channel, alert)
	case "slack":
		return s.sendSlackNotification(channel, alert)
	case "dingtalk":
		return s.sendDingTalkNotification(channel, alert)
	default:
		return fmt.Errorf("不支持的通知渠道类型: %s", channel.Type)
	}
}

// sendEmailNotification 发送邮件通知（SMTP 配置见 notify.EmailConfigFromMap，支持 465 端口 SSL 和 STARTTLS）
func (s *notificationService) sendEmailNotification(channel *models.NotificationChannel, alert *models.Alert) error {
	cfg, err := notify.EmailConfigFromMap(channel.Config)
	if err != nil {
		return err
	}
	subject := fmt.Sprintf("[%s] %s", strings.ToUpper(alert.Level), alert.Title)
	return notify.SendEmail(context.Background(), cfg, subject, s.buildEmailBody(alert))
}

// sendWebhookNotification 发送Webhook通知
func (s *notificationService) sendWebhookNotification(channel *models.NotificationChannel, alert *models.Alert) error {
	config := channel.Config

	url, ok := config["url"].(string)
	if !ok || url == "" {
		return fmt.Errorf("Webhook URL未配置")
	}

	method, _ := config["method"].(string)
	if method == "" {
		method = "POST"
	}

	// 构建请求数据
	payload := map[string]interface{}{
		"alert_id":    alert.ID,
		"title":       alert.Title,
		"description": alert.Description,
		"level":       alert.Level,
		"status":      alert.Status,
		"source":      alert.Source,
		"data":        alert.Data,
		"created_at":  alert.CreatedAt,
		"updated_at":  alert.UpdatedAt,
		"webhook_meta": map[string]interface{}{
			"channel_id":   channel.ID,
			"channel_name": channel.Name,
			"sent_at":      time.Now(),
		},
	}

	// 序列化数据
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化Webhook数据失败: %w", err)
	}

	// 创建HTTP请求
	req, err := http.NewRequest(method, url, bytes.NewBuffer(data))
	if err != nil {
		return fmt.Errorf("创建Webhook请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "IoT-Gateway-Alert-Service/1.0")

	// 添加自定义头
	if headers, ok := config["headers"].(map[string]interface{}); ok {
		for key, value := range headers {
			if strValue, ok := value.(string); ok {
				req.Header.Set(key, strValue)
			}
		}
	}

	// 发送请求
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送Webhook请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook响应错误: %d %s", resp.StatusCode, resp.Status)
	}

	log.Info().
		Str("channel_id", channel.ID).
		Str("alert_id", alert.ID).
		Str("url", url).
		Int("status_code", resp.StatusCode).
		Msg("Webhook通知发送成功")

	return nil
}

// sendSMSNotification 通过短信网关发送（配置见 notify.SMSConfigFromMap）
func (s *notificationService) sendSMSNotification(channel *models.NotificationChannel, alert *models.Alert) error {
	cfg, err := notify.SMSConfigFromMap(channel.Config)
	if err != nil {
		return err
	}
	message := fmt.Sprintf("[%s] %s: %s", strings.ToUpper(alert.Level), alert.Title, alert.Description)
	return notify.SendSMS(context.Background(), s.httpClient, cfg, message)
}

// sendSlackNotification 发送Slack通知
func (s *notificationService) sendSlackNotification(channel *models.NotificationChannel, alert *models.Alert) error {
	config := channel.Config

	webhookURL, ok := config["webhook_url"].(string)
	if !ok || webhookURL == "" {
		return fmt.Errorf("Slack Webhook URL未配置")
	}

	// 根据告警级别设置颜色
	color := s.getAlertColor(alert.Level)

	// 构建Slack消息
	slackPayload := map[string]interface{}{
		"text": fmt.Sprintf("告警: %s", alert.Title),
		"attachments": []map[string]interface{}{
			{
				"color": color,
				"title": alert.Title,
				"text":  alert.Description,
				"fields": []map[string]interface{}{
					{"title": "级别", "value": strings.ToUpper(alert.Level), "short": true},
					{"title": "来源", "value": alert.Source, "short": true},
					{"title": "状态", "value": alert.Status, "short": true},
					{"title": "时间", "value": alert.CreatedAt.Format("2006-01-02 15:04:05"), "short": true},
				},
				"footer": "IoT Gateway Alert System",
				"ts":     alert.CreatedAt.Unix(),
			},
		},
	}

	// 序列化数据
	data, err := json.Marshal(slackPayload)
	if err != nil {
		return fmt.Errorf("序列化Slack数据失败: %w", err)
	}

	// 发送请求
	req, err := http.NewRequest("POST", webhookURL, bytes.NewBuffer(data))
	if err != nil {
		return fmt.Errorf("创建Slack请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送Slack请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("Slack响应错误: %d", resp.StatusCode)
	}

	log.Info().
		Str("channel_id", channel.ID).
		Str("alert_id", alert.ID).
		Msg("Slack通知发送成功")

	return nil
}

// sendDingTalkNotification 发送钉钉通知
func (s *notificationService) sendDingTalkNotification(channel *models.NotificationChannel, alert *models.Alert) error {
	config := channel.Config

	webhookURL, ok := config["webhook_url"].(string)
	if !ok || webhookURL == "" {
		return fmt.Errorf("钉钉Webhook URL未配置")
	}

	// 构建钉钉消息
	message := fmt.Sprintf("## %s\n\n**级别**: %s\n\n**描述**: %s\n\n**来源**: %s\n\n**时间**: %s",
		alert.Title,
		strings.ToUpper(alert.Level),
		alert.Description,
		alert.Source,
		alert.CreatedAt.Format("2006-01-02 15:04:05"),
	)

	dingTalkPayload := map[string]interface{}{
		"msgtype": "markdown",
		"markdown": map[string]interface{}{
			"title": fmt.Sprintf("告警: %s", alert.Title),
			"text":  message,
		},
	}

	// 序列化数据
	data, err := json.Marshal(dingTalkPayload)
	if err != nil {
		return fmt.Errorf("序列化钉钉数据失败: %w", err)
	}

	// 发送请求
	req, err := http.NewRequest("POST", webhookURL, bytes.NewBuffer(data))
	if err != nil {
		return fmt.Errorf("创建钉钉请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送钉钉请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("钉钉响应错误: %d", resp.StatusCode)
	}

	log.Info().
		Str("channel_id", channel.ID).
		Str("alert_id", alert.ID).
		Msg("钉钉通知发送成功")

	return nil
}

// TestChannel 测试通知渠道
func (s *notificationService) TestChannel(channelID string) error {
	// 创建测试告警
	testAlert := &models.Alert{
		ID:          "test-alert-" + channelID,
		Title:       "测试告警",
		Description: "这是一条测试告警消息，用于验证通知渠道配置是否正确。",
		Level:       "info",
		Status:      "active",
		Source:      "notification-test",
		Data: map[string]interface{}{
			"test": true,
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	return s.SendNotification(channelID, testAlert)
}

// GetChannels 获取通知渠道列表
func (s *notificationService) GetChannels() ([]models.NotificationChannel, error) {
	return s.alertService.GetNotificationChannels()
}

// buildEmailBody 构建邮件正文
func (s *notificationService) buildEmailBody(alert *models.Alert) string {
	return fmt.Sprintf(`
<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <title>IoT Gateway 告警通知</title>
    <style>
        body { font-family: Arial, sans-serif; margin: 20px; }
        .alert-header { background-color: %s; color: white; padding: 15px; border-radius: 5px; }
        .alert-body { border: 1px solid #ddd; padding: 15px; margin-top: 10px; border-radius: 5px; }
        .alert-field { margin: 10px 0; }
        .alert-label { font-weight: bold; color: #333; }
        .alert-value { margin-left: 10px; }
        .footer { margin-top: 20px; font-size: 12px; color: #666; }
    </style>
</head>
<body>
    <div class="alert-header">
        <h2>IoT Gateway 告警通知</h2>
        <h3>%s</h3>
    </div>
    <div class="alert-body">
        <div class="alert-field">
            <span class="alert-label">级别:</span>
            <span class="alert-value">%s</span>
        </div>
        <div class="alert-field">
            <span class="alert-label">描述:</span>
            <span class="alert-value">%s</span>
        </div>
        <div class="alert-field">
            <span class="alert-label">来源:</span>
            <span class="alert-value">%s</span>
        </div>
        <div class="alert-field">
            <span class="alert-label">状态:</span>
            <span class="alert-value">%s</span>
        </div>
        <div class="alert-field">
            <span class="alert-label">创建时间:</span>
            <span class="alert-value">%s</span>
        </div>
        <div class="alert-field">
            <span class="alert-label">告警ID:</span>
            <span class="alert-value">%s</span>
        </div>
    </div>
    <div class="footer">
        <p>此邮件由 IoT Gateway 告警系统自动发送，请勿回复。</p>
    </div>
</body>
</html>`,
		s.getAlertColor(alert.Level),
		// 告警内容可能来自设备数据，必须转义，防止邮件 HTML 注入
		html.EscapeString(alert.Title),
		html.EscapeString(strings.ToUpper(alert.Level)),
		html.EscapeString(alert.Description),
		html.EscapeString(alert.Source),
		html.EscapeString(alert.Status),
		alert.CreatedAt.Format("2006-01-02 15:04:05"),
		html.EscapeString(alert.ID),
	)
}

// getAlertColor 获取告警级别对应的颜色
func (s *notificationService) getAlertColor(level string) string {
	switch level {
	case "critical":
		return "#d73027"
	case "error":
		return "#fc8d59"
	case "warning":
		return "#fee08b"
	case "info":
		return "#91bfdb"
	default:
		return "#999999"
	}
}
