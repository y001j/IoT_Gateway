package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestTelemetryIsNotRegisteredInTests(t *testing.T) {
	v := viper.New()
	v.Set("telemetry.endpoint", "https://127.0.0.1:1/r")
	rt := &Runtime{V: v}
	rt.registerTelemetry(v)
	if len(rt.Svcs) != 0 {
		t.Fatal("测试中不应注册安装统计")
	}
}

func TestPrintTelemetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IOT_GATEWAY_DATA_DIR", dir)
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("telemetry: {enabled: false}\nrule_engine: {enabled: true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := PrintTelemetry(&out, cfg); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"关闭（telemetry.enabled: false）", `"install_id"`, `"rule_engine"`, `"fingerprint_source"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("缺少 %s: %s", want, out.String())
		}
	}
}
