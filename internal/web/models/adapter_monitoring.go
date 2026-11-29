package models

import (
	"time"
)

// AdapterStatus 适配器状态信息
type AdapterStatus struct {
	Name             string     `json:"name"`              // 适配器名称
	Type             string     `json:"type"`              // 适配器类型
	Status           string     `json:"status"`            // 运行状态: "running", "stopped", "error"
	Health           string     `json:"health"`            // 健康状态: "healthy", "degraded", "unhealthy"
	HealthMessage    string     `json:"health_message"`    // 健康状态描述
	StartTime        *time.Time `json:"start_time"`        // 启动时间
	LastDataTime     *time.Time `json:"last_data_time"`    // 最后数据时间
	ConnectionUptime int64      `json:"connection_uptime"` // 连接正常运行时间(秒)
	DataPointsCount  int64      `json:"data_points_count"` // 数据点总数
	ErrorsCount      int64      `json:"errors_count"`      // 错误总数
	LastError        string     `json:"last_error"`        // 最后错误信息
	ResponseTimeMS   float64    `json:"response_time_ms"`  // 平均响应时间(毫秒)
}

// SinkStatus 输出连接器状态信息
type SinkStatus struct {
	Name              string     `json:"name"`               // 连接器名称
	Type              string     `json:"type"`               // 连接器类型
	Status            string     `json:"status"`             // 运行状态: "running", "stopped", "error"
	Health            string     `json:"health"`             // 健康状态: "healthy", "degraded", "unhealthy"
	HealthMessage     string     `json:"health_message"`     // 健康状态描述
	StartTime         *time.Time `json:"start_time"`         // 启动时间
	LastPublishTime   *time.Time `json:"last_publish_time"`  // 最后发布时间
	ConnectionUptime  int64      `json:"connection_uptime"`  // 连接正常运行时间(秒)
	MessagesPublished int64      `json:"messages_published"` // 发布消息总数
	ErrorsCount       int64      `json:"errors_count"`       // 错误总数
	LastError         string     `json:"last_error"`         // 最后错误信息
	ResponseTimeMS    float64    `json:"response_time_ms"`   // 平均响应时间(毫秒)
}

// DataFlowMetrics 数据流指标
type DataFlowMetrics struct {
	AdapterName      string      `json:"adapter_name"`        // 适配器名称
	DeviceID         string      `json:"device_id"`           // 设备ID
	Key              string      `json:"key"`                 // 数据点关键字
	DataPointsPerSec float64     `json:"data_points_per_sec"` // 每秒数据点数
	BytesPerSec      float64     `json:"bytes_per_sec"`       // 每秒字节数
	LatencyMS        float64     `json:"latency_ms"`          // 延迟(毫秒)
	ErrorRate        float64     `json:"error_rate"`          // 错误率(0-1)
	LastValue        interface{} `json:"last_value"`          // 最后数据值
	LastTimestamp    time.Time   `json:"last_timestamp"`      // 最后时间戳
}

// ConnectionOverview 连接概览信息
type ConnectionOverview struct {
	TotalAdapters         int               `json:"total_adapters"`            // 总适配器数
	RunningAdapters       int               `json:"running_adapters"`          // 运行中适配器数
	HealthyAdapters       int               `json:"healthy_adapters"`          // 健康适配器数
	TotalSinks            int               `json:"total_sinks"`               // 总连接器数
	RunningSinks          int               `json:"running_sinks"`             // 运行中连接器数
	HealthySinks          int               `json:"healthy_sinks"`             // 健康连接器数
	TotalDataPointsPerSec float64           `json:"total_data_points_per_sec"` // 总数据点/秒
	TotalErrorsPerSec     float64           `json:"total_errors_per_sec"`      // 总错误/秒
	ActiveConnections     int               `json:"active_connections"`        // 活跃连接数
	SystemHealth          string            `json:"system_health"`             // 系统健康状态
	TopAdaptersByTraffic  []DataFlowMetrics `json:"top_adapters_by_traffic"`   // 流量最高的适配器
}

// AdapterDiagnostics 适配器诊断结果：每一项都来自实例的实际状态。
// 以前还返回写死的连接测试和性能测试结果（吞吐 100 点/秒、延迟 10ms），与适配器无关
type AdapterDiagnostics struct {
	AdapterName     string              `json:"adapter_name"`    // 实例名称
	HealthChecks    []HealthCheckResult `json:"health_checks"`   // 检查结果
	Recommendations []string            `json:"recommendations"` // 处理建议（只针对未通过的检查）
}

// HealthCheckResult 单项检查结果
type HealthCheckResult struct {
	CheckName string    `json:"check_name"` // 检查项名称
	Status    string    `json:"status"`     // 状态: "pass", "warn", "fail"
	Message   string    `json:"message"`    // 状态消息
	Timestamp time.Time `json:"timestamp"`  // 检查时间
}

// AdapterStatusListResponse 适配器状态列表响应
type AdapterStatusListResponse struct {
	BaseResponse
	Data struct {
		Adapters []AdapterStatus    `json:"adapters"`
		Sinks    []SinkStatus       `json:"sinks"`
		Overview ConnectionOverview `json:"overview"`
	} `json:"data"`
}

// DataFlowMetricsResponse 数据流指标响应
type DataFlowMetricsResponse struct {
	BaseResponse
	Data struct {
		Metrics     []DataFlowMetrics `json:"metrics"`
		TimeRange   string            `json:"time_range"`   // 时间范围
		Granularity string            `json:"granularity"`  // 粒度
		TotalPoints int               `json:"total_points"` // 返回的序列数
		TotalSeries int               `json:"total_series"` // 截断前的序列数
	} `json:"data"`
}

// AdapterDiagnosticsResponse 适配器诊断响应
type AdapterDiagnosticsResponse struct {
	BaseResponse
	Data AdapterDiagnostics `json:"data"`
}
