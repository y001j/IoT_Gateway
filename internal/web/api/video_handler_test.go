package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/video"
)

type fakeVideo struct {
	camera   string
	duration time.Duration
	stopped  string
	err      error
}

func (f *fakeVideo) StartStream(_ context.Context, camera string, d time.Duration) (video.Status, error) {
	f.camera, f.duration = camera, d
	return video.Status{Name: camera, Active: true}, f.err
}

func (f *fakeVideo) StopStream(_ context.Context, camera string) error {
	f.stopped = camera
	return f.err
}

func (f *fakeVideo) Cameras(context.Context) []video.Status { return []video.Status{{Name: "door"}} }

func TestVideoAPI(t *testing.T) {
	r, svc := newTestRouter(t, nil)
	viewer := tokenFor(t, svc, "viewer")
	operator := tokenFor(t, svc, "operator")
	const start, stop = "/api/v1/video/cameras/door/start", "/api/v1/video/cameras/door/stop"

	if w := do(t, r, "GET", "/api/v1/video/cameras", viewer, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未启用应返回 503: %d", w.Code)
	}
	fv := &fakeVideo{}
	svc.Video = fv

	var list []video.Status
	decodeData(t, do(t, r, "GET", "/api/v1/video/cameras", viewer, ""), &list)
	if len(list) != 1 || list[0].Name != "door" {
		t.Fatalf("列表: %+v", list)
	}
	if w := do(t, r, "POST", start, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录: %d", w.Code)
	}
	if w := do(t, r, "POST", start, viewer, ""); w.Code != http.StatusForbidden || fv.camera != "" {
		t.Fatalf("viewer 不能打开摄像头: %d", w.Code)
	}
	if w := do(t, r, "POST", start, operator, ""); w.Code != http.StatusOK || fv.camera != "door" || fv.duration != 0 {
		t.Fatalf("默认时长: %d %s", w.Code, w.Body)
	}
	if w := do(t, r, "POST", start, operator, `{"duration_seconds":90}`); w.Code != http.StatusOK || fv.duration != 90*time.Second {
		t.Fatalf("指定时长: %d %v", w.Code, fv.duration)
	}
	for _, bad := range []string{`{"duration_seconds":-1}`, `{"duration_seconds":99999999999}`, `{"duration":60}`, `{"url":"rtmps://x"}`, `nope`} {
		if w := do(t, r, "POST", start, operator, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s 应返回 400: %d", bad, w.Code)
		}
	}
	if w := do(t, r, "POST", stop, operator, ""); w.Code != http.StatusOK || fv.stopped != "door" {
		t.Fatalf("停止: %d", w.Code)
	}
	for err, code := range map[error]int{
		video.ErrUnknownCamera:                 http.StatusNotFound,
		fmt.Errorf("%w: x", video.ErrDuration): http.StatusBadRequest,
		video.ErrTooMany:                       http.StatusConflict,
		video.ErrUnavailable:                   http.StatusServiceUnavailable,
		context.DeadlineExceeded:               http.StatusBadGateway,
	} {
		fv.err = err
		if w := do(t, r, "POST", start, operator, ""); w.Code != code {
			t.Errorf("%v 应返回 %d, got %d", err, code, w.Code)
		}
	}
}
