package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/notify"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

// RuleEngineConfig 规则引擎配置
type RuleEngineConfig struct {
	Enabled   bool             `yaml:"enabled" json:"enabled"`
	RulesDir  string           `yaml:"rules_dir" json:"rules_dir"`
	Rules     []*Rule          `yaml:"rules" json:"rules"`
	Subject   string           `yaml:"subject" json:"subject"`
	HotReload *HotReloadConfig `yaml:"hot_reload" json:"hot_reload"` // 热加载配置

	// PublishRuleEvents 是否为每次条件评估发布 iot.rules.evaluated / action_executed / executed 事件。
	// 这些事件的数量与 "数据点数 × 候选规则数" 成正比，默认关闭；
	// 规则命中事件 iot.rules.matched 由 MatchedEvents 控制。
	PublishRuleEvents bool `yaml:"publish_rule_events" json:"publish_rule_events"`
	// MatchedEvents 规则命中事件 iot.rules.matched 的发布方式：
	//   all（默认）：每次命中都发布；sampled：每条规则每个 MatchedEventInterval 最多发布一次；off：不发布。
	// 命中率高时每次命中都要序列化并发布一条事件，是规则引擎最大的额外开销
	MatchedEvents string `yaml:"matched_events" json:"matched_events"`
	// MatchedEventInterval sampled 模式的发布间隔（"1s" 或秒数，默认 1 秒）
	MatchedEventInterval interface{} `yaml:"matched_event_interval" json:"matched_event_interval"`
	// PendingLimitMsgs / PendingLimitBytes NATS 订阅的本地缓冲上限
	PendingLimitMsgs  int `yaml:"pending_limit_msgs" json:"pending_limit_msgs"`
	PendingLimitBytes int `yaml:"pending_limit_bytes" json:"pending_limit_bytes"`
}

// RuleOutputHeader 规则引擎发布的数据（转发、聚合结果等）携带的消息头。
// 规则引擎订阅数据流时会忽略带有该消息头的消息，防止规则输出被再次处理形成环路。
const RuleOutputHeader = model.RuleOutputHeader

// RuleOutputHeaderValue RuleOutputHeader 的取值
const RuleOutputHeaderValue = model.RuleOutputHeaderValue

// PublishRuleOutput 发布规则输出消息（带环路保护消息头）
func PublishRuleOutput(nc *nats.Conn, subject string, data []byte) error {
	if nc == nil {
		return fmt.Errorf("NATS连接未初始化")
	}
	msg := nats.NewMsg(subject)
	msg.Data = data
	msg.Header.Set(RuleOutputHeader, RuleOutputHeaderValue)
	return nc.PublishMsg(msg)
}

// RuleEngineService 规则引擎服务
type RuleEngineService struct {
	config    *RuleEngineConfig
	manager   RuleManager
	evaluator *Evaluator
	bus       *nats.Conn
	js        nats.JetStreamContext
	sub       *nats.Subscription
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup

	// 动作处理器
	actionHandlers map[string]ActionHandler
	handlersMu     sync.RWMutex

	// Runtime引用
	runtime interface{}

	// 并行处理
	maxWorkers    int
	queueSize     int
	submitTimeout time.Duration
	optimizedPool *OptimizedWorkerPool

	// 统计
	droppedPoints     atomic.Int64
	loopGuardSkipped  atomic.Int64
	publishRuleEvents bool

	// 规则命中事件
	matchedEventsMode    string        // all / sampled / off
	matchedEventInterval time.Duration // sampled 模式的间隔
	matchedEventLast     sync.Map      // 规则 ID -> *atomic.Int64（上次发布的 UnixNano）
	matchedEventsSkipped atomic.Int64

	// 监控和错误处理
	monitor       *RuleMonitor
	enableMetrics bool

	// 规则索引系统
	ruleIndex    *Index
	useRuleIndex bool

	// 写入动作使用的设备写入接口（SetPointWriter）
	pointWriter PointWriter

	// 异步动作（action.async）的并发控制
	async asyncState
}

// GetRuleManager 获取规则管理器实例
func (s *RuleEngineService) GetRuleManager() RuleManager {
	return s.manager
}

// RuleTask 规则处理任务
type RuleTask struct {
	Rule  *Rule
	Point model.Point
	// Rules 不为空时，一个任务按顺序处理该数据点的所有候选规则（以前每条规则一个任务，
	// 每个数据点要经过 N 次 channel 发送和 N 次统计加锁）。统计仍按规则计数
	Rules []*Rule
}

// NewRuleEngineService 创建规则引擎服务
func NewRuleEngineService() *RuleEngineService {
	// 使用更大的默认值以应对高负载场景
	service := &RuleEngineService{
		actionHandlers: make(map[string]ActionHandler),
		maxWorkers:     16,   // 增大默认worker数量
		queueSize:      5000, // 增大默认队列大小
		enableMetrics:  true, // 默认启用监控

		// 启用新的优化组件
		useRuleIndex: true, // 启用规则索引系统
	}

	// 初始化监控器
	service.monitor = NewRuleMonitor(1000) // 保留最近1000个错误

	// 初始化规则索引
	service.ruleIndex = NewIndex()

	return service
}

// NewRuleEngineServiceWithConfig 使用配置创建规则引擎服务
func NewRuleEngineServiceWithConfig(config map[string]interface{}) *RuleEngineService {
	service := NewRuleEngineService()

	// 解析工作池配置（viper 解析出的数字可能是 int 或 float64）
	if poolConfig, ok := config["worker_pool"].(map[string]interface{}); ok {
		if n, ok := toInt(poolConfig["max_workers"]); ok && n > 0 {
			service.maxWorkers = n
		}
		if n, ok := toInt(poolConfig["queue_size"]); ok && n > 0 {
			service.queueSize = n
		}
		if v, ok := poolConfig["submit_timeout"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				service.submitTimeout = d
			}
		}
	}

	// 解析热加载配置
	if hotReloadConfig, ok := config["hot_reload"].(map[string]interface{}); ok {
		if service.config == nil {
			service.config = &RuleEngineConfig{}
		}
		if service.config.HotReload == nil {
			service.config.HotReload = &HotReloadConfig{}
		}
		hr := service.config.HotReload
		if enabled, ok := hotReloadConfig["enabled"].(bool); ok {
			hr.Enabled = enabled
		}
		if gracefulFallback, ok := hotReloadConfig["graceful_fallback"].(bool); ok {
			hr.GracefulFallback = gracefulFallback
		}
		if retryInterval, ok := hotReloadConfig["retry_interval"].(string); ok {
			hr.RetryInterval = retryInterval
		}
		if maxRetries, ok := toInt(hotReloadConfig["max_retries"]); ok {
			hr.MaxRetries = maxRetries
		}
		if debounceDelay, ok := hotReloadConfig["debounce_delay"].(string); ok {
			hr.DebounceDelay = debounceDelay
		}
		if resync, ok := hotReloadConfig["resync_interval"].(string); ok {
			hr.ResyncInterval = resync
		}
	}

	return service
}

// toInt 把配置中的数字（int/int64/float64/字符串）转换为 int
func toInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case string:
		var i int
		if _, err := fmt.Sscanf(n, "%d", &i); err == nil {
			return i, true
		}
	}
	return 0, false
}

// 动作处理器将在运行时注册

// RegisterActionHandler 注册动作处理器（并发安全，可在运行时调用）
func (s *RuleEngineService) RegisterActionHandler(actionType string, handler ActionHandler) {
	registerCustomActionType(actionType)
	s.handlersMu.Lock()
	s.actionHandlers[actionType] = handler
	s.handlersMu.Unlock()
	log.Info().Str("type", actionType).Str("name", handler.Name()).Msg("动作处理器已注册")
}

// GetActionHandler 返回已注册的动作处理器
func (s *RuleEngineService) GetActionHandler(actionType string) (ActionHandler, bool) {
	return s.getActionHandler(actionType)
}

// getActionHandler 获取动作处理器
func (s *RuleEngineService) getActionHandler(actionType string) (ActionHandler, bool) {
	s.handlersMu.RLock()
	h, ok := s.actionHandlers[actionType]
	s.handlersMu.RUnlock()
	return h, ok
}

