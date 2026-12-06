package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
)

// PointWriter 设备写入接口（由 plugin.Manager 实现，运行时通过 SetPointWriter 注入）
type PointWriter interface {
	WritePoint(ctx context.Context, adapter, deviceID, key string, value interface{}) (string, error)
}

const (
	defaultWriteTimeout  = 10 * time.Second
	writeWorkers         = 4   // 按目标数据点分配到固定的协程，同一目标的写入保持顺序
	writeQueuePerWorker  = 256 // 每个协程的队列长度，满了丢弃并计数
	writeStateIdleTTL    = 24 * time.Hour
	writeCleanupInterval = 10 * time.Minute
)

// SetPointWriter 设置写入动作使用的设备写入接口，必须在 Start 之前调用。
// 没有设置时 write 动作执行失败（例如规则引擎单独运行、没有插件管理器）
func (s *RuleEngineService) SetPointWriter(w PointWriter) {
	s.pointWriter = w
}

// writeSpec 解析后的写入动作配置
type writeSpec struct {
	adapter   string
	deviceID  string // 可以包含 {{device_id}}、{{key}}，用输入数据点替换
	key       string
	value     interface{}
	hasValue  bool
	expr      string // value_expression
	fromPoint bool   // value_from_point
	reset     interface{}
	hasReset  bool
	onChange  bool
	throttle  time.Duration
	timeout   time.Duration
}

// parseWriteSpec 解析并校验写入动作配置，ValidateRule 也用它校验
func parseWriteSpec(config map[string]interface{}) (*writeSpec, error) {
	s := &writeSpec{onChange: true, timeout: defaultWriteTimeout}
	str := func(name string, required bool) (string, error) {
		v, ok := config[name]
		if !ok || v == nil {
			if required {
				return "", fmt.Errorf("必须配置 %s", name)
			}
			return "", nil
		}
		x, isStr := v.(string)
		if !isStr || (required && strings.TrimSpace(x) == "") {
			return "", fmt.Errorf("%s 必须是非空字符串", name)
		}
		return x, nil
	}
	var err error
	if s.deviceID, err = str("device_id", true); err != nil {
		return nil, err
	}
	if s.key, err = str("key", true); err != nil {
		return nil, err
	}
	if s.adapter, err = str("adapter", false); err != nil {
		return nil, err
	}
	if s.expr, err = str("value_expression", false); err != nil {
		return nil, err
	}
	if s.expr != "" {
		if err := ValidateExpressionSyntax(s.expr); err != nil {
			return nil, fmt.Errorf("value_expression: %w", err)
		}
	}
	// 空字符串视为未配置（表单清空输入框后会留下空字符串）
	s.value, s.hasValue = configuredValue(config, "value")
	if v, ok := config["value_from_point"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, fmt.Errorf("value_from_point 必须是布尔值")
		}
		s.fromPoint = b
	}
	sources := 0
	for _, set := range []bool{s.hasValue, s.expr != "", s.fromPoint} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return nil, fmt.Errorf("value、value_expression、value_from_point 必须且只能配置一个")
	}
	if s.hasValue && s.value == nil {
		return nil, fmt.Errorf("value 不能为 null")
	}
	s.reset, s.hasReset = configuredValue(config, "reset_value")
	if s.hasReset && s.reset == nil {
		return nil, fmt.Errorf("reset_value 不能为 null")
	}
	if v, ok := config["on_change"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return nil, fmt.Errorf("on_change 必须是布尔值")
		}
		s.onChange = b
	}
	if s.throttle, err = durationField(config, "throttle"); err != nil {
		return nil, err
	}
	if d, err := durationField(config, "timeout"); err != nil {
		return nil, err
	} else if d > 0 {
		s.timeout = d
	}
	return s, nil
}

// configuredValue 读取值配置：不存在或为空字符串时视为未配置（null 视为已配置，由调用方报错）
func configuredValue(config map[string]interface{}, name string) (interface{}, bool) {
	v, ok := config[name]
	if !ok || v == "" {
		return nil, false
	}
	return v, true
}

// writeHasReset 写入动作是否配置了 reset_value（规则不匹配时需要通知处理器）
func writeHasReset(config map[string]interface{}) bool {
	_, ok := configuredValue(config, "reset_value")
	return ok
}

// writeState 一个 (规则, 目标数据点) 的写入状态
type writeState struct {
	last       string // 最近一次收到应答或已可能下发的值（JSON）
	hasLast    bool
	pending    string // 已排队、尚未完成的值
	hasPending bool
	lastTry    time.Time
	lastSeen   time.Time
}

type writeJob struct {
	stateKey string
	repr     string
	ruleID   string
	ruleName string
	adapter  string
	deviceID string
	key      string
	value    interface{}
	reason   string // match / reset
	timeout  time.Duration
}

