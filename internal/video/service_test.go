package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
)

const testFingerprint = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// TestMain 设置 FAKE_MEDIAMTX 时测试二进制充当 MediaMTX 子进程
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_MEDIAMTX") != "" {
		runFakeMediaMTX(os.Args[1])
		return
	}
	os.Exit(m.Run())
}

// runFakeMediaMTX 按生成的配置提供管理接口。额外的 /test/* 供测试查看和控制
func runFakeMediaMTX(configPath string) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		os.Exit(2)
	}
	var conf struct {
		APIAddress string `json:"apiAddress"`
		Users      []struct {
			User string `json:"user"`
			Pass string `json:"pass"`
		} `json:"authInternalUsers"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		os.Exit(2)
	}

	var mu sync.Mutex
	paths := map[string]json.RawMessage{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v3/config/global/get", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	mux.HandleFunc("/v3/config/paths/add/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		name := r.PathValue("name")
		if _, ok := paths[name]; ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		paths[name] = body
		// 与真实 MediaMTX 一样，日志中带完整的转发地址
		var p struct {
			Source  string `json:"source"`
			Forward []struct {
				Dest string `json:"dest"`
			} `json:"forward"`
		}
		_ = json.Unmarshal(body, &p)
		fmt.Printf("INF [path %s] [RTSP source] %s\n", name, p.Source)
		fmt.Printf("INF [path %s] [RTMPS dest 1] forwarding to '%s'\n", name, p.Forward[0].Dest)
	})
	mux.HandleFunc("/v3/config/paths/delete/{name}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if _, ok := paths[r.PathValue("name")]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(paths, r.PathValue("name"))
	})
	mux.HandleFunc("/v3/paths/get/{name}", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ready":true}`)) })
	mux.HandleFunc("/test/paths", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(paths)
	})
	mux.HandleFunc("/test/fail/{name}", func(_ http.ResponseWriter, r *http.Request) {
		fmt.Printf("2026/01/01 00:00:00 ERR [path %s] [RTMPS dest 1] connection refused\n", r.PathValue("name"))
	})
	mux.HandleFunc("/test/exit", func(http.ResponseWriter, *http.Request) { os.Exit(1) })

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		if user != conf.Users[0].User || pass != conf.Users[0].Pass {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", conf.APIAddress)
	if err != nil {
		os.Exit(3)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		<-ch
		os.Exit(0)
	}()
	_ = srv.Serve(ln)
}