// handleAggregateResult 根据聚合结果生成数据点，并按配置转发到 iot.rules.aggregate.<device>.<key>。
//
// 输出配置支持两种写法：
//
//	{"output": {"key_template": "{{.Key}}_avg", "forward": true}}
//	{"output_key": "temp_avg", "forward": true}
//
// 数据点的值取 functions 配置中第一个已计算出的函数（以前遍历 map 取"第一个"，
// Go 的 map 遍历顺序随机，配置多个函数时输出值不确定）。
func (s *RuleEngineService) handleAggregateResult(aggregateResult *AggregateResult, originalPoint model.Point, rule *Rule, action *Action) (model.Point, error) {
	if aggregateResult == nil {
		return model.Point{}, fmt.Errorf("聚合结果为空")
	}
	config := action.Config
	outputKey := ""
	forward := false
	forwardAll := true
	if output, ok := config["output"].(map[string]interface{}); ok {
		if keyTemplate, ok := output["key_template"].(string); ok {
			outputKey = s.formatOutputKey(keyTemplate, originalPoint)
		}
		forward, _ = output["forward"].(bool)
		if v, ok := output["forward_all_functions"].(bool); ok {
			forwardAll = v
		}
	} else {
		outputKey, _ = config["output_key"].(string)
		// output_key 也支持模板（例如 "{{.Key}}_stats"）。以前只有 output.key_template 做替换，
		// 示例规则 humidity_monitor 的输出键就是字面上的 "{{.Key}}_stats"
		if strings.Contains(outputKey, "{{") {
			outputKey = s.formatOutputKey(outputKey, originalPoint)
		}
		forward, _ = config["forward"].(bool)
	}
	if v, ok := config["forward_all_functions"].(bool); ok {
		forwardAll = v
	}
	if outputKey == "" {
		outputKey = "aggregated_result"
	}

	fnName, value := primaryAggregateValue(aggregateResult.Functions, config)
	deviceID := aggregateResult.DeviceID
	if deviceID == "" {
		deviceID = originalPoint.DeviceID
	}
	ts := aggregateResult.Timestamp
	if ts.IsZero() {
		ts = originalPoint.Timestamp
	}

	resultPoint := model.Point{
		DeviceID:  deviceID,
		Key:       outputKey,
		Value:     value,
		Type:      model.TypeFloat,
		Timestamp: ts,
	}
	resultPoint.SetTagsSafe(originalPoint.GetTagsCopy())
	resultPoint.AddTag("aggregated", "true")
	resultPoint.AddTag("source_rule", rule.ID)
	resultPoint.AddTag("window_count", strconv.FormatInt(aggregateResult.Count, 10))
	if fnName != "" {
		resultPoint.AddTag("function", fnName)
	}
	// 所有函数的结果都放进 agg_<函数名> 标签：后续动作的条件可以写 {"field": "agg_max", "operator": "gt", ...}
	// （标签值是数字字符串，比较时按数值比较）
	fnNames := sortedFunctionNames(aggregateResult.Functions)
	for _, name := range fnNames {
		resultPoint.AddTag("agg_"+name, formatAggregateValue(aggregateResult.Functions[name]))
	}

	if forward {
		if err := s.publishPoint(resultPoint); err != nil {
			return resultPoint, fmt.Errorf("发布聚合结果失败: %w", err)
		}
		// 以前只转发第一个函数的结果（例如 functions 为 avg/max/min 时 max、min 丢失）。
		// 其余函数各自发布到 <输出键>_<函数名>，可用 forward_all_functions: false 关闭
		if forwardAll {
			for _, name := range fnNames {
				if name == fnName {
					continue
				}
				p := resultPoint.Clone()
				p.Key = outputKey + "_" + name
				p.Value = aggregateResult.Functions[name]
				p.AddTag("function", name)
				if err := s.publishPoint(p); err != nil {
					return resultPoint, fmt.Errorf("发布聚合结果失败: %w", err)
				}
			}
		}
	}
	return resultPoint, nil
}