// WriteActionHandler 规则引擎的写入动作：把值写入设备（通过 PointWriter，最终由适配器执行）。
// 写入在后台协程执行，不阻塞规则处理；默认只在要写入的值变化时才写（on_change）
type WriteActionHandler struct {
	writer    PointWriter
	mu        sync.Mutex
	states    map[string]*writeState
	specCache sync.Map
	queues    []chan writeJob
	stopCh    chan struct{}
	ctx       context.Context // Close 时取消，正在执行的写入立即放弃
	cancel    context.CancelFunc
	stopOnce  sync.Once
	wg        sync.WaitGroup

	queued  atomic.Int64
	dropped atomic.Int64
	failed  atomic.Int64
	written atomic.Int64
}

// NewWriteActionHandler 创建写入动作处理器并启动后台写入协程
func NewWriteActionHandler(w PointWriter) *WriteActionHandler {
	h := &WriteActionHandler{writer: w, states: map[string]*writeState{}, stopCh: make(chan struct{})}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	for i := 0; i < writeWorkers; i++ {
		q := make(chan writeJob, writeQueuePerWorker)
		h.queues = append(h.queues, q)
		h.wg.Add(1)
		go h.worker(q)
	}
	h.wg.Add(1)
	go h.cleanupLoop()
	return h
}

// Name 返回处理器名称
func (h *WriteActionHandler) Name() string { return "write" }

// spec 按配置 map 缓存解析结果（与告警动作相同的做法）
func (h *WriteActionHandler) spec(config map[string]interface{}) (*writeSpec, error) {
	if config == nil {
		return parseWriteSpec(map[string]interface{}{})
	}
	key := reflect.ValueOf(config).Pointer()
	if v, ok := h.specCache.Load(key); ok {
		e := v.(*writeSpecEntry)
		return e.spec, e.err
	}
	spec, err := parseWriteSpec(config)
	h.specCache.Store(key, &writeSpecEntry{cfg: config, spec: spec, err: err})
	return spec, err
}

type writeSpecEntry struct {
	cfg  map[string]interface{} // 保持引用，map 地址不会被复用
	spec *writeSpec
	err  error
}

func expandTarget(tpl string, point model.Point) string {
	if !strings.Contains(tpl, "{{") {
		return tpl
	}
	return strings.NewReplacer("{{device_id}}", point.DeviceID, "{{key}}", point.Key).Replace(tpl)
}

// Execute 规则匹配时计算要写入的值并排队
func (h *WriteActionHandler) Execute(ctx context.Context, point model.Point, rule *Rule, config map[string]interface{}) (*ActionResult, error) {
	start := time.Now()
	spec, err := h.spec(config)
	if err != nil {
		return writeFailed(start, err), err
	}
	var value interface{}
	switch {
	case spec.fromPoint:
		value = point.Value
	case spec.expr != "":
		engine := AcquireExpressionEngine()
		value, err = engine.Evaluate(spec.expr, point)
		ReleaseExpressionEngine(engine)
		if err != nil {
			err = fmt.Errorf("计算 value_expression 失败: %w", err)
			return writeFailed(start, err), err
		}
	default:
		value = spec.value
	}
	return h.enqueue(start, point, rule, spec, value, "match")
}

// ObserveUnmatched 规则不匹配时写入 reset_value（只对配置了 reset_value 的写入动作调用）
func (h *WriteActionHandler) ObserveUnmatched(point model.Point, rule *Rule, config map[string]interface{}) {
	spec, err := h.spec(config)
	if err != nil || !spec.hasReset {
		return
	}
	_, _ = h.enqueue(time.Now(), point, rule, spec, spec.reset, "reset")
}

