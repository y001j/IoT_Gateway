package video

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const apiUser = "gateway"

// apiClient 访问 MediaMTX 的本机管理接口
type apiClient struct {
	base     string
	password string
	http     *http.Client
}

func newAPIClient(address string) (*apiClient, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return &apiClient{
		base:     "http://" + address,
		password: hex.EncodeToString(b),
		// 本机请求不走环境变量里的代理
		http: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}},
	}, nil
}

var errNotFound = errors.New("not found")

func (a *apiClient) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, reader)
	if err != nil {
		return err
	}
	req.SetBasicAuth(apiUser, a.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		// 响应内容可能回显请求中的地址，不放进错误信息
		return fmt.Errorf("MediaMTX 接口返回 %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	}
	return nil
}

func (a *apiClient) ping(ctx context.Context) error {
	return a.do(ctx, http.MethodGet, "/v3/config/global/get", nil, nil)
}

// addPath 添加一路：从摄像头拉流并转发到云端
func (a *apiClient) addPath(ctx context.Context, cam Camera, target Target) error {
	dest := map[string]any{"dest": target.destination(cam.Name)}
	if target.Fingerprint != "" {
		dest["destFingerprint"] = target.Fingerprint
	}
	return a.do(ctx, http.MethodPost, "/v3/config/paths/add/"+url.PathEscape(cam.Name), map[string]any{
		"source":        cam.Source,
		"rtspTransport": "tcp",
		// 转发不算读取者，按需拉源不会连接摄像头
		"sourceOnDemand": false,
		"forward":        []any{dest},
	}, nil)
}

func (a *apiClient) deletePath(ctx context.Context, name string) error {
	err := a.do(ctx, http.MethodDelete, "/v3/config/paths/delete/"+url.PathEscape(name), nil, nil)
	if errors.Is(err, errNotFound) {
		return nil
	}
	return err
}

// sourceReady 摄像头是否已连接
func (a *apiClient) sourceReady(ctx context.Context, name string) bool {
	var out struct {
		Ready bool `json:"ready"`
	}
	return a.do(ctx, http.MethodGet, "/v3/paths/get/"+url.PathEscape(name), nil, &out) == nil && out.Ready
}

// writeConfig 生成 MediaMTX 配置：关闭所有对外服务，只开本机管理接口。
// 摄像头和推流账号经接口添加，不落盘。JSON 是合法的 YAML
func writeConfig(cfg Config, apiPassword string) (string, error) {
	if err := os.MkdirAll(cfg.WorkDir, 0o750); err != nil {
		return "", err
	}
	conf := map[string]any{
		"logLevel": "info", "logDestinations": []string{"stdout"},
		"api": true, "apiAddress": cfg.APIAddress,
		"authMethod": "internal",
		"authInternalUsers": []any{map[string]any{
			"user": apiUser, "pass": apiPassword,
			"ips":         []string{"127.0.0.1", "::1"},
			"permissions": []any{map[string]any{"action": "api"}},
		}},
		"rtsp": false, "rtmp": false, "hls": false, "webrtc": false, "srt": false, "moq": false,
		"metrics": false, "pprof": false, "playback": false,
		"paths": map[string]any{},
	}
	data, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(filepath.Join(cfg.WorkDir, "mediamtx.yml"))
	if err != nil {
		return "", err
	}
	// 先删除再创建，保证权限为 0600
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o600)
}

// newCommand 构造 MediaMTX 子进程命令。ctx 取消时先发中断信号，超时后强制结束
func newCommand(ctx context.Context, binary, configPath string, output func(string)) (*exec.Cmd, func(), error) {
	cmd := exec.CommandContext(ctx, binary, configPath) // #nosec G204 -- 可执行文件路径来自网关配置文件
	cmd.Dir = filepath.Dir(configPath)
	// MTX_ 开头的环境变量会覆盖配置文件，可能重新打开对外服务
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "MTX_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	bindToParent(cmd)

	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(pr)
		for {
			line, err := reader.ReadString('\n')
			if line = strings.TrimRight(line, "\r\n"); line != "" {
				output(line)
			}
			if err != nil {
				return
			}
		}
	}()
	// 进程退出后调用：关闭管道并等待日志处理完
	closeOutput := func() {
		_ = pw.Close()
		<-done
	}
	return cmd, closeOutput, nil
}
