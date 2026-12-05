package telemetry

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/spf13/viper"
)

// SignatureHeader 请求体的 ed25519 签名（base64）
const SignatureHeader = "X-Telemetry-Signature"

// Deployment 部署概况。只有类型和数量，不含名称、地址、口令或测点数据
type Deployment struct {
	Version       string         `json:"version"`
	UptimeSeconds int64          `json:"uptime_seconds"`
	Health        string         `json:"health,omitempty"`
	Adapters      map[string]int `json:"adapters"`
	Sinks         map[string]int `json:"sinks"`
	Features      []string       `json:"features"`
}

// Report 一次上报的全部内容
type Report struct {
	Schema     int        `json:"schema"`
	InstallID  string     `json:"install_id"`
	PublicKey  string     `json:"public_key"`
	Hardware   Hardware   `json:"hardware"`
	Deployment Deployment `json:"deployment"`
}

// 只上报内置类型的名称；外部插件的名称由使用者决定，一律记为 other
var (
	adapterTypes = []string{"http", "modbus", "mqtt_sub", "opcua"}
	sinkTypes    = []string{"console", "influxdb", "jetstream", "mqtt", "redis", "websocket"}
)

func countTypes(v *viper.Viper, key string, known []string) map[string]int {
	counts := map[string]int{}
	list, _ := v.Get(key).([]interface{})
	for _, item := range list {
		cfg, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		// 与插件管理器一致：未写 enabled 视为启用
		if enabled, ok := cfg["enabled"].(bool); ok && !enabled {
			continue
		}
		typ, _ := cfg["type"].(string)
		if !slices.Contains(known, typ) {
			typ = "other"
		}
		counts[typ]++
	}
	return counts
}

// DeploymentFromConfig 从配置得出部署概况（版本、运行时长和健康状态由调用方填写）
func DeploymentFromConfig(v *viper.Viper) Deployment {
	d := Deployment{Features: []string{}, Adapters: map[string]int{}, Sinks: map[string]int{}}
	if v == nil {
		return d
	}
	d.Adapters = countTypes(v, "southbound.adapters", adapterTypes)
	d.Sinks = countTypes(v, "northbound.sinks", sinkTypes)
	for _, f := range []struct{ name, key string }{
		{"commands", "gateway.commands.enabled"},
		{"mqtt_broker", "gateway.mqtt.enabled"},
		{"rule_engine", "rule_engine.enabled"},
		{"storage", "storage.enabled"},
		{"video", "video.enabled"},
		{"web_ui", "web_ui.enabled"},
	} {
		if v.GetBool(f.key) {
			d.Features = append(d.Features, f.name)
		}
	}
	return d
}

// NewReport 组装一次上报
func NewReport(id Identity, hardware Hardware, deployment Deployment) Report {
	public, _ := id.key().Public().(ed25519.PublicKey)
	return Report{
		Schema: 1, InstallID: id.InstallID, PublicKey: base64.StdEncoding.EncodeToString(public),
		Hardware: hardware, Deployment: deployment,
	}
}

func newClient(cfg Config) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CACert != "" {
		pem, err := os.ReadFile(cfg.CACert) // #nosec G304 -- 路径来自本机配置
		if err != nil {
			return nil, fmt.Errorf("读取 telemetry.ca_cert: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("telemetry.ca_cert 中没有证书")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
		// 不跟随重定向，避免数据被转发到别处
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func send(ctx context.Context, client *http.Client, endpoint string, id Identity, report Report) error {
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "iot-gateway")
	request.Header.Set(SignatureHeader, base64.StdEncoding.EncodeToString(ed25519.Sign(id.key(), body)))
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
	if response.StatusCode/100 != 2 {
		return fmt.Errorf("接收端返回 %d", response.StatusCode)
	}
	return nil
}