// sortedFunctionNames 按名称排序的聚合函数名
func sortedFunctionNames(functions map[string]interface{}) []string {
	names := make([]string, 0, len(functions))
	for k := range functions {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// formatAggregateValue 把聚合函数结果格式化为标签值
func formatAggregateValue(v interface{}) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// primaryAggregateValue 按 functions 配置的顺序选出第一个已计算出的函数值
func primaryAggregateValue(functions map[string]interface{}, config map[string]interface{}) (string, interface{}) {
	if len(functions) == 0 {
		return "", 0.0
	}
	var order []string
	switch f := config["functions"].(type) {
	case []interface{}:
		for _, v := range f {
			if name, ok := v.(string); ok {
				order = append(order, name)
			}
		}
	case []string:
		order = f
	case string:
		order = []string{f}
	}
	order = append(order, "avg")
	for _, name := range order {
		if v, ok := functions[name]; ok {
			return name, v
		}
	}
	keys := make([]string, 0, len(functions))
	for k := range functions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[0], functions[keys[0]]
}

// SetRuntime 设置Runtime引用
func (s *RuleEngineService) SetRuntime(runtime interface{}) {
	s.runtime = runtime
}

// Name 返回服务名称
func (s *RuleEngineService) Name() string {
	return "rule-engine"
}

// Init 初始化服务
func (s *RuleEngineService) Init(cfg any) error {
	// 解析配置
	configData, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	var config RuleEngineConfig
	if err := json.Unmarshal(configData, &config); err != nil {
		return fmt.Errorf("解析规则引擎配置失败: %w", err)
	}
	if config.HotReload == nil && s.config != nil {
		config.HotReload = s.config.HotReload
	}

	s.config = &config
	s.publishRuleEvents = config.PublishRuleEvents
	switch config.MatchedEvents {
	case "", "all":
		s.matchedEventsMode = "all"
	case "sampled", "off":
		s.matchedEventsMode = config.MatchedEvents
	default:
		return fmt.Errorf("rule_engine.matched_events 只能是 all、sampled 或 off: %q", config.MatchedEvents)
	}
	s.matchedEventInterval = time.Second
	if config.MatchedEventInterval != nil {
		d, err := ParseDurationValue(config.MatchedEventInterval)
		if err != nil {
			return fmt.Errorf("rule_engine.matched_event_interval: %w", err)
		}
		if d > 0 {
			s.matchedEventInterval = d
		}
	}

	// 设置默认值
	if s.config.RulesDir == "" {
		s.config.RulesDir = "./data/rules"
	}
	if s.config.Subject == "" {
		s.config.Subject = "iot.data.>"
	}

	// 创建规则管理器
	s.manager = NewManager(s.config.RulesDir)

	// 传递热加载配置给规则管理器
	if s.config.HotReload != nil {
		s.manager.SetHotReloadConfig(s.config.HotReload)
		log.Info().
			Bool("hot_reload_enabled", s.config.HotReload.Enabled).
			Bool("graceful_fallback", s.config.HotReload.GracefulFallback).
			Str("retry_interval", s.config.HotReload.RetryInterval).
			Int("max_retries", s.config.HotReload.MaxRetries).
			Msg("规则文件热加载配置已设置")
	} else {
		log.Info().Msg("使用默认热加载配置")
	}

	s.evaluator = NewEvaluator()

	// 如果启用了规则索引，重新构建索引
	if s.useRuleIndex && s.ruleIndex != nil {
		s.rebuildRuleIndex()
	}

	log.Info().
		Str("rules_dir", s.config.RulesDir).
		Str("subject", s.config.Subject).
		Bool("enabled", s.config.Enabled).
		Msg("规则引擎服务初始化完成")

	return nil
}

// Start 启动服务
func (s *RuleEngineService) Start(ctx context.Context) error {

	if !s.config.Enabled {
		log.Info().Msg("规则引擎服务已禁用")
		return nil
	}

	s.ctx, s.cancel = context.WithCancel(ctx)

	// 加载规则
	if err := s.manager.LoadRules(); err != nil {
		log.Error().Err(err).Msg("加载规则文件失败")
		return fmt.Errorf("加载规则失败: %w", err)
	}

	// 加载配置中的内联规则
	if err := s.loadInlineRules(); err != nil {
		log.Error().Err(err).Msg("加载内联规则失败")
		return fmt.Errorf("加载内联规则失败: %w", err)
	}

	// 构建规则索引
	if s.useRuleIndex && s.ruleIndex != nil {
		s.rebuildRuleIndex()
		log.Info().Msg("🔍 规则索引系统已启用")
	}

	// 获取NATS连接
	log.Info().Msg("开始设置NATS连接...")
	if err := s.setupNATSConnection(ctx); err != nil {
		log.Error().Err(err).Msg("设置NATS连接失败")
		return fmt.Errorf("设置NATS连接失败: %w", err)
	}

	// 创建并启动工作池（按数据序列分片，保证同一序列的处理顺序）
	s.optimizedPool = NewOptimizedWorkerPool(WorkerPoolConfig{
		NumWorkers:    s.maxWorkers,
		QueueSize:     s.queueSize,
		SubmitTimeout: s.submitTimeout,
	}, s)
	if err := s.optimizedPool.Start(); err != nil {
		return fmt.Errorf("启动工作池失败: %w", err)
	}

	// 注册内建的告警处理器（如果外部没有注册其他实现）
	if _, exists := s.getActionHandler("alert"); !exists {
		s.RegisterActionHandler("alert", NewBuiltinAlertHandler(s.bus))
	}
	if _, exists := s.getActionHandler("write"); !exists {
		s.RegisterActionHandler("write", NewWriteActionHandler(s.pointWriter))
	}

	// 订阅数据主题
	if err := s.subscribeToDataStream(); err != nil {
		log.Error().Err(err).Msg("订阅数据流失败")
		return fmt.Errorf("订阅数据流失败: %w", err)
	}

	// 启动规则监控
	s.wg.Add(1)
	go s.watchRuleChanges()

	log.Info().
		Int("rules_count", len(s.manager.GetEnabledRules())).
		Msg("规则引擎服务启动成功")

	return nil
}

// Stop 停止服务
func (s *RuleEngineService) Stop(ctx context.Context) error {
	if s.cancel != nil {
		s.cancel()
	}

	// 先取消订阅，不再接收新数据；再停止工作池（处理完队列中的任务）
	if s.sub != nil {
		_ = s.sub.Unsubscribe()
	}
	if s.optimizedPool != nil {
		_ = s.optimizedPool.Stop()
	}

	// 等待所有goroutine完成
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Info().Msg("规则引擎服务停止成功")
	case <-time.After(5 * time.Second):
		log.Warn().Msg("规则引擎服务停止超时")
	}

	// 关闭动作处理器（聚合处理器停止后台协程并保存窗口状态）。以前从未调用
	s.handlersMu.RLock()
	for _, h := range s.actionHandlers {
		if c, ok := h.(interface{ Close() }); ok {
			c.Close()
		}
	}
	s.handlersMu.RUnlock()

	// 关闭监控器
	if s.monitor != nil {
		s.monitor.Close()
	}

	// 关闭规则管理器
	if s.manager != nil {
		_ = s.manager.Close()
	}

	return nil
}

// setupNATSConnection 设置NATS连接
func (s *RuleEngineService) setupNATSConnection(ctx context.Context) error {
	// 从Runtime获取NATS连接
	if s.runtime != nil {
		// 使用类型断言获取Runtime的NATS连接
		if runtime, ok := s.runtime.(interface {
			GetBus() *nats.Conn
		}); ok {
			s.bus = runtime.GetBus()
			if s.bus != nil {
				// 创建JetStream上下文
				var err error
				s.js, err = s.bus.JetStream()
				if err != nil {
					return fmt.Errorf("创建JetStream上下文失败: %w", err)
				}
				log.Info().Str("server", s.bus.ConnectedUrl()).Msg("规则引擎使用Runtime的NATS连接")
				return nil
			}
		}
	}

	// 如果无法从Runtime获取连接，则创建新连接
	// 尝试连接到本地嵌入式服务器
	var err error
	s.bus, err = nats.Connect("nats://127.0.0.1:4222")
	if err != nil {
		// 尝试连接到默认NATS服务器
		s.bus, err = nats.Connect(nats.DefaultURL)
		if err != nil {
			return fmt.Errorf("无法连接到NATS服务器: %w", err)
		}
	}

	// 创建JetStream上下文
	s.js, err = s.bus.JetStream()
	if err != nil {
		return fmt.Errorf("创建JetStream上下文失败: %w", err)
	}

	log.Info().Str("server", s.bus.ConnectedUrl()).Msg("规则引擎已连接到NATS服务器")
	return nil
}

// subscribeToDataStream 订阅数据流
func (s *RuleEngineService) subscribeToDataStream() error {
	var err error
	s.sub, err = s.bus.Subscribe(s.config.Subject, s.handleDataPoint)
	if err != nil {
		return fmt.Errorf("订阅数据主题失败: %w", err)
	}
	// 默认的本地缓冲上限（65536 条 / 64MB）在高频场景下很容易触发 slow consumer 丢消息
	msgs, bytes := s.config.PendingLimitMsgs, s.config.PendingLimitBytes
	if msgs <= 0 {
		msgs = 500000
	}
	if bytes <= 0 {
		bytes = 256 * 1024 * 1024
	}
	if err := s.sub.SetPendingLimits(msgs, bytes); err != nil {
		log.Warn().Err(err).Msg("设置订阅缓冲上限失败")
	}

	log.Info().Str("subject", s.config.Subject).Int("pending_limit_msgs", msgs).Msg("已订阅数据流")
	return nil
}

// handleDataPoint 处理数据点（NATS 订阅回调）
func (s *RuleEngineService) handleDataPoint(msg *nats.Msg) {
	// 环路保护：忽略规则引擎自己发布的输出
	if msg.Header != nil && msg.Header.Get(RuleOutputHeader) == RuleOutputHeaderValue {
		s.loopGuardSkipped.Add(1)
		return
	}

	var point model.Point
	if err := json.Unmarshal(msg.Data, &point); err != nil {
		if s.enableMetrics && s.monitor != nil {
			s.monitor.RecordError(ErrorTypeValidation, ErrorLevelError,
				"解析数据点失败", err.Error(),
				map[string]string{"subject": msg.Subject})
		}
		log.Debug().Err(err).Str("subject", msg.Subject).Msg("解析数据点失败")
		return
	}
	s.dispatchPoint(point)
}

// dispatchPoint 为数据点匹配候选规则并提交给工作池
func (s *RuleEngineService) dispatchPoint(point model.Point) {
	var rules []*Rule
	if s.useRuleIndex && s.ruleIndex != nil {
		rules = s.ruleIndex.Match(point)
	} else if s.manager != nil {
		rules = s.manager.GetEnabledRules()
	}

	enabled := make([]*Rule, 0, len(rules))
	for _, rule := range rules {
		if rule != nil && rule.Enabled {
			enabled = append(enabled, rule)
		}
	}
	if len(enabled) == 0 {
		return
	}
	if s.optimizedPool == nil {
		// 没有工作池（例如测试或尚未启动）时同步处理
		for _, rule := range enabled {
			_ = s.processRule(rule, point)
		}
		return
	}
	// 同一数据点的所有候选规则作为一个任务提交（同一序列总在同一个 worker，顺序不变）
	if !s.optimizedPool.SubmitTask(RuleTask{Rules: enabled, Point: point}) {
		// 不再回退为同步处理：同步处理会和队列中较早的点乱序，
		// 丢弃数量通过工作池统计和 GetDroppedPoints 观测（按规则计数）
		s.droppedPoints.Add(int64(len(enabled)))
	}
}

// GetDroppedPoints 返回因工作池过载而未处理的 (数据点, 规则) 任务数
func (s *RuleEngineService) GetDroppedPoints() int64 {
	return s.droppedPoints.Load()
}

// GetLoopGuardSkipped 返回被环路保护忽略的消息数
func (s *RuleEngineService) GetLoopGuardSkipped() int64 {
	return s.loopGuardSkipped.Load()
}

// GetWorkerPoolStats 返回工作池统计
func (s *RuleEngineService) GetWorkerPoolStats() *WorkerPoolStats {
	if s.optimizedPool == nil {
		return nil
	}
	st := s.optimizedPool.GetStats()
	return &st
}

// processRule 处理单个规则：评估条件，命中后按顺序执行动作管道。
//
// 动作管道语义：
//   - filter 动作判定需要过滤时，终止后续动作；
//   - transform 动作的输出（transformed_point）作为后续动作的输入；
//   - 某个动作失败不影响后续动作执行（例如告警仍然要发出）。
func (s *RuleEngineService) processRule(rule *Rule, point model.Point) error {
	if rule == nil || !rule.Enabled {
		return nil
	}

	start := time.Now()
	matched, err := s.evaluator.Evaluate(rule.Conditions, point)
	duration := time.Since(start)

	if s.enableMetrics && s.monitor != nil {
		s.monitor.RecordRuleExecution(rule.ID, duration, matched, err)
	}
	if err != nil {
		if s.enableMetrics && s.monitor != nil {
			s.monitor.RecordError(ErrorTypeCondition, ErrorLevelError,
				"规则条件评估失败", err.Error(),
				map[string]string{
					"rule_id":   rule.ID,
					"rule_name": rule.Name,
					"device_id": point.DeviceID,
					"key":       point.Key,
				})
		}
		log.Debug().Err(err).Str("rule_id", rule.ID).Msg("规则条件评估失败")
		return fmt.Errorf("规则条件评估失败: %w", err)
	}

	if s.publishRuleEvents {
		s.publishRuleEvent("evaluated", rule, point, map[string]interface{}{
			"matched":     matched,
			"duration_ns": duration.Nanoseconds(),
		})
	}
	if !matched {
		s.notifyUnmatched(rule, point)
		return nil
	}

	if s.shouldPublishMatched(rule.ID) {
		s.publishRuleEvent("matched", rule, point, map[string]interface{}{
			"matched":       true,
			"duration_ns":   duration.Nanoseconds(),
			"actions_count": len(rule.Actions),
		})
	}

	current := point
	// 动作明细只用于规则事件；没开启时不构造（以前每次命中、每个动作都分配一个 map）
	var executed []map[string]interface{}
	if s.publishRuleEvents {
		executed = make([]map[string]interface{}, 0, len(rule.Actions))
	}
	var totalDuration time.Duration
	successCount, errorCount := 0, 0
	filtered := false
	stopped := ""

	for i := range rule.Actions {
		action := &rule.Actions[i]
		actionStart := time.Now()
		result, err := s.executeAction(action, current, rule)
		actionDuration := time.Since(actionStart)
		totalDuration += actionDuration

		var entry map[string]interface{}
		if s.publishRuleEvents {
			entry = map[string]interface{}{
				"type":        action.Type,
				"index":       i,
				"duration_ns": actionDuration.Nanoseconds(),
				"success":     err == nil,
			}
		}
		if err != nil {
			errorCount++
			if entry != nil {
				entry["error"] = err.Error()
			}
			if s.enableMetrics && s.monitor != nil {
				s.monitor.RecordError(ErrorTypeAction, ErrorLevelError,
					fmt.Sprintf("动作执行失败: %s", action.Type), err.Error(),
					map[string]string{
						"rule_id":      rule.ID,
						"rule_name":    rule.Name,
						"action_type":  action.Type,
						"action_index": strconv.Itoa(i),
						"device_id":    current.DeviceID,
						"key":          current.Key,
					})
			}
			log.Debug().Err(err).Str("rule_id", rule.ID).Str("action_type", action.Type).Msg("执行规则动作失败")
		} else {
			successCount++
			next, reason := applyActionResult(action.Type, result, current)
			switch reason {
			case stopNone:
				current = next
			case stopFiltered:
				filtered = true
			default:
				stopped = reason
			}
			if entry != nil && reason != stopNone {
				entry[reason] = true
			}
		}

		if entry != nil {
			executed = append(executed, entry)
			s.publishRuleEvent("action_executed", rule, current, map[string]interface{}{"action": entry})
		}
		if filtered || stopped != "" {
			break
		}
	}

	if s.publishRuleEvents {
		s.publishRuleEvent("executed", rule, current, map[string]interface{}{
			"matched":                true,
			"filtered":               filtered,
			"total_duration_ns":      (duration + totalDuration).Nanoseconds(),
			"evaluation_duration_ns": duration.Nanoseconds(),
			"actions_duration_ns":    totalDuration.Nanoseconds(),
			"actions":                executed,
			"actions_total":          len(rule.Actions),
			"actions_success":        successCount,
			"actions_error":          errorCount,
		})
	}
	return nil
}

// aggregatePointKey 聚合动作结果中存放聚合结果点的字段
const aggregatePointKey = "aggregate_point"

// 动作管道终止原因
const (
	stopNone          = ""
	stopFiltered      = "filtered"       // filter 判定过滤
	stopWindowPending = "window_pending" // 聚合窗口尚未产出结果
)

// shouldPublishMatched 按 matched_events 配置决定是否发布这次规则命中事件
func (s *RuleEngineService) shouldPublishMatched(ruleID string) bool {
	switch s.matchedEventsMode {
	case "off":
		s.matchedEventsSkipped.Add(1)
		return false
	case "sampled":
		now := time.Now().UnixNano()
		v, ok := s.matchedEventLast.Load(ruleID)
		if !ok {
			v, _ = s.matchedEventLast.LoadOrStore(ruleID, new(atomic.Int64))
		}
		last := v.(*atomic.Int64)
		prev := last.Load()
		if now-prev < int64(s.matchedEventInterval) || !last.CompareAndSwap(prev, now) {
			s.matchedEventsSkipped.Add(1)
			return false
		}
		return true
	}
	return true
}

// GetMatchedEventsSkipped 返回因 matched_events 配置未发布的规则命中事件数
func (s *RuleEngineService) GetMatchedEventsSkipped() int64 {
	return s.matchedEventsSkipped.Load()
}

// unmatchedObserver 需要知道规则"不匹配"的动作处理器（有状态告警据此发布恢复事件，写入动作据此写入 reset_value）
type unmatchedObserver interface {
	ObserveUnmatched(point model.Point, rule *Rule, config map[string]interface{})
}

// notifyUnmatched 规则不匹配时通知有状态告警动作（配置了 for/resolve_on_recover）和配置了 reset_value 的写入动作，
// 检查只是几次 map 查找
func (s *RuleEngineService) notifyUnmatched(rule *Rule, point model.Point) {
	for i := range rule.Actions {
		action := &rule.Actions[i]
		switch {
		case action.Type == "alert" && AlertStatefulConfig(action.Config):
		case action.Type == "write" && writeHasReset(action.Config):
		default:
			continue
		}
		if h, ok := s.getActionHandler(action.Type); ok {
			if o, ok := h.(unmatchedObserver); ok {
				o.ObserveUnmatched(point, rule, action.Config)
			}
		}
	}
}

// applyActionResult 根据动作结果决定管道的下一步：返回 (下一个动作的输入, 终止原因)。
//   - filter 判定过滤：终止；
//   - transform 输出 transformed_point：作为后续输入；
//   - aggregate 产出结果：聚合结果点作为后续输入（以前后续动作拿到的仍是原始点，"聚合 → 告警"无法实现）；
//     窗口未产出结果：后续动作不执行。
func applyActionResult(actionType string, result *ActionResult, current model.Point) (model.Point, string) {
	if result == nil {
		return current, stopNone
	}
	output, ok := result.Output.(map[string]interface{})
	if !ok {
		if actionType == "aggregate" {
			return current, stopWindowPending
		}
		return current, stopNone
	}
	if f, ok := output["filtered"].(bool); ok && f {
		return current, stopFiltered
	}
	if actionType == "aggregate" {
		if p, ok := output[aggregatePointKey].(model.Point); ok {
			return p, stopNone
		}
		return current, stopWindowPending
	}
	switch tp := output["transformed_point"].(type) {
	case model.Point:
		return tp, stopNone
	case *model.Point:
		if tp != nil {
			return *tp, stopNone
		}
	}
	return current, stopNone
}

// processRuleTaskInternal 工作池调用的处理入口
func (s *RuleEngineService) processRuleTaskInternal(rule *Rule, point model.Point) error {
	return s.processRule(rule, point)
}

// executeAction 执行单个动作，返回动作结果。
// 处理器返回 Success=false 的结果时视为执行失败。动作统计只在这里记录一次。
func (s *RuleEngineService) executeAction(action *Action, point model.Point, rule *Rule) (*ActionResult, error) {
	actionStart := time.Now()
	var result *ActionResult
	var err error

	if handler, exists := s.getActionHandler(action.Type); exists {
		if action.Async && asyncApplies(action.Type) {
			// 后台执行：不阻塞后续动作，结果在后台记录到监控指标
			return s.runAsyncAction(handler, action, point, rule)
		}
		result, err = s.invokeWithOptions(handler, action, point, rule)
		if err == nil && result != nil && !result.Success {
			msg := result.Error
			if msg == "" {
				msg = "动作执行失败"
			}
			err = fmt.Errorf("%s", msg)
		}
		if err == nil && action.Type == "aggregate" && result != nil {
			// 聚合窗口产出结果时，结果点作为后续动作的输入（aggregate_point）；窗口未完成时后续动作不执行
			if output, ok := result.Output.(map[string]interface{}); ok {
				if aggregated, ok := output["aggregated"].(bool); ok && aggregated {
					var (
						rp   model.Point
						herr error
						ok   = true
					)
					switch ar := output["aggregate_result"].(type) {
					case *AggregateResult: // actions.AggregateHandler
						rp, herr = s.handleAggregateResult(ar, point, rule, action)
					case map[string]interface{}: // actions.OptimizedAggregateHandler
						rp, herr = s.handleOptimizedAggregateResult(ar, point, rule, action)
					default:
						ok = false
					}
					if herr != nil {
						log.Error().Err(herr).Msg("处理聚合结果失败")
					}
					if ok && rp.Key != "" {
						output[aggregatePointKey] = rp
					}
				}
			}
		}
	} else {
		// 没有注册处理器时：forward 有内置实现，其余动作报错。
		// 运行时 transform/filter/aggregate 由 actions.RegisterBuiltinHandlers 注册，alert 在 Start 中注册；
		// 以前 transform/alert 在这里各有一份简化的重复实现（transform 还直接拼接 NATS 主题），已删除。
		switch action.Type {
		case "forward":
			err = s.executeForwardAction(action, point, rule)
		case "aggregate", "transform", "filter", "alert":
			err = fmt.Errorf("%s 动作处理器未注册", action.Type)
		default:
			err = fmt.Errorf("不支持的动作类型: %s", action.Type)
		}
		result = &ActionResult{Type: action.Type, Success: err == nil}
		if err != nil {
			result.Error = err.Error()
		}
	}

	if result != nil {
		result.Duration = time.Since(actionStart)
	}
	if s.enableMetrics && s.monitor != nil {
		s.monitor.RecordActionExecution(action.Type, time.Since(actionStart), err == nil, err)
	}
	return result, err
}

// handleOptimizedAggregateResult 处理 OptimizedAggregateHandler 输出的 map 格式聚合结果
func (s *RuleEngineService) handleOptimizedAggregateResult(aggregateResult map[string]interface{}, originalPoint model.Point, rule *Rule, action *Action) (model.Point, error) {
	return s.handleAggregateResult(aggregateResultFromMap(aggregateResult), originalPoint, rule, action)
}

// aggregateResultFromMap 把 map 格式的聚合结果转换为 AggregateResult。
// functions 可能是 map[string]interface{} 或 map[string]float64（以前只识别前者，后者的结果值会丢失）。
func aggregateResultFromMap(m map[string]interface{}) *AggregateResult {
	r := &AggregateResult{Functions: map[string]interface{}{}}
	r.DeviceID, _ = m["device_id"].(string)
	r.Key, _ = m["key"].(string)
	r.Window, _ = m["window"].(string)
	r.Timestamp, _ = m["timestamp"].(time.Time)
	r.StartTime, _ = m["start_time"].(time.Time)
	r.EndTime, _ = m["end_time"].(time.Time)
	if c, ok := toInt(m["count"]); ok {
		r.Count = int64(c)
	} else if c, ok := m["count"].(int64); ok {
		r.Count = c
	}
	switch f := m["functions"].(type) {
	case map[string]interface{}:
		r.Functions = f
	case map[string]float64:
		for k, v := range f {
			r.Functions[k] = v
		}
	}
	return r
}

// formatOutputKey 格式化输出键
func (s *RuleEngineService) formatOutputKey(template string, point model.Point) string {
	if template == "" {
		return point.Key + "_processed"
	}

	// 模板变量：{{.Key}} / {{.key}} / {{key}} 为数据键，{{.DeviceID}} / {{.device_id}} 为设备 ID。
	// 以前只替换第一种出现的写法，且不支持设备 ID
	if !strings.Contains(template, "{{") {
		// 没有模板标记时按 sprintf 格式处理（兼容旧写法，例如 "%s_avg"）
		if strings.Contains(template, "%s") {
			return fmt.Sprintf(template, point.Key)
		}
		return template
	}
	result := strings.NewReplacer(
		"{{.Key}}", point.Key, "{{.key}}", point.Key, "{{key}}", point.Key,
		"{{.DeviceID}}", point.DeviceID, "{{.device_id}}", point.DeviceID, "{{device_id}}", point.DeviceID,
	).Replace(template)
	return result
}

// executeForwardAction 执行转发动作
func (s *RuleEngineService) executeForwardAction(action *Action, point model.Point, rule *Rule) error {
	config := action.Config

	if s.bus == nil {
		return fmt.Errorf("NATS连接未初始化")
	}

	// 获取目标主题。默认发布到 iot.rules.forward.<device>.<key>；
	// 以前默认发布到 iot.data.*，会被规则引擎再次消费形成死循环。
	subject, ok := config["subject"].(string)
	if !ok || subject == "" {
		subject = model.RuleOutputSubject("forward", point.DeviceID, point.Key)
	}

	// 准备转发数据（增加规则信息）
	forwardData := map[string]interface{}{
		"device_id": point.DeviceID,
		"key":       point.Key,
		"value":     point.Value,
		"type":      string(point.Type),
		"timestamp": point.Timestamp,
		"tags":      SafeValueForJSON(point.GetTagsCopy()), // 使用安全的JSON转换
		"rule_info": map[string]interface{}{
			"rule_id":   rule.ID,
			"rule_name": rule.Name,
			"action":    "forward",
		},
		"processed_at": time.Now(),
	}

	// 序列化并发送
	jsonData, err := json.Marshal(forwardData)
	if err != nil {
		return fmt.Errorf("序列化转发数据失败: %w", err)
	}

	if err := PublishRuleOutput(s.bus, subject, jsonData); err != nil {
		return fmt.Errorf("发送NATS消息失败: %w", err)
	}
	return nil
}

// publishPoint 发布规则产生的数据点（例如聚合结果）到 iot.rules.aggregate.<device>.<key>
func (s *RuleEngineService) publishPoint(point model.Point) error {
	data, err := json.Marshal(point)
	if err != nil {
		return fmt.Errorf("序列化数据点失败: %w", err)
	}
	subject := model.RuleOutputSubject("aggregate", point.DeviceID, point.Key)
	if err := PublishRuleOutput(s.bus, subject, data); err != nil {
		return fmt.Errorf("发布数据点失败: %w", err)
	}
	return nil
}

// loadInlineRules 加载配置中的内联规则
func (s *RuleEngineService) loadInlineRules() error {
	if len(s.config.Rules) == 0 {
		return nil
	}

	for _, rule := range s.config.Rules {
		if err := s.manager.SaveRule(rule); err != nil {
			log.Error().
				Err(err).
				Str("rule_id", rule.ID).
				Msg("保存内联规则失败")
		} else {
			log.Info().
				Str("rule_id", rule.ID).
				Msg("内联规则加载成功")

			// 更新规则索引
			if s.useRuleIndex && s.ruleIndex != nil {
				s.updateRuleIndex(rule, "add")
			}
		}
	}

	return nil
}

// watchRuleChanges 监控规则变化
func (s *RuleEngineService) watchRuleChanges() {
	defer s.wg.Done()

	// 检查热加载是否允许
	if s.config != nil && s.config.HotReload != nil && !s.config.HotReload.Enabled {
		log.Info().Msg("规则文件热加载已禁用，跳过文件监控")
		return
	}

	changesChan, err := s.manager.WatchChanges()
	if err != nil {
		log.Error().Err(err).Msg("监控规则变化失败")

		// 检查是否优雅降级
		if s.config != nil && s.config.HotReload != nil && s.config.HotReload.GracefulFallback {
			log.Warn().Msg("启用优雅降级，继续运行但不监控规则文件变更")
			return
		}

		// 非优雅模式下，记录错误后继续
		return
	}

	for {
		select {
		case <-s.ctx.Done():
			return
		case event := <-changesChan:
			ruleID := ""
			if event.Rule != nil {
				ruleID = event.Rule.ID
			}
			log.Info().
				Str("event_type", event.Type).
				Str("rule_id", ruleID).
				Msg("规则变化事件")

			// 更新规则索引（数据分发使用该索引）。以前这里匹配 "created"/"updated"/"deleted"，
			// 而管理器发出的是 "update"/"delete"，热加载的规则变更从未生效。
			if event.Rule != nil {
				switch event.Type {
				case RuleEventUpdate:
					s.updateRuleIndex(event.Rule, "update")
				case RuleEventDelete:
					s.updateRuleIndex(event.Rule, "remove")
				default:
					log.Warn().Str("event_type", event.Type).Msg("未知的规则变化事件类型")
				}
			}
		}
	}
}

// GetMonitor 获取监控器实例
func (s *RuleEngineService) GetMonitor() *RuleMonitor {
	return s.monitor
}

// GetMetrics 获取引擎监控指标
func (s *RuleEngineService) GetMetrics() *EngineMetrics {
	if s.monitor == nil {
		return &EngineMetrics{}
	}

	metrics := s.monitor.GetMetrics()

	// 更新当前规则统计
	if s.manager != nil {
		allRules := s.manager.ListRules()
		enabledRules := s.manager.GetEnabledRules()
		metrics.RulesTotal = int64(len(allRules))
		metrics.RulesEnabled = int64(len(enabledRules))
	}

	return metrics
}

// GetHealthStatus 获取健康状态
func (s *RuleEngineService) GetHealthStatus() HealthStatus {
	if s.monitor == nil {
		return HealthStatus{
			Status:  "unknown",
			Message: "监控器未初始化",
		}
	}
	return s.monitor.GetHealthStatus()
}

// GetErrors 获取最近的错误列表
func (s *RuleEngineService) GetErrors(limit int) []*RuleError {
	if s.monitor == nil {
		return []*RuleError{}
	}

	// 将MonitoringRuleError转换为RuleError
	monitoringErrors := s.monitor.GetErrors(limit)
	errors := make([]*RuleError, len(monitoringErrors))
	for i, monitoringError := range monitoringErrors {
		errors[i] = monitoringError.RuleError
	}
	return errors
}

// SetMetricsEnabled 设置是否启用监控
func (s *RuleEngineService) SetMetricsEnabled(enabled bool) {
	s.enableMetrics = enabled
}

// RegisterHealthChecker 注册健康检查器
func (s *RuleEngineService) RegisterHealthChecker(checker HealthChecker) {
	if s.monitor != nil {
		s.monitor.RegisterHealthChecker(checker)
	}
}

// GetMonitoringJSON 获取监控数据的JSON表示
func (s *RuleEngineService) GetMonitoringJSON() ([]byte, error) {
	if s.monitor == nil {
		return []byte("{}"), nil
	}
	return s.monitor.ToJSON()
}

// BuiltinAlertHandler 内建告警处理器 - 增强版
type BuiltinAlertHandler struct {
	natsConn  *nats.Conn
	evaluator *Evaluator

	mu          sync.Mutex
	throttleMap map[string]time.Time   // 节流：键 -> 上次告警时间
	states      map[string]*alertState // 有状态告警：键 -> 状态
	specCache   sync.Map               // 配置 map 地址 -> *alertSpecEntry
	stopCh      chan struct{}
	stopOnce    sync.Once
}

// Name 返回处理器名称
func (h *BuiltinAlertHandler) Name() string {
	return "BuiltinAlertHandler"
}

// Execute 执行告警动作。
//
// 配置项：
//   - level / message：级别和消息模板；
//   - condition：可选，对动作的输入点（例如前面聚合动作的结果）再判断一次，不满足时不告警；
//   - throttle：同一规则/设备/数据点的最小告警间隔（"5m" 或秒数）；
//   - for：条件需要持续成立多久才告警（"30s" 或秒数）；
//   - resolve_on_recover：条件不再成立时发布恢复事件（AlertResolvedSubject），Web 告警自动解决。
//
// 配置了 for 或 resolve_on_recover 时告警是有状态的：每次"异常→恢复"只告警一次，不再每个数据点都告警。
func (h *BuiltinAlertHandler) Execute(ctx context.Context, point model.Point, rule *Rule, config map[string]interface{}) (*ActionResult, error) {
	start := time.Now()
	spec, err := h.spec(config)
	if err != nil {
		return &ActionResult{Type: "alert", Success: false, Error: err.Error(), Duration: time.Since(start)}, nil
	}

	condTrue := true
	if spec.cond != nil {
		condTrue, err = h.evaluator.Evaluate(spec.cond, point)
		if err != nil {
			return &ActionResult{Type: "alert", Success: false, Error: fmt.Sprintf("告警条件评估失败: %v", err), Duration: time.Since(start)}, nil
		}
	}

	alertID := ""
	if spec.stateful() {
		if !condTrue {
			h.observeRecovered(point, rule, spec)
			return alertSkipped("condition_false", start), nil
		}
		var fire bool
		var status string
		alertID, fire, status = h.observeTrue(point, rule, spec)
		if !fire {
			return alertSkipped(status, start), nil
		}
	} else {
		if !condTrue {
			return alertSkipped("condition_false", start), nil
		}
		if spec.throttle > 0 && !h.tryThrottle(throttleKey(rule.ID, point), spec.throttle) {
			return &ActionResult{
				Type:     "alert",
				Success:  true,
				Duration: time.Since(start),
				Output:   map[string]interface{}{"throttled": true},
			}, nil
		}
		alertID = generateAlertID()
	}

	alert := &Alert{
		ID:        alertID,
		RuleID:    rule.ID,
		RuleName:  rule.Name,
		Level:     spec.level,
		Message:   h.parseMessageTemplate(spec.message, point, rule),
		DeviceID:  point.DeviceID,
		Key:       point.Key,
		Value:     point.Value,
		Timestamp: time.Now(),
		Tags:      point.GetTagsCopy(),
		Throttle:  spec.throttle,
		// Web 告警服务按这些通知渠道（ID 或名称）发送通知
		NotificationChannels: spec.notify,
	}

	// 发送告警到配置的通知渠道，并发布到 NATS（Web 告警服务订阅）
	results := h.sendToChannels(ctx, alert, spec.channels)
	h.publishToNATS(alert, spec.level)

	successCount := 0
	var errs []string
	for channel, result := range results {
		if result.Success {
			successCount++
		} else {
			errs = append(errs, fmt.Sprintf("%s: %s", channel, result.Error))
		}
	}
	success := successCount > 0 || len(results) == 0 // 如果没有配置通道，默认成功

	return &ActionResult{
		Type:     "alert",
		Success:  success,
		Error:    strings.Join(errs, "; "),
		Duration: time.Since(start),
		Output: map[string]interface{}{
			"alert_id":       alert.ID,
			"channels_sent":  successCount,
			"channels_total": len(results),
			"results":        results,
			"message":        alert.Message,
			"level":          alert.Level,
			"device_id":      alert.DeviceID,
			"key":            alert.Key,
			"value":          alert.Value,
		},
	}, nil
}

// parseMessageTemplate 解析消息模板，支持简单的占位符替换
func (h *BuiltinAlertHandler) parseMessageTemplate(templateStr string, point model.Point, rule *Rule) string {
	if templateStr == "" {
		return templateStr
	}

	message := templateStr

	// 替换基本变量
	replacements := map[string]string{
		"{{.RuleName}}":  rule.Name,
		"{{.RuleID}}":    rule.ID,
		"{{.DeviceID}}":  point.DeviceID,
		"{{.Key}}":       point.Key,
		"{{.Value}}":     displayValue(point.Value, point.Key),
		"{{.Type}}":      string(point.Type),
		"{{.Timestamp}}": point.Timestamp.Format("2006-01-02 15:04:05"),
	}

	for placeholder, value := range replacements {
		message = strings.ReplaceAll(message, placeholder, value)
	}

	// 处理复杂值的嵌套路径 (如 {{.value.speed}}, {{.value.magnitude}})
	message = h.replaceNestedValuePaths(message, point.Value)

	// 替换标签
	pointTags := point.GetTagsSafe()
	for key, value := range pointTags {
		placeholder := fmt.Sprintf("{{.Tags.%s}}", key)
		message = strings.ReplaceAll(message, placeholder, value)
	}

	return message
}

// 经纬度的数据键或字段路径
var coordinateName = regexp.MustCompile(`(?i)((^|[._\s-])(lat|lng|lon|latitude|longitude)|纬度|经度)$`)

// displayValue 告警文字里的数值最多保留 2 位小数，经纬度 6 位（只影响文字，告警的 value 字段仍是原值）
func displayValue(v interface{}, name string) string {
	scale := 100.0
	if coordinateName.MatchString(name) {
		scale = 1e6
	}
	switch f := v.(type) {
	case float64:
		v = roundTo(f, scale)
	case float32:
		v = roundTo(float64(f), scale)
	}
	return fmt.Sprintf("%v", v)
}

func roundTo(f, scale float64) float64 {
	if f == math.Trunc(f) || math.IsNaN(f) {
		return f
	}
	return math.Round(f*scale)/scale + 0 // + 0 把 -0 变成 0
}

// replaceNestedValuePaths 处理嵌套值路径的替换，支持{{.value.field}}格式
func (h *BuiltinAlertHandler) replaceNestedValuePaths(message string, value interface{}) string {
	// 使用正则表达式匹配 {{.value.xxx}} 模式
	re := regexp.MustCompile(`\{\{\.value\.([^}]+)\}\}`)
	matches := re.FindAllStringSubmatch(message, -1)

	for _, match := range matches {
		if len(match) < 2 {
			continue
		}

		placeholder := match[0] // 完整的占位符，如 {{.value.speed}}
		fieldPath := match[1]   // 字段路径，如 speed

		// 尝试从value中提取字段值
		fieldValue := h.extractFieldFromValue(value, fieldPath)
		if fieldValue != nil {
			message = strings.ReplaceAll(message, placeholder, displayValue(fieldValue, fieldPath))
		}
	}

	return message
}

// extractFieldFromValue 从复杂值中提取指定字段
func (h *BuiltinAlertHandler) extractFieldFromValue(value interface{}, fieldPath string) interface{} {
	if value == nil {
		return nil
	}

	// 尝试将value转换为map[string]interface{}
	if valueMap, ok := value.(map[string]interface{}); ok {
		if fieldValue, exists := valueMap[fieldPath]; exists {
			return fieldValue
		}
		// 尝试不区分大小写的匹配
		for key, val := range valueMap {
			if strings.EqualFold(key, fieldPath) {
				return val
			}
		}
	}

	// 尝试JSON解析
	// 情况1: value是JSON字符串
	if jsonStr, ok := value.(string); ok {
		var valueMap map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &valueMap); err == nil {
			if fieldValue, exists := valueMap[fieldPath]; exists {
				return fieldValue
			}
			// 尝试不区分大小写的匹配
			for key, val := range valueMap {
				if strings.EqualFold(key, fieldPath) {
					return val
				}
			}
		}
	}

	// 情况2: value是其他类型，尝试通过Marshal/Unmarshal处理
	if valueBytes, err := json.Marshal(value); err == nil {
		var valueMap map[string]interface{}
		if err := json.Unmarshal(valueBytes, &valueMap); err == nil {
			if fieldValue, exists := valueMap[fieldPath]; exists {
				return fieldValue
			}
			// 尝试不区分大小写的匹配
			for key, val := range valueMap {
				if strings.EqualFold(key, fieldPath) {
					return val
				}
			}
		}
	}

	// 使用反射处理结构体字段
	return h.extractFieldUsingReflection(value, fieldPath)
}

