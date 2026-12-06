package rules

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/internal/model"
)

// AlertResolvedSubject 告警恢复事件的主题（配置了 resolve_on_recover 的告警在条件不再成立时发布）
const AlertResolvedSubject = "iot.alerts.resolved"

// alertStateIdleTTL 有状态告警多久没有收到数据就清理（规则删除或设备下线后不再留在内存里）
const alertStateIdleTTL = 24 * time.Hour

// NewBuiltinAlertHandler 创建内置告警处理器
func NewBuiltinAlertHandler(nc *nats.Conn) *BuiltinAlertHandler {
	h := &BuiltinAlertHandler{
		natsConn:    nc,
		evaluator:   NewEvaluator(),
		throttleMap: make(map[string]time.Time),
		states:      make(map[string]*alertState),
		stopCh:      make(chan struct{}),
	}
	go h.cleanupLoop()
	return h
}

// alertSpec 解析后的告警动作配置
type alertSpec struct {
	level            string
	message          string
	throttle         time.Duration
	forDur           time.Duration
	resolveOnRecover bool
	cond             *Condition
	channels         []ChannelConfig // 规则引擎直接发送的渠道（console/webhook/nats/email/sms）
	notify           []string        // Web 告警服务发送的通知渠道（ID 或名称）
}

// stateful 配置了 for 或 resolve_on_recover 时，告警按"异常→恢复"的状态变化触发
func (s *alertSpec) stateful() bool { return s.forDur > 0 || s.resolveOnRecover }

// alertSpecEntry 缓存条目。保存配置 map 本身的引用：条目存在期间 map 不会被回收，地址不会被别的 map 复用
type alertSpecEntry struct {
	cfg  map[string]interface{}
	spec *alertSpec
	err  error
}

// spec 返回配置对应的告警参数（按配置 map 缓存，避免每次告警都解析条件）
func (h *BuiltinAlertHandler) spec(config map[string]interface{}) (*alertSpec, error) {
	if config == nil {
		return parseAlertSpec(nil)
	}
	key := reflect.ValueOf(config).Pointer()
	if v, ok := h.specCache.Load(key); ok {
		e := v.(*alertSpecEntry)
		return e.spec, e.err
	}
	spec, err := parseAlertSpec(config)
	h.specCache.Store(key, &alertSpecEntry{cfg: config, spec: spec, err: err})
	return spec, err
}

// AlertStatefulConfig 告警配置是否为有状态告警（规则不匹配时需要通知处理器以便发布恢复事件）
func AlertStatefulConfig(config map[string]interface{}) bool {
	if config == nil {
		return false
	}
	if v, ok := config["resolve_on_recover"].(bool); ok && v {
		return true
	}
	// 表单留空时 for 为空字符串，不算配置
	switch v := config["for"].(type) {
	case nil:
		return false
	case string:
		return v != "" && v != "0" && v != "0s"
	case float64:
		return v > 0
	case int:
		return v > 0
	}
	return true
}

// parseAlertSpec 解析告警动作配置，ValidateRule 也用它校验
func parseAlertSpec(config map[string]interface{}) (*alertSpec, error) {
	s := &alertSpec{level: "info", message: "触发告警"}
	if config == nil {
		return s, nil
	}
	if v, ok := config["level"]; ok {
		level, _ := v.(string)
		switch level {
		case "debug", "info", "warning", "error", "critical":
			s.level = level
		default:
			return nil, fmt.Errorf("告警级别 %v 无效（可选 info、warning、error、critical）", v)
		}
	}
	if v, ok := config["message"]; ok {
		msg, isStr := v.(string)
		if !isStr {
			return nil, fmt.Errorf("告警 message 必须是字符串")
		}
		if msg != "" {
			s.message = msg
		}
	}
	var err error
	if s.throttle, err = durationField(config, "throttle"); err != nil {
		return nil, err
	}
	if s.forDur, err = durationField(config, "for"); err != nil {
		return nil, err
	}
	if v, ok := config["resolve_on_recover"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, fmt.Errorf("resolve_on_recover 必须是布尔值")
		}
		s.resolveOnRecover = b
	}
	if s.channels, err = parseChannels(config["channels"]); err != nil {
		return nil, err
	}
	if v, ok := config["notify"]; ok && v != nil {
		switch x := v.(type) {
		case string:
			if x != "" {
				s.notify = []string{x}
			}
		case []interface{}:
			for _, e := range x {
				name, isStr := e.(string)
				if !isStr || name == "" {
					return nil, fmt.Errorf("notify 必须是通知渠道 ID 或名称（字符串或字符串数组）")
				}
				s.notify = append(s.notify, name)
			}
		case []string:
			s.notify = append(s.notify, x...)
		default:
			return nil, fmt.Errorf("notify 必须是通知渠道 ID 或名称（字符串或字符串数组）")
		}
	}
	if v, ok := config["condition"]; ok && v != nil {
		cond, err := conditionFromConfig(v)
		if err != nil {
			return nil, fmt.Errorf("告警 condition 无效: %w", err)
		}
		s.cond = cond
	}
	return s, nil
}

