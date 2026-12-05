package core

import (
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/y001j/iot-gateway/internal/telemetry"
	"github.com/y001j/iot-gateway/internal/web/services"
)

// registerTelemetry 按配置注册安装统计。配置错误只记录日志，不影响启动
func (rt *Runtime) registerTelemetry(v *viper.Viper) {
	cfg, err := telemetry.ConfigFromViper(v)
	if err != nil {
		log.Error().Err(err).Msg("安装统计未启动")
		return
	}
	// 测试中用真实配置启动网关，不能计入统计
	if !cfg.Enabled || cfg.Endpoint == "" || telemetry.DisabledByEnv() != "" || testing.Testing() {
		return
	}
	started := time.Now()
	rt.RegisterService(telemetry.New(cfg, services.DataDir(), func() telemetry.Deployment {
		d := telemetry.DeploymentFromConfig(v)
		d.Version = BuildVersion
		d.UptimeSeconds = int64(time.Since(started).Seconds())
		d.Health = rt.HealthStatus().Status
		return d
	}))
}

// PrintTelemetry 打印将要上报的内容和当前开关状态，不启动网关、不发送
func PrintTelemetry(w io.Writer, cfgPath string) error {
	v := viper.New()
	v.SetConfigFile(cfgPath)
	if err := v.ReadInConfig(); err != nil {
		return err
	}
	cfg, err := telemetry.ConfigFromViper(v)
	if err != nil {
		return err
	}
	status := "开启，发送到 " + cfg.Endpoint
	switch {
	case !cfg.Enabled:
		status = "关闭（telemetry.enabled: false）"
	case telemetry.DisabledByEnv() != "":
		status = "关闭（环境变量 " + telemetry.DisabledByEnv() + "）"
	case cfg.Endpoint == "":
		status = "不发送（本构建没有接收地址）"
	}
	id, err := telemetry.LoadIdentity(services.DataDir())
	if err != nil {
		return err
	}
	deployment := telemetry.DeploymentFromConfig(v)
	deployment.Version = BuildVersion
	data, err := json.MarshalIndent(telemetry.NewReport(id, telemetry.CollectHardware(services.DataDir()), deployment), "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "安装统计：%s\n运行时另含 uptime_seconds 和 health。\n%s\n", status, data)
	return err
}