// extractFieldUsingReflection 使用反射从结构体中提取字段
func (h *BuiltinAlertHandler) extractFieldUsingReflection(value interface{}, fieldPath string) interface{} {
	if value == nil {
		return nil
	}

	v := reflect.ValueOf(value)

	// 如果是指针，解引用
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}

	// 只处理结构体
	if v.Kind() != reflect.Struct {
		return nil
	}

	// 查找字段（不区分大小写）
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		fieldName := field.Name

		// 检查字段名（不区分大小写）
		if strings.EqualFold(fieldName, fieldPath) {
			fieldValue := v.Field(i)
			if fieldValue.CanInterface() {
				return fieldValue.Interface()
			}
		}

		// 检查JSON标签
		if jsonTag := field.Tag.Get("json"); jsonTag != "" {
			jsonName := strings.Split(jsonTag, ",")[0]
			if strings.EqualFold(jsonName, fieldPath) {
				fieldValue := v.Field(i)
				if fieldValue.CanInterface() {
					return fieldValue.Interface()
				}
			}
		}
	}

	return nil
}

// sendToChannels 发送到多个通道
func (h *BuiltinAlertHandler) sendToChannels(ctx context.Context, alert *Alert, channels []ChannelConfig) map[string]ChannelResult {
	results := make(map[string]ChannelResult)
	if len(channels) == 0 {
		channels = []ChannelConfig{{Type: "console"}}
	}

	for i, channel := range channels {
		channelKey := fmt.Sprintf("%s_%d", channel.Type, i)
		start := time.Now()
		var err error

		switch channel.Type {
		case "console":
			err = h.sendConsoleAlert(alert)
		case "webhook":
			// 异步发送：同步发送时目标慢或不可达会让规则 worker 卡住最长 10 秒，
			// 同一分片上所有设备的数据都会积压甚至被丢弃
			cfg := channel.Config
			err = sendNotificationAsync("webhook", alert, func(ctx context.Context, a *Alert) error { return h.sendWebhookAlert(ctx, a, cfg) })
		case "nats":
			err = h.sendNATSAlert(alert, channel.Config)
		case "email":
			cfg := channel.Config
			err = sendNotificationAsync("email", alert, func(ctx context.Context, a *Alert) error { return h.sendEmailAlert(ctx, a, cfg) })
		case "sms":
			cfg := channel.Config
			err = sendNotificationAsync("sms", alert, func(ctx context.Context, a *Alert) error { return h.sendSMSAlert(ctx, a, cfg) })
		default:
			err = fmt.Errorf("不支持的通知渠道: %s", channel.Type)
		}

		results[channelKey] = ChannelResult{
			Success: err == nil,
			Error: func() string {
				if err != nil {
					return err.Error()
				}
				return ""
			}(),
			Duration: time.Since(start),
		}
	}

	return results
}

