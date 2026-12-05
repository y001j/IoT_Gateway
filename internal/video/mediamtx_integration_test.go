package video

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealMediaMTX 用真实的 MediaMTX 走完整链路：摄像头 (RTSP) → 网关管理的实例 → 云端 (RTMPS)。
//
//	MEDIAMTX_BIN=/path/to/mediamtx go test -run TestRealMediaMTX -v ./internal/video/
//
// 另需 PATH 中有 ffmpeg（生成测试画面）。
func TestRealMediaMTX(t *testing.T) {
	binary := os.Getenv("MEDIAMTX_BIN")
	if binary == "" {
		t.Skip("未设置 MEDIAMTX_BIN")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("没有 ffmpeg")
	}
	dir := t.TempDir()
	certPath, keyPath, fingerprint := selfSigned(t, dir)
	const password = "p@ss&w+rd$1=#"

	camAddr, cloudAPI, cloudRTMPS := freeAddress(t), freeAddress(t), freeAddress(t)
	off := map[string]any{"hls": false, "webrtc": false, "srt": false, "moq": false}
	run := func(name string, conf map[string]any) {
		for k, v := range off {
			conf[k] = v
		}
		data, _ := json.Marshal(conf)
		path := filepath.Join(dir, name+".yml")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, binary, path)
		cmd.Dir = dir
		out := &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = out, out
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 3 * time.Second
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cancel()
			_ = cmd.Wait()
			if t.Failed() {
				t.Logf("%s 输出:\n%s", name, out)
			}
		})
	}
	// 摄像头：按需生成测试画面。RTP 包保持默认大小（RTSPS 转发在这种情况下会失败）
	run("camera", map[string]any{
		"rtsp": true, "rtspAddress": camAddr, "rtspTransports": []string{"tcp"}, "rtmp": false,
		"paths": map[string]any{"stream": map[string]any{
			"runOnDemand": "ffmpeg -nostdin -loglevel error -re -f lavfi -i testsrc2=size=640x360:rate=15 " +
				"-c:v libx264 -preset ultrafast -tune zerolatency -bf 0 -g 15 -pix_fmt yuv420p " +
				"-f rtsp -rtsp_transport tcp rtsp://" + camAddr + "/stream",
			"runOnDemandCloseAfter": "2s",
		}},
	})
	run("cloud", map[string]any{
		"rtsp": false, "rtmp": true, "rtmpEncryption": "strict", "rtmpsAddress": cloudRTMPS,
		"rtmpServerCert": certPath, "rtmpServerKey": keyPath,
		"api": true, "apiAddress": cloudAPI,
		"authInternalUsers": []any{
			map[string]any{"user": "edge", "pass": password, "permissions": []any{map[string]any{"action": "publish"}}},
			map[string]any{"user": "any", "ips": []string{"127.0.0.1"}, "permissions": []any{map[string]any{"action": "api"}}},
		},
		"paths": map[string]any{"all_others": map[string]any{}},
	})

	received := func() int64 {
		resp, err := http.Get("http://" + cloudAPI + "/v3/paths/list")
		if err != nil {
			return -1
		}
		defer func() { _ = resp.Body.Close() }()
		var out struct {
			Items []struct {
				Name  string `json:"name"`
				Ready bool   `json:"ready"`
				Bytes int64  `json:"bytesReceived"`
			} `json:"items"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		for _, p := range out.Items {
			if p.Name == "acme/gw01/door" && p.Ready {
				return p.Bytes
			}
		}
		return 0
	}

	cfg := Config{
		Enabled: true, MediaMTXPath: binary, WorkDir: filepath.Join(dir, "gw"), APIAddress: freeAddress(t),
		Target:  Target{URL: "rtmps://" + cloudRTMPS + "/acme/gw01", Username: "edge", Password: password, Fingerprint: fingerprint},
		Cameras: []Camera{{Name: "door", Source: "rtsp://" + camAddr + "/stream"}},
	}
	start := func(cfg Config) *Service {
		s, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Stop(context.Background()) })
		eventually(t, "MediaMTX 就绪: "+s.Problem(), func() bool { return s.Problem() == "" })
		return s
	}
	ctx := context.Background()

	// 指纹错误：云端收不到，错误能反映到状态里
	wrong := cfg
	wrong.Target.Fingerprint = testFingerprint
	s := start(wrong)
	if _, err := s.StartStream(ctx, "door", time.Minute); err != nil {
		t.Fatal(err)
	}
	eventually(t, "指纹错误应报告", func() bool { return strings.Contains(s.Cameras(ctx)[0].Error, "fingerprint") })
	if received() > 0 {
		t.Fatal("指纹错误时云端不应收到画面")
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	s = start(cfg)
	if _, err := s.StartStream(ctx, "door", time.Minute); err != nil {
		t.Fatal(err)
	}
	eventually(t, "云端收到画面", func() bool { return received() > 0 })
	before := received()
	time.Sleep(5 * time.Second)
	if after := received(); after <= before {
		t.Fatalf("画面没有持续: %d -> %d", before, after)
	}
	if st := s.Cameras(ctx)[0]; !st.SourceReady || st.Error != "" {
		t.Fatalf("状态: %+v", st)
	}
	if err := s.StopStream(ctx, "door"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "云端停止", func() bool { return received() == 0 })

	if _, err := s.StartStream(ctx, "door", 3*time.Second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "再次收到", func() bool { return received() > 0 })
	eventually(t, "到期停止", func() bool { return received() == 0 })

	// 不应监听除管理接口外的端口
	for _, port := range []string{"8554", "1935", "8888", "8889"} {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 200*time.Millisecond); err == nil {
			_ = c.Close()
			t.Logf("端口 %s 有程序在监听（请确认不是网关启动的 MediaMTX）", port)
		}
	}
}

func selfSigned(t *testing.T, dir string) (certPath, keyPath, fingerprint string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test cloud"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath = filepath.Join(dir, "server.pem"), filepath.Join(dir, "server.key")
	for path, block := range map[string]*pem.Block{certPath: {Type: "CERTIFICATE", Bytes: der}, keyPath: {Type: "EC PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(der)
	return certPath, keyPath, hex.EncodeToString(sum[:])
}
