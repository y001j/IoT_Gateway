package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/y001j/IoT_Gateway/internal/plugin"
	"github.com/y001j/IoT_Gateway/internal/rules"
	"github.com/y001j/IoT_Gateway/internal/utils"
	"github.com/y001j/IoT_Gateway/internal/video"
	"github.com/y001j/IoT_Gateway/pkg/southbound"
)

// ComponentHealth 单个组件的健康状态
type ComponentHealth struct {
	Status  string `json:"status"` // healthy | degraded | unhealthy
	Message string `json:"message,omitempty"`
}

// HealthReport 健康检查结果
type HealthReport struct {
	Status     string                     `json:"status"`
	Timestamp  string                     `json:"timestamp"`
	Components map[string]ComponentHealth `json:"components"`
}

// HealthStatus 汇总各组件的真实健康状态。
// 以前 /health 固定返回 healthy，无法用于监控探针。
//
//   - NATS 未连接：unhealthy（HTTP 503）
//   - 运行时尚未启动完成：unhealthy
//   - 有适配器/连接器未运行、适配器连不上数据源、出现 slow consumer 丢消息：degraded（HTTP 200）
func (rt *Runtime) HealthStatus() HealthReport {
	report := HealthReport{
		Status:     "healthy",
		Timestamp:  time.Now().Format(time.RFC3339),
		Components: map[string]ComponentHealth{},
	}
	worst := 0 // 0 healthy, 1 degraded, 2 unhealthy
	set := func(name string, level int, msg string) {
		status := []string{"healthy", "degraded", "unhealthy"}[level]
		report.Components[name] = ComponentHealth{Status: status, Message: msg}
		if level > worst {
			worst = level
		}
	}

	if rt.Bus == nil || !rt.Bus.IsConnected() {
		set("nats", 2, "NATS 未连接")
	} else if drops := rt.slowConsumerDrops.Load(); drops > 0 {
		set("nats", 1, fmt.Sprintf("发生过 %d 次 slow consumer（消息被丢弃）", drops))
	} else {
		set("nats", 0, "")
	}

	if level, msg, ok := rt.mqttHealth(); ok {
		set("mqtt", level, msg)
	}

	if !rt.started.Load() {
		set("runtime", 2, "服务尚未启动完成")
	} else {
		set("runtime", 0, "")
	}

	if rt.PluginMgr != nil {
		if rt.V != nil && rt.V.GetBool("gateway.require_pipeline_heartbeat") && !rt.PluginMgr.PipelineAlive() {
			set("pipeline", 2, "采集管道心跳超时")
		} else if rt.PluginMgr.PipelineAlive() {
			set("pipeline", 0, "")
		}
		// 按配置的实例统计；没有被配置使用的插件类型不影响健康状态
		var total, running int
		var stopped []string
		for _, inst := range rt.PluginMgr.InstanceStatuses() {
			if !inst.Counted() {
				continue
			}
			total++
			if inst.Running {
				running++
			} else {
				stopped = append(stopped, inst.Name)
			}
		}
		// /health 不需要登录，只列实例名；错误详情（可能含内网地址）在日志里
		disconnected := rt.PluginMgr.DisconnectedAdapters()
		var problems []string
		if total > 0 && running < total {
			problems = append(problems, fmt.Sprintf("未运行: %v", stopped))
		}
		if len(disconnected) > 0 {
			problems = append(problems, fmt.Sprintf("连接异常: %v", disconnected))
		}
		if len(problems) > 0 {
			set("plugins", 1, fmt.Sprintf("%d/%d 个插件在运行，%s", running, total, strings.Join(problems, "，")))
		} else {
			set("plugins", 0, fmt.Sprintf("%d 个插件在运行", running))
		}
		var dropped uint64
		for _, st := range rt.PluginMgr.GetSinkDispatchStats() {
			dropped += st.DroppedPoints
		}
		if dropped > 0 {
			set("sinks", 1, fmt.Sprintf("连接器队列已丢弃 %d 个数据点", dropped))
		}
	}

	// 本地暂存：积压逼近保留上限、有数据在写入目标前被淘汰、数据目录所在磁盘快满时降级；
	// 配置了缓冲的连接器退回直连模式时也降级（本地暂存整体不可用时同样要能看到）。
	// 注意不按流的占用率判断：流是环形缓冲区，写满 max_bytes 是正常状态。
	if rt.PluginMgr != nil {
		var msgs []string
		direct := rt.PluginMgr.DirectModeSinks()
		for _, name := range slices.Sorted(maps.Keys(direct)) {
			msgs = append(msgs, fmt.Sprintf("连接器 %s 处于直连模式，断网期间数据会丢失（%s）", name, direct[name]))
		}
		store := rt.PluginMgr.GetStore()
		if store != nil {
			alerts, err := store.Assess(rt.PluginMgr.GetBufferStats())
			if err != nil {
				msgs = append(msgs, "无法读取本地暂存状态: "+err.Error())
			}
			for _, a := range alerts {
				msgs = append(msgs, a.Message)
			}
		}
		if len(msgs) > 0 {
			set("storage", 1, strings.Join(msgs, "；"))
		} else if store != nil {
			set("storage", 0, "")
		}
	}

	if rt.V != nil && rt.V.GetBool("storage.required") && rt.Store == nil {
		set("storage", 2, "本地暂存不可用")
	}

	for _, svc := range rt.Svcs {
		// 视频异常只降级，不影响数据采集的可用性判断
		if vs, ok := svc.(*video.Service); ok {
			if healthy, msg := vs.Health(); healthy {
				set("video", 0, msg)
			} else {
				set("video", 1, msg)
			}
		}
		if rs, ok := svc.(*rules.RuleEngineService); ok {
			if d := rs.GetDroppedPoints(); d > 0 {
				set("rule_engine", 1, fmt.Sprintf("规则引擎过载，已丢弃 %d 个任务", d))
			} else {
				set("rule_engine", 0, "")
			}
		}
	}

	rt.healthMu.Lock()
	extra := slices.Clone(rt.extraHealthy)
	rt.healthMu.Unlock()
	for _, e := range extra {
		if healthy, msg := e.check(); healthy {
			set(e.name, 0, msg)
		} else {
			set(e.name, 1, msg)
		}
	}

	report.Status = []string{"healthy", "degraded", "unhealthy"}[worst]
	return report
}