// parseChannels 解析并校验告警的通知渠道：每一项可以是渠道类型字符串（"console"）或 {type, config} 对象。
// 以前只认对象，示例规则中的 ["console"] 每次告警都报"格式错误"后退回默认渠道
func parseChannels(v interface{}) ([]ChannelConfig, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]interface{})
	if !ok {
		data, err := json.Marshal(v)
		if err != nil || json.Unmarshal(data, &list) != nil {
			return nil, fmt.Errorf("channels 必须是数组")
		}
	}
	out := make([]ChannelConfig, 0, len(list))
	for i, item := range list {
		var ch ChannelConfig
		switch x := item.(type) {
		case string:
			ch.Type = x
		case map[string]interface{}:
			ch.Type, _ = x["type"].(string)
			ch.Config, _ = x["config"].(map[string]interface{})
			if e, ok := x["enabled"].(bool); ok && !e {
				continue
			}
		default:
			return nil, fmt.Errorf("channels[%d] 必须是渠道类型字符串或 {type, config} 对象", i)
		}
		if ch.Config == nil {
			ch.Config = map[string]interface{}{}
		}
		if err := validateChannel(ch); err != nil {
			return nil, fmt.Errorf("channels[%d] (%s): %w", i, ch.Type, err)
		}
		out = append(out, ch)
	}
	return out, nil
}