func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func testConfig(t *testing.T) Config {
	t.Helper()
	return Config{
		Enabled: true, MediaMTXPath: os.Args[0], WorkDir: t.TempDir(), APIAddress: freeAddress(t),
		MaxStreams: 2, DefaultDuration: time.Minute, MaxDuration: time.Hour,
		Target: Target{URL: "rtmps://cloud.example:1936/acme/gw01", Username: "edge", Password: "s3cret&pw=1", Fingerprint: testFingerprint},
		Cameras: []Camera{
			{Name: "door", Source: "rtsp://admin:camPass99@10.0.0.2:554/sub"},
			{Name: "yard", Source: "rtsp://10.0.0.3:554/sub"},
			{Name: "gate", Source: "rtsp://10.0.0.4:554/sub"},
		},
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("超时: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startFake(t *testing.T) *Service {
	t.Helper()
	t.Setenv("FAKE_MEDIAMTX", "1")
	s, err := New(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	s.minBackoff, s.tick = 50*time.Millisecond, 50*time.Millisecond
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	eventually(t, "就绪", func() bool { return s.Problem() == "" })
	return s
}

func fakePaths(t *testing.T, s *Service) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	if err := s.api.do(context.Background(), http.MethodGet, "/test/paths", nil, &out); err != nil {
		return nil
	}
	return out
}

func TestStartStopStream(t *testing.T) {
	s := startFake(t)
	ctx := context.Background()

	st, err := s.StartStream(ctx, "door", 0)
	if err != nil || !st.Active || st.ExpiresAt == nil {
		t.Fatalf("StartStream: %+v %v", st, err)
	}
	p := fakePaths(t, s)["door"]
	if p["source"] != "rtsp://admin:camPass99@10.0.0.2:554/sub" || p["sourceOnDemand"] != false {
		t.Fatalf("路径配置错误: %v", p)
	}
	dest := p["forward"].([]any)[0].(map[string]any)
	if want := "rtmps://cloud.example:1936/acme/gw01/door?pass=s3cret%26pw%3D1&user=edge"; dest["dest"] != want {
		t.Fatalf("dest = %v", dest["dest"])
	}
	if dest["destFingerprint"] != testFingerprint {
		t.Fatalf("缺少指纹: %v", dest)
	}

	// 再次开始只延长期限
	again, err := s.StartStream(ctx, "door", time.Hour)
	if err != nil || !again.ExpiresAt.After(*st.ExpiresAt) {
		t.Fatalf("延长失败: %+v %v", again, err)
	}

	if _, err := s.StartStream(ctx, "yard", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartStream(ctx, "gate", 0); !errors.Is(err, ErrTooMany) {
		t.Fatalf("应受路数限制: %v", err)
	}
	if _, err := s.StartStream(ctx, "nope", 0); !errors.Is(err, ErrUnknownCamera) {
		t.Fatalf("未知摄像头: %v", err)
	}
	if _, err := s.StartStream(ctx, "door", 2*time.Hour); !errors.Is(err, ErrDuration) {
		t.Fatalf("超过上限: %v", err)
	}

	cams := s.Cameras(ctx)
	if len(cams) != 3 || !cams[0].Active || !cams[0].SourceReady || cams[2].Active {
		t.Fatalf("状态错误: %+v", cams)
	}
	if data, _ := json.Marshal(cams); strings.Contains(string(data), "rtsp") || strings.Contains(string(data), "camPass99") {
		t.Fatalf("状态不能包含地址: %s", data)
	}

	for i := 0; i < 2; i++ { // 可重复停止
		if err := s.StopStream(ctx, "door"); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := fakePaths(t, s)["door"]; ok {
		t.Fatal("路径未删除")
	}
}

func TestStreamExpires(t *testing.T) {
	s := startFake(t)
	if _, err := s.StartStream(context.Background(), "door", time.Second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "到期删除路径", func() bool { p := fakePaths(t, s); return p != nil && len(p) == 0 })
	eventually(t, "会话清除", func() bool { return !s.Cameras(context.Background())[0].Active })
}

func TestRestartRestoresSessions(t *testing.T) {
	s := startFake(t)
	if _, err := s.StartStream(context.Background(), "yard", 0); err != nil {
		t.Fatal(err)
	}
	_ = s.api.do(context.Background(), http.MethodGet, "/test/exit", nil, nil)
	eventually(t, "重启后恢复推流", func() bool { _, ok := fakePaths(t, s)["yard"]; return ok })
}

func TestForwardErrorReported(t *testing.T) {
	s := startFake(t)
	ctx := context.Background()
	if _, err := s.StartStream(ctx, "door", 0); err != nil {
		t.Fatal(err)
	}
	if ok, msg := s.Health(); !ok {
		t.Fatalf("应当健康: %s", msg)
	}
	_ = s.api.do(ctx, http.MethodGet, "/test/fail/door", nil, nil)
	eventually(t, "记录错误", func() bool { return s.Cameras(ctx)[0].Error != "" })
	if ok, msg := s.Health(); ok || !strings.Contains(msg, "door") {
		t.Fatalf("应当降级: %v %s", ok, msg)
	}
}

func TestMissingBinaryDoesNotFailStart(t *testing.T) {
	cfg := testConfig(t)
	cfg.MediaMTXPath = filepath.Join(t.TempDir(), "no-such-mediamtx")
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("缺少 MediaMTX 不应使启动失败: %v", err)
	}
	eventually(t, "报告问题", func() bool { return strings.Contains(s.Problem(), "未运行") })
	if _, err := s.StartStream(context.Background(), "door", 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopEndsChildProcess(t *testing.T) {
	s := startFake(t)
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.api.ping(context.Background()); err == nil {
		t.Fatal("子进程仍在运行")
	}
}

func TestGeneratedConfigClosesAllServers(t *testing.T) {
	cfg := testConfig(t)
	path, err := writeConfig(cfg, "apipw")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("权限: %v %v", info.Mode(), err)
	}
	data, _ := os.ReadFile(path)
	var conf map[string]any
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"rtsp", "rtmp", "hls", "webrtc", "srt", "moq", "metrics", "pprof", "playback"} {
		if conf[key] != false {
			t.Errorf("%s 应关闭", key)
		}
	}
	if strings.Contains(string(data), "camPass99") || strings.Contains(string(data), "s3cret") {
		t.Error("凭据不应写入配置文件")
	}
}

func TestRedact(t *testing.T) {
	r := newRedactor(testConfig(t))
	for _, line := range []string{
		"forwarding to 'rtmps://h:1936/door?pass=s3cret%26pw%3D1&user=edge'",
		"source rtsp://admin:camPass99@10.0.0.2:554/sub failed",
		"auth failed with s3cret&pw=1 and camPass99",
		"url rtsp://u:p@ss@host/x?token=abcdef",
	} {
		got := r.clean(line)
		for _, secret := range []string{"s3cret", "camPass99", "abcdef", "p@ss", "=edge"} {
			if strings.Contains(got, secret) {
				t.Errorf("未去除 %q: %s", secret, got)
			}
		}
	}
	if got := r.clean("INF [path door] stream is available"); got != "INF [path door] stream is available" {
		t.Errorf("正常日志被改动: %s", got)
	}
}

func TestConfigFromViper(t *testing.T) {
	load := func(yaml string) (Config, error) {
		v := viper.New()
		v.SetConfigType("yaml")
		if err := v.ReadConfig(strings.NewReader(yaml)); err != nil {
			t.Fatal(err)
		}
		return ConfigFromViper(v, "/data")
	}
	if cfg, err := load("video:\n  enabled: false\n  target: {url: bad}\n"); err != nil || cfg.Enabled {
		t.Fatalf("未启用时不校验: %v", err)
	}
	valid := `
video:
  enabled: true
  default_duration: 2m
  target:
    url: rtmps://cloud:1936
    fingerprint: "` + strings.TrimSuffix(strings.Repeat("AB:", 32), ":") + `"
  cameras:
    - {name: door, source: "rtsp://10.0.0.2/sub"}
`
	cfg, err := load(valid)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultDuration != 2*time.Minute || cfg.MaxStreams != 2 || cfg.APIAddress != "127.0.0.1:9997" ||
		cfg.WorkDir != filepath.Join("/data", "video") || cfg.Target.Fingerprint != strings.Repeat("ab", 32) {
		t.Fatalf("默认值错误: %+v", cfg)
	}
	for name, change := range map[string][2]string{
		"明文 rtmp":  {"rtmps://cloud:1936", "rtmp://cloud:1936"},
		"地址带账号":    {"rtmps://cloud:1936", "rtmps://u:p@cloud:1936"},
		"指纹长度":     {"AB:AB:AB:", ""},
		"名称含斜杠":    {"name: door", "name: a/b"},
		"非 rtsp 源": {"rtsp://10.0.0.2/sub", "http://10.0.0.2/sub"},
		"时长缺单位":    {"2m", "120"},
		"接口监听外网":   {"  enabled: true\n", "  enabled: true\n  api_address: 0.0.0.0:9997\n"},
	} {
		bad := strings.Replace(valid, change[0], change[1], 1)
		if bad == valid {
			t.Fatalf("%s: 用例没有改动配置", name)
		}
		if _, err := load(bad); err == nil {
			t.Errorf("%s: 应当报错", name)
		}
	}
}