func (rt *Runtime) readinessTelemetry() bool {
	for _, probe := range rt.readinessProbes {
		if rt.PluginMgr == nil {
			return false
		}
		adapter, ok := rt.PluginMgr.GetAdapter(probe.Adapter)
		if !ok {
			return false
		}
		raw, err := plugin.ReadInstanceMetrics(adapter)
		stats, ok := raw.(southbound.AdapterMetrics)
		if err != nil || !ok || stats.LastDataPointTime.IsZero() || time.Since(stats.LastDataPointTime) > probe.MaxAge {
			return false
		}
	}
	return true
}

// gatewayCORS 为 8080 端口的接口设置跨域头。
// 允许的来源由 web_ui.cors.allowed_origins 配置；未配置时不允许跨域（同源访问不受影响）。
func (rt *Runtime) gatewayCORS(w http.ResponseWriter, r *http.Request) bool {
	var allowed []string
	if rt.V != nil {
		allowed = rt.V.GetStringSlice("web_ui.cors.allowed_origins")
	}
	origin := r.Header.Get("Origin")
	if ok, wildcard := utils.OriginAllowed(origin, allowed); ok {
		if wildcard {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

// GatewayHTTPHandler 返回 8080 端口的 HTTP 处理器（/metrics、/health、/info）
func (rt *Runtime) GatewayHTTPHandler(gatewayPort string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		if rt.gatewayCORS(w, r) {
			return
		}
		if rt.metrics == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		format := r.URL.Query().Get("format")
		if format == "" {
			format = "json"
		}
		rt.UpdateMetrics()
		switch format {
		case "json":
			w.Header().Set("Content-Type", "application/json")
			data, err := rt.metrics.ToJSON()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			_, _ = w.Write(data)
		case "text", "plain":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(rt.metrics.ToPlainText()))
			if rt.PluginMgr != nil && rt.PluginMgr.GetStore() != nil {
				_, _ = w.Write([]byte(rt.PluginMgr.GetStore().PrometheusText(rt.PluginMgr.GetBufferStats())))
			}
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "不支持的格式，支持的格式: json, text, plain"})
		}
	})

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if rt.gatewayCORS(w, r) {
			return
		}
		report := rt.HealthStatus()
		w.Header().Set("Content-Type", "application/json")
		if report.Status == "unhealthy" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(report)
	})

	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		ready := rt.HealthStatus().Status != "unhealthy" && rt.readinessTelemetry()
		if ready && rt.V != nil && rt.V.GetBool("gateway.require_adapter_readiness") && rt.PluginMgr != nil {
			for _, instance := range rt.PluginMgr.InstanceStatuses() {
				if instance.Kind == "adapter" && instance.Enabled && !instance.Running {
					ready = false
					break
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ready": ready, "version": BuildVersion})
	})

	// 本地暂存状态：持久化流占用和各缓冲连接器的积压/丢失情况
	mux.HandleFunc("/storage", func(w http.ResponseWriter, r *http.Request) {
		if rt.gatewayCORS(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if rt.PluginMgr == nil || rt.PluginMgr.GetStore() == nil {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"enabled": false})
			return
		}
		st, err := rt.PluginMgr.GetStore().Status()
		resp := map[string]interface{}{"enabled": true, "sinks": rt.PluginMgr.GetBufferStats()}
		if err != nil {
			resp["error"] = err.Error()
		} else {
			resp["stream"] = st
		}
		if ru := rt.PluginMgr.GetStore().Rollup(); ru != nil {
			resp["rollup"] = ru.Stats()
		}
		if alerts, err := rt.PluginMgr.GetStore().Assess(rt.PluginMgr.GetBufferStats()); err == nil {
			resp["alerts"] = alerts
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		if rt.gatewayCORS(w, r) {
			return
		}
		natsPort := "N/A"
		if rt.NatsServer != nil {
			if addr, ok := rt.NatsServer.Addr().(*net.TCPAddr); ok {
				natsPort = fmt.Sprintf("%d", addr.Port)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"name":         "IoT Gateway",
			"version":      BuildVersion,
			"nats_port":    natsPort,
			"gateway_port": gatewayPort,
		})
	})

	return mux
}
