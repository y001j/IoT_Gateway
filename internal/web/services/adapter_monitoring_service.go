package services

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/pkg/northbound"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

// noDataThreshold 运行中的适配器超过这么久没有数据时，诊断给出警告
const noDataThreshold = 2 * time.Minute

// AdapterMonitoringService 适配器监控服务。状态在查询时从插件实例读取。
// 以前后台定时缓存一份，停用的实例看不到，健康状态和响应时间多为推测值
type AdapterMonitoringService struct {
	pluginManager plugin.PluginManager
	// flows 按需统计的数据流（见 dataFlowTracker）
	flows *dataFlowTracker

	// 监控配置
	metricsInterval   time.Duration
	retentionDuration time.Duration

	// 停止信号
	ctx    context.Context
	cancel context.CancelFunc
}

// instanceSnapshot 一个插件实例当前的状态和指标
type instanceSnapshot struct {
	plugin.InstanceStatus
	health, healthMessage string
	count, errors         int64 // 适配器：采集的数据点数；连接器：发布次数
	lastData              time.Time
	lastError             string
	responseMS            float64
}

// RestartAdapter 通过插件管理器重启适配器
func (s *AdapterMonitoringService) RestartAdapter(name string) error {
	if s.pluginManager == nil {
		return fmt.Errorf("插件管理器不可用")
	}
	for _, inst := range s.pluginManager.InstanceStatuses() {
		if inst.Name == name && inst.Kind == string(plugin.TypeAdapter) {
			return s.pluginManager.RestartPlugin(name)
		}
	}
	return fmt.Errorf("适配器 %s 不存在", name)
}

// NewAdapterMonitoringService 创建适配器监控服务
func NewAdapterMonitoringService(pluginManager plugin.PluginManager, natsConn *nats.Conn) *AdapterMonitoringService {
	ctx, cancel := context.WithCancel(context.Background())

	service := &AdapterMonitoringService{
		pluginManager:     pluginManager,
		flows:             newDataFlowTracker(natsConn),
		metricsInterval:   10 * time.Second,
		retentionDuration: 24 * time.Hour,
		ctx:               ctx,
		cancel:            cancel,
	}

	// 启动监控协程
	go service.startMonitoring()

	return service
}

// startMonitoring 周期性记录数据流快照
func (s *AdapterMonitoringService) startMonitoring() {
	ticker := time.NewTicker(s.metricsInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.flows.snapshot(now)
			s.flows.stopIfIdle(now)
			s.cleanupOldMetrics()
		}
	}
}

// cleanupOldMetrics 清理长时间没有数据的序列
func (s *AdapterMonitoringService) cleanupOldMetrics() {
	s.flows.cleanup(time.Now(), s.retentionDuration)
}

// snapshot 读取一个实例的状态
func (s *AdapterMonitoringService) snapshot(inst plugin.InstanceStatus) instanceSnapshot {
	snap := instanceSnapshot{InstanceStatus: inst}
	switch {
	case !inst.Running && inst.Enabled:
		snap.health, snap.healthMessage = "unhealthy", "已启用但未运行（启动失败或已被停止）"
		return snap
	case !inst.Running:
		snap.health, snap.healthMessage = "unknown", "未启用"
		return snap
	}
	snap.health, snap.healthMessage = "unknown", "该插件不提供健康检查"

	var component interface{}
	if inst.Kind == string(plugin.TypeAdapter) {
		if a, ok := s.pluginManager.GetAdapter(inst.Name); ok {
			component = a
		}
	} else if sink, ok := s.pluginManager.GetSink(inst.Name); ok {
		component = sink
	}

	switch h := component.(type) {
	case interface {
		Health() (southbound.HealthStatus, error)
	}:
		if st, err := h.Health(); err != nil {
			snap.health, snap.healthMessage = "unhealthy", fmt.Sprintf("健康检查失败: %v", err)
		} else {
			snap.health, snap.healthMessage = st.Status, st.Message
		}
	case interface {
		Health() (northbound.SinkHealthStatus, error)
	}:
		if st, err := h.Health(); err != nil {
			snap.health, snap.healthMessage = "unhealthy", fmt.Sprintf("健康检查失败: %v", err)
		} else {
			snap.health, snap.healthMessage = st.Status, st.Message
		}
	}

	if raw, err := plugin.ReadInstanceMetrics(component); err == nil {
		switch v := raw.(type) {
		case southbound.AdapterMetrics:
			snap.count, snap.errors = v.DataPointsCollected, v.ErrorsCount
			snap.lastData, snap.lastError, snap.responseMS = v.LastDataPointTime, v.LastError, v.AverageResponseTime
		case northbound.SinkMetrics:
			snap.count, snap.errors = v.MessagesPublished, v.ErrorsCount
			snap.lastData, snap.lastError, snap.responseMS = v.LastPublishTime, v.LastError, v.AverageResponseTime
		}
	}
	return snap
}