// conditionFromConfig 把动作配置中的条件转换为 Condition 并校验：
// JSON 对象与规则条件写法相同；字符串视为表达式条件，例如 "agg_max > 40"
func conditionFromConfig(v interface{}) (*Condition, error) {
	var cond Condition
	switch c := v.(type) {
	case *Condition:
		cond = *c
	case Condition:
		cond = c
	case string:
		if strings.TrimSpace(c) == "" {
			return nil, fmt.Errorf("表达式不能为空")
		}
		cond = Condition{Type: "expression", Expression: c}
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &cond); err != nil {
			return nil, err
		}
	}
	if err := ValidateCondition(&cond); err != nil {
		return nil, err
	}
	return &cond, nil
}

// ParseDurationValue 解析时长配置：字符串按 Go 时长格式（"30s"、"5m"），数字按秒。
// 以前 throttle 只认字符串，写成数字会被静默忽略
func ParseDurationValue(v interface{}) (time.Duration, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case string:
		if x == "" {
			return 0, nil
		}
		if d, err := time.ParseDuration(x); err == nil {
			if d < 0 {
				return 0, fmt.Errorf("时长不能为负数: %s", x)
			}
			return d, nil
		}
		// 兼容写成字符串的秒数，例如 "60"
		if f, err := strconv.ParseFloat(x, 64); err == nil && f >= 0 {
			return time.Duration(f * float64(time.Second)), nil
		}
		return 0, fmt.Errorf("无效的时长: %q（例如 \"30s\"、\"5m\" 或秒数）", x)
	case float64:
		if x < 0 {
			return 0, fmt.Errorf("时长不能为负数: %v", x)
		}
		return time.Duration(x * float64(time.Second)), nil
	case int:
		if x < 0 {
			return 0, fmt.Errorf("时长不能为负数: %v", x)
		}
		return time.Duration(x) * time.Second, nil
	case int64:
		if x < 0 {
			return 0, fmt.Errorf("时长不能为负数: %v", x)
		}
		return time.Duration(x) * time.Second, nil
	}
	return 0, fmt.Errorf("无效的时长: %v", v)
}

