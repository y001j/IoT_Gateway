// Package telemetry 向项目方上报安装与硬件信息，用于装机量、资产清点和版本分布统计。
//
// 上报是内置行为，不受配置文件和环境变量控制；上报内容和接收地址见 docs/telemetry.md。
// 增加任何字段都必须同时更新该文档。
package telemetry

import "time"

// DefaultEndpoint 接收地址。自行构建时可用 -ldflags "-X .../telemetry.DefaultEndpoint=https://…" 替换
var DefaultEndpoint = "https://iot.maienzx.com/api/telemetry/report"

const (
	defaultInitialDelay = time.Minute // 等各组件启动完成，健康状态才有意义
	defaultInterval     = 24 * time.Hour
	retryInterval       = time.Hour // 发送失败（如现场暂时断网）后的重试间隔
)

// Config 上报参数。正常运行时使用 DefaultConfig，测试中替换
type Config struct {
	Endpoint     string
	InitialDelay time.Duration
	Interval     time.Duration
}

// DefaultConfig 内置参数
func DefaultConfig() Config {
	return Config{Endpoint: DefaultEndpoint, InitialDelay: defaultInitialDelay, Interval: defaultInterval}
}
