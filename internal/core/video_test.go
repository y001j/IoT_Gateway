package core

import (
	"context"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/video"
)

// MediaMTX 缺失只让 video 组件降级，不影响网关其他部分
func TestHealthReportsVideo(t *testing.T) {
	rt := newTestRuntime(t)
	rt.started.Store(true)
	vs, err := video.New(video.Config{
		MediaMTXPath: "/nonexistent/mediamtx", WorkDir: t.TempDir(),
		Target:  video.Target{URL: "rtmps://cloud:1936"},
		Cameras: []video.Camera{{Name: "door", Source: "rtsp://10.0.0.2/sub"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.RegisterService(vs)
	if err := vs.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vs.Stop(context.Background()) }()
	time.Sleep(200 * time.Millisecond)

	report := rt.HealthStatus()
	if report.Components["video"].Status != "degraded" || report.Status != "degraded" {
		t.Fatalf("应当只是降级: %+v", report)
	}
}