func durationField(config map[string]interface{}, name string) (time.Duration, error) {
	v, ok := config[name]
	if !ok {
		return 0, nil
	}
	d, err := ParseDurationValue(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return d, nil
}

func alertSkipped(reason string, start time.Time) *ActionResult {
	return &ActionResult{
		Type:     "alert",
		Success:  true,
		Duration: time.Since(start),
		Output:   map[string]interface{}{"skipped": true, "reason": reason},
	}
}

// throttleKey 节流和告警状态按 规则/设备/数据点 区分
func throttleKey(ruleID string, point model.Point) string {
	return ruleID + "\x1f" + point.DeviceID + "\x1f" + point.Key
}

// tryThrottle 检查并记录节流（同一把锁内完成，以前先检查后记录，并发时会重复告警）。返回 true 表示可以告警
func (h *BuiltinAlertHandler) tryThrottle(key string, d time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if last, ok := h.throttleMap[key]; ok && now.Sub(last) < d {
		return false
	}
	h.throttleMap[key] = now
	return true
}

// alertState 有状态告警的状态
type alertState struct {
	pendingSince time.Time // 条件开始成立的时间（for）
	firing       bool      // 已告警，等待恢复
	alertID      string
	level        string
	ruleName     string
	lastSeen     time.Time
}

// observeTrue 条件成立：返回 (告警 ID, 是否需要发出告警, 不告警的原因)
func (h *BuiltinAlertHandler) observeTrue(point model.Point, rule *Rule, spec *alertSpec) (string, bool, string) {
	key := throttleKey(rule.ID, point)
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.states[key]
	if st == nil {
		st = &alertState{pendingSince: now}
		h.states[key] = st
	}
	st.lastSeen = now
	if st.firing {
		return st.alertID, false, "already_firing"
	}
	if now.Sub(st.pendingSince) < spec.forDur {
		return "", false, "pending"
	}
	st.firing = true
	st.alertID = generateAlertID()
	st.level = spec.level
	st.ruleName = rule.Name
	return st.alertID, true, ""
}

// observeRecovered 条件不再成立：清除状态；已告警且配置了 resolve_on_recover 时发布恢复事件
func (h *BuiltinAlertHandler) observeRecovered(point model.Point, rule *Rule, spec *alertSpec) {
	key := throttleKey(rule.ID, point)
	h.mu.Lock()
	st, ok := h.states[key]
	if ok {
		delete(h.states, key)
	}
	h.mu.Unlock()
	if !ok || !st.firing || !spec.resolveOnRecover {
		return
	}
	h.publishResolved(st, point, rule, spec)
}

// ObserveUnmatched 规则条件不匹配时由规则引擎调用（只对有状态告警调用），用于发布恢复事件
func (h *BuiltinAlertHandler) ObserveUnmatched(point model.Point, rule *Rule, config map[string]interface{}) {
	h.mu.Lock()
	_, ok := h.states[throttleKey(rule.ID, point)]
	h.mu.Unlock()
	if !ok {
		return
	}
	spec, err := h.spec(config)
	if err != nil {
		return
	}
	h.observeRecovered(point, rule, spec)
}

func (h *BuiltinAlertHandler) publishResolved(st *alertState, point model.Point, rule *Rule, spec *alertSpec) {
	msg := fmt.Sprintf("已恢复: %s", h.parseMessageTemplate(spec.message, point, rule))
	alert := &Alert{
		ID:        st.alertID,
		RuleID:    rule.ID,
		RuleName:  rule.Name,
		Level:     st.level,
		Message:   msg,
		DeviceID:  point.DeviceID,
		Key:       point.Key,
		Value:     point.Value,
		Tags:      point.GetTagsCopy(),
		Timestamp: time.Now(),
		Status:    "resolved",
	}
	if h.natsConn == nil {
		return
	}
	data, err := json.Marshal(alert)
	if err != nil {
		log.Error().Err(err).Msg("序列化告警恢复事件失败")
		return
	}
	if err := h.natsConn.Publish(AlertResolvedSubject, data); err != nil {
		log.Error().Err(err).Str("alert_id", alert.ID).Msg("发布告警恢复事件失败")
	}
}

// cleanupLoop 定期清理过期的节流记录、闲置的告警状态和配置缓存
func (h *BuiltinAlertHandler) cleanupLoop() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-h.stopCh:
			return
		case <-ticker.C:
			h.cleanup(time.Now())
		}
	}
}

func (h *BuiltinAlertHandler) cleanup(now time.Time) {
	h.mu.Lock()
	for key, last := range h.throttleMap {
		if now.Sub(last) > time.Hour {
			delete(h.throttleMap, key)
		}
	}
	for key, st := range h.states {
		if now.Sub(st.lastSeen) > alertStateIdleTTL {
			delete(h.states, key)
		}
	}
	h.mu.Unlock()
	// 规则重新加载后旧配置的缓存不再使用，清空后按需重新解析
	h.specCache.Range(func(k, _ interface{}) bool {
		h.specCache.Delete(k)
		return true
	})
}

// Close 停止后台清理协程（规则引擎 Stop 时调用），可重复调用
func (h *BuiltinAlertHandler) Close() {
	h.stopOnce.Do(func() { close(h.stopCh) })
}