func (h *WriteActionHandler) enqueue(start time.Time, point model.Point, rule *Rule, spec *writeSpec, value interface{}, reason string) (*ActionResult, error) {
	if h.writer == nil {
		err := fmt.Errorf("设备写入不可用（规则引擎没有连接插件管理器）")
		return writeFailed(start, err), err
	}
	deviceID, key := expandTarget(spec.deviceID, point), expandTarget(spec.key, point)
	data, err := json.Marshal(value)
	if err != nil {
		err = fmt.Errorf("写入值无法序列化: %w", err)
		return writeFailed(start, err), err
	}
	repr := string(data)
	stateKey := rule.ID + "\x1f" + spec.adapter + "\x1f" + deviceID + "\x1f" + key
	now := time.Now()

	h.mu.Lock()
	st := h.states[stateKey]
	if st == nil {
		st = &writeState{}
		h.states[stateKey] = st
	}
	st.lastSeen = now
	skip := ""
	switch {
	case spec.onChange && st.hasPending && st.pending == repr:
		skip = "pending"
	case spec.onChange && !st.hasPending && st.hasLast && st.last == repr:
		skip = "unchanged"
	case spec.throttle > 0 && !st.lastTry.IsZero() && now.Sub(st.lastTry) < spec.throttle:
		skip = "throttled"
	}
	if skip == "" {
		st.pending, st.hasPending, st.lastTry = repr, true, now
	}
	h.mu.Unlock()
	if skip != "" {
		return &ActionResult{Type: "write", Success: true, Duration: time.Since(start),
			Output: map[string]interface{}{"skipped": true, "reason": skip, "device_id": deviceID, "key": key}}, nil
	}

	job := writeJob{stateKey: stateKey, repr: repr, ruleID: rule.ID, ruleName: rule.Name, adapter: spec.adapter,
		deviceID: deviceID, key: key, value: value, reason: reason, timeout: spec.timeout}
	hf := fnv.New32a()
	_, _ = hf.Write([]byte(spec.adapter + "\x1f" + deviceID + "\x1f" + key))
	select {
	case h.queues[hf.Sum32()%uint32(len(h.queues))] <- job: // #nosec G115 -- 队列数固定为 writeWorkers，不会溢出
		h.queued.Add(1)
	default:
		h.dropped.Add(1)
		h.finish(job, false)
		err := fmt.Errorf("写入队列已满，丢弃 %s/%s", deviceID, key)
		return writeFailed(start, err), err
	}
	return &ActionResult{Type: "write", Success: true, Duration: time.Since(start),
		Output: map[string]interface{}{"queued": true, "device_id": deviceID, "key": key, "value": value}}, nil
}

func writeFailed(start time.Time, err error) *ActionResult {
	return &ActionResult{Type: "write", Success: false, Error: err.Error(), Duration: time.Since(start)}
}

func (h *WriteActionHandler) worker(q chan writeJob) {
	defer h.wg.Done()
	for {
		select {
		case <-h.stopCh:
			return
		case job := <-q:
			h.run(job)
		}
	}
}

func (h *WriteActionHandler) run(job writeJob) {
	ctx, cancel := context.WithTimeout(h.ctx, job.timeout)
	start := time.Now()
	actor := southbound.WriteActor{Source: "rule", RuleID: job.ruleID, RuleName: job.ruleName}
	adapter, err := h.writer.WritePoint(southbound.WithWriteActor(ctx, actor), job.adapter, job.deviceID, job.key, job.value)
	cancel()
	h.finish(job, err == nil || errors.Is(err, southbound.ErrWriteUncertain))
	ev := log.Info()
	if err != nil {
		h.failed.Add(1)
		ev = log.Warn().Err(err)
	} else {
		h.written.Add(1)
	}
	ev.Str("audit", "device_write").Str("source", "rule").Str("rule_id", job.ruleID).Str("rule_name", job.ruleName).
		Str("trigger", job.reason).Str("adapter", adapter).Str("device_id", job.deviceID).Str("key", job.key).
		RawJSON("value", []byte(job.repr)).Dur("took", time.Since(start)).Msg("规则写入设备")
}

// finish 记录已应答或可能已下发的写入，避免 on_change 重复发送结果未知的同值命令。
func (h *WriteActionHandler) finish(job writeJob, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.states[job.stateKey]
	if st == nil {
		return
	}
	if st.hasPending && st.pending == job.repr {
		st.hasPending = false
	}
	if ok {
		st.last, st.hasLast = job.repr, true
	}
}

// WriteStats 写入动作的统计
type WriteStats struct {
	Queued  int64 `json:"queued"`
	Written int64 `json:"written"`
	Failed  int64 `json:"failed"`
	Dropped int64 `json:"dropped"`
}

// Stats 返回写入统计
func (h *WriteActionHandler) Stats() WriteStats {
	return WriteStats{Queued: h.queued.Load(), Written: h.written.Load(), Failed: h.failed.Load(), Dropped: h.dropped.Load()}
}

func (h *WriteActionHandler) cleanupLoop() {
	defer h.wg.Done()
	ticker := time.NewTicker(writeCleanupInterval)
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

func (h *WriteActionHandler) cleanup(now time.Time) {
	h.mu.Lock()
	for k, st := range h.states {
		if !st.hasPending && now.Sub(st.lastSeen) > writeStateIdleTTL {
			delete(h.states, k)
		}
	}
	h.mu.Unlock()
	h.specCache.Range(func(k, _ interface{}) bool {
		h.specCache.Delete(k)
		return true
	})
}

// Close 停止后台协程（规则引擎 Stop 时调用），可重复调用。队列中尚未执行的写入被丢弃
func (h *WriteActionHandler) Close() {
	h.stopOnce.Do(func() {
		close(h.stopCh)
		h.cancel()
		h.wg.Wait()
	})
}