func (i instanceSnapshot) status() string {
	if i.Running {
		return "running"
	}
	return "stopped"
}

func (i instanceSnapshot) uptimeSeconds(now time.Time) int64 {
	if i.StartedAt == nil {
		return 0
	}
	return int64(now.Sub(*i.StartedAt).Seconds())
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// GetAdapterStatus 返回所有适配器和连接器实例（包括未启用的）的状态
func (s *AdapterMonitoringService) GetAdapterStatus() ([]models.AdapterStatus, []models.SinkStatus, models.ConnectionOverview, error) {
	adapters := []models.AdapterStatus{}
	sinks := []models.SinkStatus{}
	if s.pluginManager == nil {
		return adapters, sinks, models.ConnectionOverview{}, fmt.Errorf("插件管理器不可用")
	}
	now := time.Now()
	var counted []instanceSnapshot
	instances := s.pluginManager.InstanceStatuses()
	sort.Slice(instances, func(i, j int) bool { return instances[i].Name < instances[j].Name })
	for _, inst := range instances {
		snap := s.snapshot(inst)
		if inst.Counted() {
			counted = append(counted, snap)
		}
		if inst.Kind == string(plugin.TypeAdapter) {
			adapters = append(adapters, models.AdapterStatus{
				Name: inst.Name, Type: inst.Type, Status: snap.status(),
				Health: snap.health, HealthMessage: snap.healthMessage,
				StartTime: inst.StartedAt, LastDataTime: optionalTime(snap.lastData),
				ConnectionUptime: snap.uptimeSeconds(now), DataPointsCount: snap.count,
				ErrorsCount: snap.errors, LastError: snap.lastError, ResponseTimeMS: snap.responseMS,
			})
		} else {
			sinks = append(sinks, models.SinkStatus{
				Name: inst.Name, Type: inst.Type, Status: snap.status(),
				Health: snap.health, HealthMessage: snap.healthMessage,
				StartTime: inst.StartedAt, LastPublishTime: optionalTime(snap.lastData),
				ConnectionUptime: snap.uptimeSeconds(now), MessagesPublished: snap.count,
				ErrorsCount: snap.errors, LastError: snap.lastError, ResponseTimeMS: snap.responseMS,
			})
		}
	}
	return adapters, sinks, buildConnectionOverview(counted), nil
}

// Diagnose 按实例的实际状态给出诊断结果，实例不存在时返回 false
func (s *AdapterMonitoringService) Diagnose(name string) (models.AdapterDiagnostics, bool) {
	d := models.AdapterDiagnostics{AdapterName: name, HealthChecks: []models.HealthCheckResult{}, Recommendations: []string{}}
	if s.pluginManager == nil {
		return d, false
	}
	for _, inst := range s.pluginManager.InstanceStatuses() {
		if inst.Name != name || inst.Kind != string(plugin.TypeAdapter) {
			continue
		}
		now := time.Now()
		snap := s.snapshot(inst)
		add := func(check, status, msg, advice string) {
			d.HealthChecks = append(d.HealthChecks, models.HealthCheckResult{CheckName: check, Status: status, Message: msg, Timestamp: now})
			if status != "pass" && advice != "" {
				d.Recommendations = append(d.Recommendations, advice)
			}
		}

		if !inst.External {
			if cfg, ok := s.pluginManager.InstanceConfig(name); ok {
				if err := s.pluginManager.ValidateInstanceConfig(name, cfg); err != nil {
					add("配置校验", "fail", err.Error(), "按错误信息修改该实例的配置")
				} else {
					add("配置校验", "pass", "配置通过校验", "")
				}
			}
		}
		if !inst.Running {
			status := "warn"
			if inst.Enabled {
				status = "fail"
			}
			add("运行状态", status, snap.healthMessage, "启动该实例，启动失败时查看网关日志")
			return d, true
		}
		add("运行状态", "pass", "正在运行", "")

		level := map[string]string{"healthy": "pass", "unhealthy": "fail"}[snap.health]
		if level == "" {
			level = "warn"
		}
		add("健康状态", level, snap.healthMessage, "根据健康检查信息排查连接和设备")

		switch {
		case snap.lastData.IsZero():
			add("数据采集", "warn", "启动后还没有记录到数据", "确认设备在线且采集配置正确")
		case now.Sub(snap.lastData) > noDataThreshold:
			add("数据采集", "warn", fmt.Sprintf("最近一次数据在 %s 前", now.Sub(snap.lastData).Round(time.Second)), "确认数据源仍在发送数据")
		default:
			add("数据采集", "pass", fmt.Sprintf("累计 %d，最近一次在 %s 前", snap.count, now.Sub(snap.lastData).Round(time.Second)), "")
		}

		if snap.errors > 0 {
			msg := fmt.Sprintf("累计 %d 个错误", snap.errors)
			if snap.lastError != "" {
				msg += "，最后一次: " + snap.lastError
			}
			add("错误记录", "warn", msg, "查看网关日志中该实例的错误")
		} else {
			add("错误记录", "pass", "没有记录到错误", "")
		}
		return d, true
	}
	return d, false
}

// GetDataFlowMetrics 获取数据流指标。首次调用时开始统计（按需订阅），
// 时间范围早于统计开始时从统计开始计算速率。
func (s *AdapterMonitoringService) GetDataFlowMetrics(timeRange string) ([]models.DataFlowMetrics, error) {
	duration, err := time.ParseDuration(timeRange)
	if err != nil || duration <= 0 {
		duration = time.Hour // 默认1小时
	}
	if err := s.flows.ensureSubscribed(); err != nil {
		return nil, err
	}
	return s.flows.metrics(duration, time.Now()), nil
}

// buildConnectionOverview 构建连接概览（只统计启用或运行中的实例）
func buildConnectionOverview(instances []instanceSnapshot) models.ConnectionOverview {
	var o models.ConnectionOverview
	var unknown, degraded int
	for _, i := range instances {
		if i.Running && i.health == "unknown" {
			unknown++
		}
		if i.Running && i.health == "degraded" {
			degraded++
		}
		healthy := i.Running && i.health == "healthy"
		if i.Kind == string(plugin.TypeAdapter) {
			o.TotalAdapters++
			if i.Running {
				o.RunningAdapters++
			}
			if healthy {
				o.HealthyAdapters++
			}
		} else {
			o.TotalSinks++
			if i.Running {
				o.RunningSinks++
			}
			if healthy {
				o.HealthySinks++
			}
		}
	}
	total, running := o.TotalAdapters+o.TotalSinks, o.RunningAdapters+o.RunningSinks
	healthy := o.HealthyAdapters + o.HealthySinks
	switch {
	case total == 0:
		o.SystemHealth = "stopped"
	case healthy == total:
		o.SystemHealth = "healthy"
	case unknown == total:
		o.SystemHealth = "unknown"
	case healthy > 0 || degraded > 0 || unknown > 0:
		o.SystemHealth = "degraded"
	default:
		o.SystemHealth = "unhealthy"
	}
	o.ActiveConnections = running
	return o
}

// Stop 停止监控服务
func (s *AdapterMonitoringService) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.flows.stop()
}