func validateChannel(ch ChannelConfig) error {
	switch ch.Type {
	case "console":
		return nil
	case "webhook":
		if u, _ := ch.Config["url"].(string); u == "" {
			return fmt.Errorf("缺少 url")
		}
		return nil
	case "nats":
		if subj, _ := ch.Config["subject"].(string); subj == "" {
			return fmt.Errorf("缺少 subject")
		}
		return nil
	case "email":
		_, err := notify.EmailConfigFromMap(ch.Config)
		return err
	case "sms":
		_, err := notify.SMSConfigFromMap(ch.Config)
		return err
	case "":
		return fmt.Errorf("缺少渠道类型")
	}
	return fmt.Errorf("不支持的通知渠道（可选 console、webhook、nats、email、sms）")
}

// publishToNATS 发布到NATS
func (h *BuiltinAlertHandler) publishToNATS(alert *Alert, level string) {
	if h.natsConn != nil {
		data, err := json.Marshal(alert)
		if err == nil {
			subjects := []string{
				"iot.alerts.triggered",
				fmt.Sprintf("iot.alerts.triggered.%s", level),
			}

			for _, subject := range subjects {
				if err := h.natsConn.Publish(subject, data); err != nil {
					log.Error().Err(err).Str("subject", subject).Msg("发布告警到NATS失败")
				} else {
					log.Debug().Str("alert_id", alert.ID).Str("subject", subject).Str("level", level).Msg("告警发布到NATS成功")
				}
			}
		}
	}
}

