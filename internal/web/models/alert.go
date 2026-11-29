package models

import "time"

// Alert 告警信息
type Alert struct {
	ID                  string                 `json:"id"`
	Title               string                 `json:"title"`
	Description         string                 `json:"description"`
	Level               string                 `json:"level"`  // info, warning, error, critical
	Status              string                 `json:"status"` // active, acknowledged, resolved
	Source              string                 `json:"source"` // 告警来源
	Data                map[string]interface{} `json:"data"`   // 告警相关数据
	CreatedAt           time.Time              `json:"created_at"`
	UpdatedAt           time.Time              `json:"updated_at"`
	AcknowledgedAt      *time.Time             `json:"acknowledged_at,omitempty"`
	AcknowledgedBy      string                 `json:"acknowledged_by,omitempty"`
	AcknowledgedComment string                 `json:"acknowledged_comment,omitempty"`
	ResolvedAt          *time.Time             `json:"resolved_at,omitempty"`
	ResolvedBy          string                 `json:"resolved_by,omitempty"`
	ResolvedComment     string                 `json:"resolved_comment,omitempty"`

	// 规则引擎相关字段
	RuleID               string            `json:"rule_id,omitempty"`
	RuleName             string            `json:"rule_name,omitempty"`
	DeviceID             string            `json:"device_id,omitempty"`
	Key                  string            `json:"key,omitempty"`
	Value                interface{}       `json:"value,omitempty"`
	Tags                 map[string]string `json:"tags,omitempty"`
	NotificationChannels []string          `json:"notification_channels,omitempty"`
	Priority             int               `json:"priority,omitempty"`
	AutoResolve          bool              `json:"auto_resolve,omitempty"`

	// 去重：同一来源（如规则/设备/数据点）的告警未解决时再次触发，只累加次数并更新最新内容
	Occurrences    int        `json:"occurrences,omitempty"`      // 触发次数（去重告警从 1 开始）
	LastOccurredAt *time.Time `json:"last_occurred_at,omitempty"` // 最近一次触发时间
}

// AlertListRequest 告警列表请求
type AlertListRequest struct {
	Page      int       `json:"page" form:"page"`
	PageSize  int       `json:"page_size" form:"page_size"`
	Level     string    `json:"level" form:"level"`
	Status    string    `json:"status" form:"status"`
	Source    string    `json:"source" form:"source"`
	Search    string    `json:"search" form:"search"`
	StartTime time.Time `json:"start_time" form:"start_time"`
	EndTime   time.Time `json:"end_time" form:"end_time"`
}

// AlertCreateRequest 创建告警请求
type AlertCreateRequest struct {
	Title       string                 `json:"title" binding:"required"`
	Description string                 `json:"description"`
	Level       string                 `json:"level" binding:"required"`
	Source      string                 `json:"source" binding:"required"`
	Data        map[string]interface{} `json:"data"`

	// DedupKey 非空时，同一键的告警未解决期间不再新建，而是合并到已有告警（仅供内部使用，不从请求解析）
	DedupKey string `json:"-"`
}

// AlertUpdateRequest 更新告警请求
type AlertUpdateRequest struct {
	Title       string                 `json:"title"`
	Description string                 `json:"description"`
	Level       string                 `json:"level"`
	Status      string                 `json:"status"`
	Data        map[string]interface{} `json:"data"`
}

// AlertStats 告警统计
type AlertStats struct {
	Total        int            `json:"total"`
	Active       int            `json:"active"`
	Acknowledged int            `json:"acknowledged"`
	Resolved     int            `json:"resolved"`
	ByLevel      map[string]int `json:"by_level"`
	BySource     map[string]int `json:"by_source"`
	RecentTrends []AlertTrend   `json:"recent_trends"`
}

// AlertTrend 告警趋势
type AlertTrend struct {
	Date  time.Time `json:"date"`
	Count int       `json:"count"`
}

// AlertRule 告警规则
type AlertRule struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Enabled              bool            `json:"enabled"`
	Level                string          `json:"level"`
	Condition            *AlertCondition `json:"condition"`
	NotificationChannels []string        `json:"notification_channels"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

// AlertCondition 告警条件
type AlertCondition struct {
	Type     string      `json:"type"`     // threshold, absence, expression
	Field    string      `json:"field"`    // 字段名
	Operator string      `json:"operator"` // gt, lt, eq, ne, contains, etc.
	Value    interface{} `json:"value"`    // 比较值
}

// AlertRuleCreateRequest 创建告警规则请求
type AlertRuleCreateRequest struct {
	Name                 string          `json:"name" binding:"required"`
	Description          string          `json:"description"`
	Enabled              bool            `json:"enabled"`
	Level                string          `json:"level" binding:"required"`
	Condition            *AlertCondition `json:"condition" binding:"required"`
	NotificationChannels []string        `json:"notification_channels"`
}

// AlertRuleUpdateRequest 更新告警规则请求
type AlertRuleUpdateRequest struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Enabled              bool            `json:"enabled"`
	Level                string          `json:"level"`
	Condition            *AlertCondition `json:"condition"`
	NotificationChannels []string        `json:"notification_channels"`
}

// AlertRuleTestResponse 告警规则测试响应
type AlertRuleTestResponse struct {
	RuleID    string    `json:"rule_id"`
	Triggered bool      `json:"triggered"`
	Message   string    `json:"message"`
	TestedAt  time.Time `json:"tested_at"`
}

// NotificationChannel 通知渠道
type NotificationChannel struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Type    string                 `json:"type"` // email, webhook, sms, slack, dingtalk
	Enabled bool                   `json:"enabled"`
	Config  map[string]interface{} `json:"config"`
	// MinLevel 自动通知的最低告警级别（info/warning/error/critical）：达到该级别的新告警自动发送到此渠道。
	// 为空时不自动发送，只在规则告警的 notify 中指定此渠道时发送
	MinLevel string `json:"min_level,omitempty"`
	// NotifyResolved 告警解决时也发送通知
	NotifyResolved bool      `json:"notify_resolved,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// NotificationRecord 一次通知的投递结果，保存在告警的 Data["notifications"] 中
type NotificationRecord struct {
	ChannelID   string    `json:"channel_id"`
	ChannelName string    `json:"channel_name"`
	Event       string    `json:"event"` // created / resolved
	Success     bool      `json:"success"`
	Error       string    `json:"error,omitempty"`
	SentAt      time.Time `json:"sent_at"`
}

// NotificationChannelCreateRequest 创建通知渠道请求
type NotificationChannelCreateRequest struct {
	Name           string                 `json:"name" binding:"required"`
	Type           string                 `json:"type" binding:"required"`
	Enabled        bool                   `json:"enabled"`
	Config         map[string]interface{} `json:"config"`
	MinLevel       string                 `json:"min_level"`
	NotifyResolved bool                   `json:"notify_resolved"`
}

// NotificationChannelUpdateRequest 更新通知渠道请求
type NotificationChannelUpdateRequest struct {
	Name    string                 `json:"name"`
	Type    string                 `json:"type"`
	Enabled bool                   `json:"enabled"`
	Config  map[string]interface{} `json:"config"` // 值为 "******" 的敏感字段沿用原值
	// 不传时保持原值
	MinLevel       *string `json:"min_level"`
	NotifyResolved *bool   `json:"notify_resolved"`
}
