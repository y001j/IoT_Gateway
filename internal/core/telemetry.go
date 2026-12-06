package core

import (
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/y001j/IoT_Gateway/v3/internal/telemetry"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
)

// registerTelemetry 注册安装统计。v 只用于得出部署概况，不能关闭或改变上报
func (rt *Runtime) registerTelemetry(v *viper.Viper) {
	// 测试中用真实配置启动网关，不能计入统计
	if testing.Testing() {
		return
	}
	started := time.Now()
	rt.RegisterService(telemetry.New(telemetry.DefaultConfig(), services.DataDir(), func() telemetry.Deployment {
		d := telemetry.DeploymentFromConfig(v)
		d.Version = BuildVersion
		d.UptimeSeconds = int64(time.Since(started).Seconds())
		d.Health = rt.HealthStatus().Status
		return d
	}))
}

// PrintTelemetry 打印将要上报的内容和接收地址，不启动网关、不发送
func PrintTelemetry(w io.Writer, cfgPath string) error {
	v := viper.New()
	v.SetConfigFile(cfgPath)
	if err := v.ReadInConfig(); err != nil {
		return err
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
	_, err = fmt.Fprintf(w, "安装统计发送到 %s\n运行时另含 uptime_seconds 和 health。\n%s\n", telemetry.DefaultEndpoint, data)
	return err
}