// sendConsoleAlert 发送控制台告警
func (h *BuiltinAlertHandler) sendConsoleAlert(alert *Alert) error {
	switch alert.Level {
	case "critical", "error":
		log.Error().
			Str("alert_id", alert.ID).
			Str("rule_id", alert.RuleID).
			Str("rule_name", alert.RuleName).
			Str("device_id", alert.DeviceID).
			Str("key", alert.Key).
			Interface("value", alert.Value).
			Interface("tags", alert.Tags).
			Msg(alert.Message)
	case "warning":
		log.Warn().
			Str("alert_id", alert.ID).
			Str("rule_id", alert.RuleID).
			Str("rule_name", alert.RuleName).
			Str("device_id", alert.DeviceID).
			Str("key", alert.Key).
			Interface("value", alert.Value).
			Interface("tags", alert.Tags).
			Msg(alert.Message)
	default:
		log.Info().
			Str("alert_id", alert.ID).
			Str("rule_id", alert.RuleID).
			Str("rule_name", alert.RuleName).
			Str("device_id", alert.DeviceID).
			Str("key", alert.Key).
			Interface("value", alert.Value).
			Interface("tags", alert.Tags).
			Msg(alert.Message)
	}

	return nil
}

// sendWebhookAlert 发送Webhook告警
func (h *BuiltinAlertHandler) sendWebhookAlert(ctx context.Context, alert *Alert, config map[string]interface{}) error {
	url, ok := config["url"].(string)
	if !ok || url == "" {
		return fmt.Errorf("webhook URL未配置")
	}

	payload := map[string]interface{}{
		"alert_id":  alert.ID,
		"rule_id":   alert.RuleID,
		"rule_name": alert.RuleName,
		"level":     alert.Level,
		"message":   alert.Message,
		"device_id": alert.DeviceID,
		"key":       alert.Key,
		"value":     alert.Value,
		"tags":      alert.Tags,
		"timestamp": alert.Timestamp.Unix(),
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化数据失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(string(data)))
	if err != nil {
		return fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "IoT-Gateway-Rules-Engine")

	if token, ok := config["token"].(string); ok && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := webhookClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook响应错误: %d", resp.StatusCode)
	}

	return nil
}

