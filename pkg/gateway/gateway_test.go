package gateway

import (
	"bytes"
	"strings"
	"testing"

	"github.com/y001j/IoT_Gateway/v3/internal/core"
)

func TestVersionFlagUsesOptionsVersion(t *testing.T) {
	original := core.BuildVersion
	t.Cleanup(func() { core.BuildVersion = original })

	var out bytes.Buffer
	if err := run([]string{"-version"}, Options{Version: "7.8.9", Stdout: &out}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "7.8.9" {
		t.Fatalf("版本应为 7.8.9, got %q", got)
	}
}

func TestMissingConfigReturnsError(t *testing.T) {
	err := run([]string{"-config", t.TempDir() + "/missing.yaml"}, Options{Stdout: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "init runtime") {
		t.Fatalf("配置不存在应返回 init runtime 错误, got %v", err)
	}
}

func TestOnRuntimeErrorStopsStartup(t *testing.T) {
	cfg := writeMinimalConfig(t)
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	called := false
	err := run([]string{"-config", cfg}, Options{OnRuntime: func(rt *Runtime) error {
		called = true
		if rt == nil || rt.PluginMgr == nil {
			t.Error("OnRuntime 应收到已创建的运行时")
		}
		return errBoom
	}, Stdout: &bytes.Buffer{}})
	if !called || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("OnRuntime 的错误应终止启动, called=%v err=%v", called, err)
	}
}
