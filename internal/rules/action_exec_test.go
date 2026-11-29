package rules

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/y001j/iot-gateway/internal/model"
)

// funcHandler 用函数实现的动作处理器
type funcHandler struct {
	name string
	fn   func(ctx context.Context) (*ActionResult, error)
}

func (h *funcHandler) Name() string { return h.name }
func (h *funcHandler) Execute(ctx context.Context, _ model.Point, _ *Rule, _ map[string]interface{}) (*ActionResult, error) {
	return h.fn(ctx)
}

func TestActionTimeout(t *testing.T) {
	s := NewRuleEngineService()
	var cancelled atomic.Bool
	s.RegisterActionHandler("slow", &funcHandler{name: "slow", fn: func(ctx context.Context) (*ActionResult, error) {
		select {
		case <-ctx.Done():
			cancelled.Store(true)
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
			return &ActionResult{Success: true}, nil
		}
	}})
	p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
	start := time.Now()
	res, err := s.executeAction(&Action{Type: "slow", Timeout: 50 * time.Millisecond}, p, &Rule{ID: "r"})
	if err == nil || res.Success || time.Since(start) > time.Second {
		t.Fatalf("应按 timeout 返回失败: %v %+v %v", err, res, time.Since(start))
	}
	time.Sleep(50 * time.Millisecond)
	if !cancelled.Load() {
		t.Fatal("超时后处理器的 context 应被取消")
	}
	// filter/transform/aggregate/write 不应用 timeout（前端默认给每个动作带 30s）
	if timeoutApplies("filter") || timeoutApplies("write") || !timeoutApplies("alert") {
		t.Fatal("timeout 适用范围错误")
	}
}

func TestActionRetry(t *testing.T) {
	s := NewRuleEngineService()
	var calls atomic.Int32
	s.RegisterActionHandler("flaky", &funcHandler{name: "flaky", fn: func(context.Context) (*ActionResult, error) {
		if calls.Add(1) < 3 {
			return &ActionResult{Success: false, Error: "暂时失败"}, nil
		}
		return &ActionResult{Success: true, Output: map[string]interface{}{}}, nil
	}})
	p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
	res, err := s.executeAction(&Action{Type: "flaky", Retry: 3}, p, &Rule{ID: "r"})
	if err != nil || !res.Success || calls.Load() != 3 || res.Output.(map[string]interface{})["attempts"] != 3 {
		t.Fatalf("第 3 次应成功: %v %+v calls=%d", err, res, calls.Load())
	}
	calls.Store(-100)
	res, err = s.executeAction(&Action{Type: "flaky", Retry: 1}, p, &Rule{ID: "r"})
	if err == nil || res.Success || calls.Load() != -98 {
		t.Fatalf("重试用完应失败: %v %+v calls=%d", err, res, calls.Load())
	}
	// 没有 retry 时只执行一次
	calls.Store(0)
	s.executeAction(&Action{Type: "flaky"}, p, &Rule{ID: "r"})
	if calls.Load() != 1 {
		t.Fatalf("未配置 retry 应只执行一次, got %d", calls.Load())
	}
}

func TestActionAsync(t *testing.T) {
	s := NewRuleEngineService()
	release := make(chan struct{})
	var done atomic.Bool
	s.RegisterActionHandler("bg", &funcHandler{name: "bg", fn: func(context.Context) (*ActionResult, error) {
		<-release
		done.Store(true)
		return nil, errors.New("后台失败也不影响管道")
	}})
	p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
	start := time.Now()
	res, err := s.executeAction(&Action{Type: "bg", Async: true}, p, &Rule{ID: "r"})
	if err != nil || !res.Success || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("异步动作应立即返回已提交: %v %+v", err, res)
	}
	if running, _ := s.GetAsyncActionStats(); running != 1 {
		t.Fatalf("running = %d", running)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for !done.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	s.wg.Wait()
	if running, _ := s.GetAsyncActionStats(); running != 0 || !done.Load() {
		t.Fatal("异步动作应在后台执行完成")
	}

	// 并发上限
	block := make(chan struct{})
	s.RegisterActionHandler("block", &funcHandler{name: "block", fn: func(context.Context) (*ActionResult, error) { <-block; return &ActionResult{Success: true}, nil }})
	for i := 0; i < maxAsyncActions; i++ {
		s.executeAction(&Action{Type: "block", Async: true}, p, &Rule{ID: "r"})
	}
	if _, err := s.executeAction(&Action{Type: "block", Async: true}, p, &Rule{ID: "r"}); err == nil {
		t.Fatal("超过并发上限应丢弃")
	}
	if _, dropped := s.GetAsyncActionStats(); dropped != 1 {
		t.Fatalf("dropped = %d", dropped)
	}
	close(block)
	s.wg.Wait()
}

func TestActionOptionsValidation(t *testing.T) {
	bad := []Action{
		{Type: "filter", Async: true},
		{Type: "aggregate", Retry: 1},
		{Type: "write", Async: true, Config: map[string]interface{}{"device_id": "d", "key": "k", "value": 1}},
		{Type: "alert", Retry: 2},
		{Type: "forward", Retry: 11},
		{Type: "forward", Timeout: -time.Second},
	}
	for _, a := range bad {
		if err := ValidateAction(&a); err == nil {
			t.Errorf("应校验失败: %+v", a)
		}
	}
	good := []Action{
		{Type: "forward", Retry: 3, Timeout: time.Second},
		{Type: "alert", Async: true, Timeout: 5 * time.Second},
		{Type: "transform", Timeout: 30 * time.Second}, // timeout 不生效但允许（前端默认值）
	}
	for _, a := range good {
		if err := ValidateAction(&a); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
	}
}

func TestActionTimeoutJSON(t *testing.T) {
	var r Rule
	err := json.Unmarshal([]byte(`{"id":"r","actions":[
		{"type":"forward","timeout":"30s","retry":2},
		{"type":"forward","timeout":5},
		{"type":"forward","timeout":30000000000},
		{"type":"forward"}]}`), &r)
	if err != nil {
		t.Fatalf("timeout 字符串写法应能解析（以前整个规则文件解析失败）: %v", err)
	}
	want := []time.Duration{30 * time.Second, 5 * time.Second, 30 * time.Second, 0}
	for i, a := range r.Actions {
		if a.Timeout != want[i] {
			t.Errorf("actions[%d].timeout = %v, want %v", i, a.Timeout, want[i])
		}
	}
	if r.Actions[0].Retry != 2 {
		t.Fatal("retry 丢失")
	}
	data, _ := json.Marshal(r.Actions[0])
	if string(data) != `{"type":"forward","config":null,"timeout":"30s","retry":2}` {
		t.Fatalf("序列化: %s", data)
	}
	if err := json.Unmarshal([]byte(`{"type":"forward","timeout":"abc"}`), &Action{}); err == nil {
		t.Fatal("无效的 timeout 应报错")
	}
}
