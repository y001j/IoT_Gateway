package telemetry

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func yamlConfig(t *testing.T, text string) *viper.Viper {
	t.Helper()
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(text)); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestConfig(t *testing.T) {
	cfg, err := ConfigFromViper(yamlConfig(t, "gateway: {name: x}"))
	if err != nil || !cfg.Enabled || cfg.Endpoint != DefaultEndpoint {
		t.Fatalf("默认应开启: %+v %v", cfg, err)
	}
	cfg, err = ConfigFromViper(yamlConfig(t, "telemetry: {enabled: false, endpoint: 'ftp://x'}"))
	if err != nil || cfg.Enabled {
		t.Fatalf("关闭后不校验地址: %+v %v", cfg, err)
	}
	for _, bad := range []string{"http://example.com/r", "https://user:p@example.com/r", "example.com"} {
		if _, err := ConfigFromViper(yamlConfig(t, "telemetry: {endpoint: '"+bad+"'}")); err == nil {
			t.Errorf("应拒绝 %s", bad)
		}
	}
	if _, err := ConfigFromViper(yamlConfig(t, "telemetry: {endpoint: 'http://127.0.0.1:1/r'}")); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledByEnv(t *testing.T) {
	for _, name := range []string{"IOT_GATEWAY_TELEMETRY", "DO_NOT_TRACK", "CI"} {
		t.Setenv(name, "")
	}
	if reason := DisabledByEnv(); reason != "" {
		t.Fatal(reason)
	}
	for name, value := range map[string]string{"IOT_GATEWAY_TELEMETRY": "off", "DO_NOT_TRACK": "1", "CI": "true"} {
		t.Setenv(name, value)
		if DisabledByEnv() != name {
			t.Errorf("%s=%s 应关闭", name, value)
		}
		t.Setenv(name, "")
	}
}

func TestIdentityIsStableAndReusesGatewayID(t *testing.T) {
	dir := t.TempDir()
	const existing = "6f1c2c9e-6f6e-4e55-9d2a-1f6a1c1e2b3d"
	if err := os.WriteFile(filepath.Join(dir, "gateway-id"), []byte(`{"id":"`+existing+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := LoadIdentity(dir)
	if err != nil || first.InstallID != existing {
		t.Fatalf("应沿用 gateway-id: %+v %v", first.InstallID, err)
	}
	second, err := LoadIdentity(dir)
	if err != nil || second.InstallID != first.InstallID || string(second.Seed) != string(first.Seed) {
		t.Fatal("身份应保持不变")
	}
	if info, err := os.Stat(filepath.Join(dir, identityFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("身份文件应只有属主可读")
	}
	other, err := LoadIdentity(t.TempDir())
	if err != nil || other.InstallID == first.InstallID {
		t.Fatal("不同安装应有不同 ID")
	}
}

func TestHardwareIDPreference(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := probe{root: root}
	expect := func(value, source string) {
		t.Helper()
		if v, s := p.hardwareID(); v != value || s != source {
			t.Fatalf("得到 %q/%q，应为 %q/%q", v, s, value, source)
		}
	}
	expect("", "none")
	write("etc/machine-id", "abc123\n")
	expect("abc123", "machine_id")
	// 本地管理地址（虚拟网卡）不算
	write("sys/class/net/docker0/device/x", "")
	write("sys/class/net/docker0/address", "02:42:ac:11:00:02")
	expect("abc123", "machine_id")
	write("sys/class/net/eth0/device/x", "")
	write("sys/class/net/eth0/address", "00:1A:2B:3C:4D:5E")
	expect("00:1a:2b:3c:4d:5e", "mac")
	// SD 卡可插拔，不算
	write("sys/block/mmcblk0/device/type", "SD")
	write("sys/block/mmcblk0/device/cid", "sdcard")
	expect("00:1a:2b:3c:4d:5e", "mac")
	write("sys/block/mmcblk1/device/type", "MMC")
	write("sys/block/mmcblk1/device/cid", "emmc01")
	expect("emmc01", "emmc_cid")
	write("sys/class/dmi/id/product_uuid", "00000000-0000-0000-0000-000000000000")
	expect("emmc01", "emmc_cid") // 未烧录的占位值
	write("proc/device-tree/serial-number", "d1e2f3a4b5c6\x00")
	expect("d1e2f3a4b5c6", "soc_serial")

	if fingerprint("a", "mac") == fingerprint("a", "soc_serial") || len(fingerprint("a", "mac")) != 64 || fingerprint("", "none") != "" {
		t.Fatal("指纹计算错误")
	}
}

// 上报内容不能带出配置里的名称、地址和口令
func TestDeploymentContainsOnlyTypesAndCounts(t *testing.T) {
	v := yamlConfig(t, `
gateway: {name: secret-site, mqtt: {enabled: true, password: hunter2}}
southbound:
  adapters:
    - {name: boiler-room, type: modbus, config: {host: 10.1.2.3}}
    - {name: off, type: opcua, enabled: false}
    - {name: x, type: acme-private-protocol, enabled: true}
northbound:
  sinks: [{name: a, type: mqtt, config: {password: hunter2}}, {name: b, type: mqtt}]
rule_engine: {enabled: true}
`)
	d := DeploymentFromConfig(v)
	if d.Adapters["modbus"] != 1 || d.Adapters["other"] != 1 || len(d.Adapters) != 2 || d.Sinks["mqtt"] != 2 {
		t.Fatalf("%+v", d)
	}
	data, err := json.Marshal(NewReport(Identity{InstallID: "i", Seed: make([]byte, 32)}, CollectHardware(t.TempDir()), d))
	if err != nil {
		t.Fatal(err)
	}
	hostname, _ := os.Hostname()
	for _, secret := range []string{"secret-site", "hunter2", "boiler-room", "10.1.2.3", "acme-private", hostname} {
		if secret != "" && strings.Contains(string(data), secret) {
			t.Errorf("上报内容包含 %q: %s", secret, data)
		}
	}
}

func TestServiceSendsSignedReport(t *testing.T) {
	received := make(chan Report, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var report Report
		signature, _ := base64.StdEncoding.DecodeString(r.Header.Get(SignatureHeader))
		if json.Unmarshal(body, &report) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key, _ := base64.StdEncoding.DecodeString(report.PublicKey)
		if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, body, signature) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		select {
		case received <- report:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	dir := t.TempDir()
	cfg := Config{Enabled: true, Endpoint: server.URL, InitialDelay: 10 * time.Millisecond, Interval: time.Hour}
	s := New(cfg, dir, func() Deployment { return Deployment{Version: "1.2.3"} })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-received:
		if r.Schema != 1 || r.Deployment.Version != "1.2.3" || r.InstallID == "" || r.Hardware.Arch == "" {
			t.Fatalf("%+v", r)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("未收到上报")
	}
	for range 2 {
		if err := s.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNothingHappensBeforeInitialDelay(t *testing.T) {
	dir := t.TempDir()
	s := New(Config{Endpoint: "https://127.0.0.1:1/r", InitialDelay: time.Hour, Interval: time.Hour}, dir, func() Deployment { return Deployment{} })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, identityFile)); !os.IsNotExist(err) {
		t.Fatal("首次上报前不应生成身份文件")
	}
}
