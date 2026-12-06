package core

import (
	"testing"

	"github.com/spf13/viper"
)

// 外部模块注册的健康检查出现在 components 中，异常只让整体降级
func TestRegisterHealthCheck(t *testing.T) {
	rt := newTestRuntime(t)
	rt.started.Store(true)
	healthy := true
	rt.RegisterHealthCheck("pro_feature", func() (bool, string) {
		if healthy {
			return true, "正常"
		}
		return false, "需要授权"
	})
	if got := rt.HealthStatus(); got.Status != "healthy" || got.Components["pro_feature"].Status != "healthy" || got.Components["pro_feature"].Message != "正常" {
		t.Fatalf("应为 healthy: %+v", got)
	}
	healthy = false
	got := rt.HealthStatus()
	if got.Status != "degraded" || got.Components["pro_feature"].Status != "degraded" || got.Components["pro_feature"].Message != "需要授权" {
		t.Fatalf("异常应只降级: %+v", got)
	}
}

func TestTelemetryAllowed(t *testing.T) {
	v := viper.New()
	if !(RuntimeOptions{}).telemetryAllowed(v) {
		t.Fatal("默认（开源版）必须启用安装统计")
	}
	v.Set("telemetry.enabled", false)
	if (RuntimeOptions{TelemetryEnabled: func(v *viper.Viper) bool { return v.GetBool("telemetry.enabled") }}).telemetryAllowed(v) {
		t.Fatal("外部发行版可以关闭")
	}
}