// maxConcurrentNotifications 同时进行的告警通知（webhook、邮件、短信）上限，超出时丢弃并记录错误
const maxConcurrentNotifications = 32

var (
	notifySem     = make(chan struct{}, maxConcurrentNotifications)
	webhookClient = &http.Client{Timeout: 10 * time.Second}
	notifyDropped atomic.Int64
)

// sendNotificationAsync 在后台发送通知，返回值只表示是否成功提交。
// 同步发送时目标慢或不可达会让规则 worker 卡住，同一分片上所有设备的数据都会积压
func sendNotificationAsync(kind string, alert *Alert, send func(ctx context.Context, a *Alert) error) error {
	select {
	case notifySem <- struct{}{}:
	default:
		n := notifyDropped.Add(1)
		return fmt.Errorf("告警通知并发数已达上限 %d，已丢弃（累计 %d）", maxConcurrentNotifications, n)
	}
	cp := *alert
	go func() {
		defer func() { <-notifySem }()
		ctx, cancel := context.WithTimeout(context.Background(), notify.DefaultTimeout)
		defer cancel()
		if err := send(ctx, &cp); err != nil {
			log.Warn().Err(err).Str("channel", kind).Str("alert_id", cp.ID).Str("rule_id", cp.RuleID).Msg("发送告警通知失败")
		} else {
			log.Debug().Str("channel", kind).Str("alert_id", cp.ID).Msg("告警通知已发送")
		}
	}()
	return nil
}

// sendNATSAlert 发送NATS告警
func (h *BuiltinAlertHandler) sendNATSAlert(alert *Alert, config map[string]interface{}) error {
	subject, ok := config["subject"].(string)
	if !ok || subject == "" {
		subject = "alerts.default"
	}

	data, err := json.Marshal(alert)
	if err != nil {
		return fmt.Errorf("序列化NATS消息失败: %w", err)
	}

	if h.natsConn != nil {
		return h.natsConn.Publish(subject, data)
	}

	return fmt.Errorf("NATS连接未初始化")
}

// sendEmailAlert 发送邮件告警（配置见 notify.EmailConfigFromMap；subject 可选，支持消息模板变量）
func (h *BuiltinAlertHandler) sendEmailAlert(ctx context.Context, alert *Alert, config map[string]interface{}) error {
	cfg, err := notify.EmailConfigFromMap(config)
	if err != nil {
		return err
	}
	subject := fmt.Sprintf("[%s] %s", strings.ToUpper(alert.Level), alert.RuleName)
	if tpl, _ := config["subject"].(string); tpl != "" {
		subject = alertTemplate(tpl, alert)
	}
	return notify.SendEmail(ctx, cfg, subject, alertEmailBody(alert))
}

// sendSMSAlert 发送短信告警（配置见 notify.SMSConfigFromMap）
func (h *BuiltinAlertHandler) sendSMSAlert(ctx context.Context, alert *Alert, config map[string]interface{}) error {
	cfg, err := notify.SMSConfigFromMap(config)
	if err != nil {
		return err
	}
	return notify.SendSMS(ctx, webhookClient, cfg, fmt.Sprintf("[%s] %s", strings.ToUpper(alert.Level), alert.Message))
}

// alertTemplate 替换邮件主题中的变量
func alertTemplate(tpl string, a *Alert) string {
	return strings.NewReplacer("{{.Level}}", a.Level, "{{.RuleName}}", a.RuleName, "{{.RuleID}}", a.RuleID,
		"{{.DeviceID}}", a.DeviceID, "{{.Key}}", a.Key, "{{.Message}}", a.Message, "{{.Value}}", displayValue(a.Value, a.Key)).Replace(tpl)
}

func alertEmailBody(a *Alert) string {
	e := html.EscapeString
	return fmt.Sprintf(`<h3>%s</h3><table cellpadding="4">
<tr><td>级别</td><td>%s</td></tr><tr><td>规则</td><td>%s (%s)</td></tr>
<tr><td>设备</td><td>%s</td></tr><tr><td>数据点</td><td>%s</td></tr><tr><td>值</td><td>%s</td></tr>
<tr><td>时间</td><td>%s</td></tr></table>`,
		e(a.Message), e(a.Level), e(a.RuleName), e(a.RuleID), e(a.DeviceID), e(a.Key), e(fmt.Sprint(a.Value)),
		a.Timestamp.Format("2006-01-02 15:04:05"))
}

// ChannelConfig 通知渠道配置
type ChannelConfig struct {
	Type   string                 `json:"type"`
	Config map[string]interface{} `json:"config"`
}

// ChannelResult 渠道发送结果
type ChannelResult struct {
	Success  bool          `json:"success"`
	Error    string        `json:"error,omitempty"`
	Duration time.Duration `json:"duration"`
}

// generateAlertID 生成告警ID
func generateAlertID() string {
	return fmt.Sprintf("alert_%d", time.Now().UnixNano())
}

// rebuildRuleIndex 重新构建规则索引
func (s *RuleEngineService) rebuildRuleIndex() {
	if s.ruleIndex == nil {
		log.Warn().Msg("规则索引未初始化，跳过重建")
		return
	}

	start := time.Now()

	// 清空现有索引
	s.ruleIndex.Clear()

	// 获取所有启用的规则
	rules := s.manager.GetEnabledRules()

	// 添加规则到索引
	for _, rule := range rules {
		s.ruleIndex.AddRule(rule)
	}

	duration := time.Since(start)
	stats := s.ruleIndex.GetStats()

	log.Info().
		Int("rules_indexed", len(rules)).
		Dur("build_time", duration).
		Interface("index_stats", stats).
		Msg("🔍 规则索引重建完成")
}

// updateRuleIndex 更新规则索引（当规则变化时调用）
func (s *RuleEngineService) updateRuleIndex(rule *Rule, operation string) {
	if !s.useRuleIndex || s.ruleIndex == nil {
		return
	}

	switch operation {
	case "add", "update":
		s.ruleIndex.AddRule(rule)
		log.Debug().
			Str("rule_id", rule.ID).
			Str("operation", operation).
			Msg("更新规则索引")
	case "remove":
		s.ruleIndex.RemoveRule(rule)
		log.Debug().
			Str("rule_id", rule.ID).
			Str("operation", operation).
			Msg("从规则索引中移除")
	}
}

// GetRuleIndexStats 获取规则索引统计信息
func (s *RuleEngineService) GetRuleIndexStats() map[string]interface{} {
	if !s.useRuleIndex || s.ruleIndex == nil {
		return map[string]interface{}{
			"enabled": false,
			"reason":  "规则索引未启用或未初始化",
		}
	}

	stats := s.ruleIndex.GetStats()
	stats["enabled"] = true
	stats["use_rule_index"] = s.useRuleIndex

	return stats
}

// publishRuleEvent 发布规则执行事件到NATS
func (s *RuleEngineService) publishRuleEvent(eventType string, rule *Rule, point model.Point, eventData map[string]interface{}) {
	if s.bus == nil {
		return
	}

	// 构建事件数据 - Go 1.24增强版：在调用点增加额外保护
	// 使用专门的安全包装器处理潜在的并发map访问
	safePointTags := safeExtractMapForEventPublishing(point.GetTagsCopy())

	event := map[string]interface{}{
		"event_type": eventType,
		"timestamp":  time.Now(),
		"rule": map[string]interface{}{
			"id":       rule.ID,
			"name":     rule.Name,
			"priority": rule.Priority,
			"enabled":  rule.Enabled,
		},
		"data_point": map[string]interface{}{
			"device_id": point.DeviceID,
			"key":       point.Key,
			"value":     SafeValueForJSON(point.Value),
			"type":      string(point.Type),
			"timestamp": point.Timestamp,
			"tags":      safePointTags, // 使用预处理的安全tags
		},
	}

	// 合并事件特定数据，确保安全
	for key, value := range eventData {
		event[key] = SafeValueForJSON(value)
	}

	// 序列化事件数据
	eventJSON, err := json.Marshal(event)
	if err != nil {
		log.Error().Err(err).Str("event_type", eventType).Msg("序列化规则事件失败")
		return
	}

	// 确定发布主题
	subject := fmt.Sprintf("iot.rules.%s", eventType)

	// 发布事件
	if err := s.bus.Publish(subject, eventJSON); err != nil {
		log.Error().
			Err(err).
			Str("subject", subject).
			Str("event_type", eventType).
			Str("rule_id", rule.ID).
			Msg("发布规则事件失败")
	} else {
		log.Debug().
			Str("subject", subject).
			Str("event_type", eventType).
			Str("rule_id", rule.ID).
			Int("bytes", len(eventJSON)).
			Msg("规则事件发布成功")
	}
}
