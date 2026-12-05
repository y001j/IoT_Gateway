// Package telemetry 向项目方上报安装与硬件信息，用于装机量和版本分布统计。
//
// 默认开启，可随时关闭；上报内容、发送地址和关闭方法见 docs/telemetry.md。
// 增加任何字段都必须同时更新该文档。未配置接收地址时不发送任何数据。
package telemetry

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// DefaultEndpoint 默认接收地址，发布构建时用 -ldflags "-X .../telemetry.DefaultEndpoint=https://…" 注入。
// 为空表示不上报。
var DefaultEndpoint = ""

const (
	defaultInitialDelay = 10 * time.Minute // 留出时间让使用者看到提示并关闭
	defaultInterval     = 24 * time.Hour
	minInterval         = time.Hour
)

// Config 配置段 telemetry
type Config struct {
	Enabled  bool
	Endpoint string
	// CACert 接收端使用自建 CA 时的 CA 证书
	CACert       string
	InitialDelay time.Duration
	Interval     time.Duration
}

// ConfigFromViper 读取配置。没有 telemetry 段时按默认开启处理
func ConfigFromViper(v *viper.Viper) (Config, error) {
	cfg := Config{Enabled: true, Endpoint: DefaultEndpoint, InitialDelay: defaultInitialDelay, Interval: defaultInterval}
	if v == nil {
		return cfg, nil
	}
	if v.IsSet("telemetry.enabled") {
		cfg.Enabled = v.GetBool("telemetry.enabled")
	}
	if e := v.GetString("telemetry.endpoint"); e != "" {
		cfg.Endpoint = e
	}
	cfg.CACert = v.GetString("telemetry.ca_cert")
	if !cfg.Enabled || cfg.Endpoint == "" {
		return cfg, nil
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || u.User != nil {
		return cfg, fmt.Errorf("telemetry.endpoint 不是有效地址")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return cfg, fmt.Errorf("telemetry.endpoint 必须使用 https")
	}
	return cfg, nil
}

// DisabledByEnv 环境变量要求关闭时返回原因。CI 中的运行不计入统计
func DisabledByEnv() string {
	switch strings.ToLower(os.Getenv("IOT_GATEWAY_TELEMETRY")) {
	case "off", "0", "false", "no":
		return "IOT_GATEWAY_TELEMETRY"
	}
	if v := os.Getenv("DO_NOT_TRACK"); v != "" && v != "0" {
		return "DO_NOT_TRACK"
	}
	if os.Getenv("CI") != "" {
		return "CI"
	}
	return ""
}
