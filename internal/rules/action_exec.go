package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/internal/model"
)

// 动作的执行选项 async / timeout / retry（以前只是定义了字段，规则引擎从不使用）。
//
//   - timeout：alert、forward 和自定义动作生效。超时后动作返回失败，处理器拿到的 context 被取消
//   - retry：forward 和自定义动作生效，失败后按 100ms 起翻倍的间隔重试（最长 2s）
//   - async：alert、forward 和自定义动作生效，在后台执行，不阻塞后续动作，结果不影响后续动作的输入
//
// filter、transform、aggregate 决定管道的走向，write 有自己的超时和重试（并且本身就是异步的），
// 它们配置 async/retry 时校验报错，timeout 不生效（前端默认给每个动作带 30s）。
// alert 不支持 retry：重新执行会再次发布告警，告警的 webhook/邮件/短信渠道本身是异步发送的。

const (
	maxActionRetry        = 10
	maxAsyncActions       = 64
	retryBaseBackoff      = 100 * time.Millisecond
	retryMaxBackoff       = 2 * time.Second
	smallTimeoutAsSeconds = 1e6 // 小于 1ms 的数字按秒解释（手写的 "timeout": 30）
)

// pipelineAction 决定管道走向或自带异步机制的动作，不支持 async/retry，也不应用 timeout
func pipelineAction(t string) bool {
	switch t {
	case "filter", "transform", "aggregate", "write":
		return true
	}
	return false
}

func timeoutApplies(t string) bool { return !pipelineAction(t) }
func retryApplies(t string) bool   { return !pipelineAction(t) && t != "alert" }
func asyncApplies(t string) bool   { return !pipelineAction(t) }

// validateActionOptions ValidateAction 调用
func validateActionOptions(a *Action) error {
	if a.Timeout < 0 {
		return fmt.Errorf("timeout 不能为负数")
	}
	if a.Retry < 0 || a.Retry > maxActionRetry {
		return fmt.Errorf("retry 必须在 0-%d 之间", maxActionRetry)
	}
	if a.Async && !asyncApplies(a.Type) {
		return fmt.Errorf("%s 动作不支持 async（filter/transform/aggregate 决定后续动作的输入，write 本身已在后台执行）", a.Type)
	}
	if a.Retry > 0 && !retryApplies(a.Type) {
		if a.Type == "alert" {
			return fmt.Errorf("alert 动作不支持 retry（重新执行会重复发布告警；webhook/邮件/短信渠道本身是异步发送的）")
		}
		return fmt.Errorf("%s 动作不支持 retry", a.Type)
	}
	return nil
}

// actionJSON 动作的 JSON 形式：timeout 可以写成 "30s" 或秒数
type actionJSON struct {
	Type    string                 `json:"type"`
	Config  map[string]interface{} `json:"config"`
	Async   bool                   `json:"async,omitempty"`
	Timeout interface{}            `json:"timeout,omitempty"`
	Retry   int                    `json:"retry,omitempty"`
}

// UnmarshalJSON timeout 接受 "30s" 这样的字符串或秒数。以前字段类型是 time.Duration，
// 规则文件中写 "timeout": "30s" 会导致整个文件解析失败；Web 接口保存的纳秒整数仍然兼容
func (a *Action) UnmarshalJSON(data []byte) error {
	var aux actionJSON
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*a = Action{Type: aux.Type, Config: aux.Config, Async: aux.Async, Retry: aux.Retry}
	switch v := aux.Timeout.(type) {
	case nil:
	case float64:
		if v >= smallTimeoutAsSeconds {
			a.Timeout = time.Duration(v) // 旧文件中以纳秒保存的值
		} else {
			a.Timeout = time.Duration(v * float64(time.Second))
		}
	case string:
		d, err := ParseDurationValue(v)
		if err != nil {
			return fmt.Errorf("动作 timeout: %w", err)
		}
		a.Timeout = d
	default:
		return fmt.Errorf("动作 timeout 必须是 \"30s\" 这样的字符串或秒数")
	}
	return nil
}

// MarshalJSON timeout 输出为 "30s" 这样的字符串
func (a Action) MarshalJSON() ([]byte, error) {
	aux := actionJSON{Type: a.Type, Config: a.Config, Async: a.Async, Retry: a.Retry}
	if a.Timeout > 0 {
		aux.Timeout = a.Timeout.String()
	}
	return json.Marshal(aux)
}

// asyncState 异步动作的并发控制
type asyncState struct {
	once    sync.Once
	sem     chan struct{}
	dropped atomic.Int64
	running atomic.Int64
}

func (s *RuleEngineService) asyncSem() chan struct{} {
	s.async.once.Do(func() { s.async.sem = make(chan struct{}, maxAsyncActions) })
	return s.async.sem
}

// GetAsyncActionStats 返回正在执行和因并发上限被丢弃的异步动作数
func (s *RuleEngineService) GetAsyncActionStats() (running, dropped int64) {
	return s.async.running.Load(), s.async.dropped.Load()
}

func (s *RuleEngineService) baseContext() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// runAsyncAction 在后台执行动作，立即返回"已提交"的结果
func (s *RuleEngineService) runAsyncAction(handler ActionHandler, action *Action, point model.Point, rule *Rule) (*ActionResult, error) {
	select {
	case s.asyncSem() <- struct{}{}:
	default:
		n := s.async.dropped.Add(1)
		err := fmt.Errorf("异步动作并发数已达上限 %d，已丢弃（累计 %d）", maxAsyncActions, n)
		return &ActionResult{Type: action.Type, Success: false, Error: err.Error()}, err
	}
	s.async.running.Add(1)
	s.wg.Add(1) // Stop 时等待正在执行的异步动作
	go func() {
		defer s.wg.Done()
		defer s.async.running.Add(-1)
		defer func() { <-s.asyncSem() }()
		defer func() {
			if r := recover(); r != nil {
				log.Error().Interface("panic", r).Str("rule_id", rule.ID).Str("action", action.Type).Msg("异步动作 panic")
			}
		}()
		start := time.Now()
		res, err := s.invokeWithOptions(handler, action, point, rule)
		if err == nil && res != nil && !res.Success {
			err = fmt.Errorf("%s", res.Error)
		}
		if err != nil {
			log.Warn().Err(err).Str("rule_id", rule.ID).Str("action", action.Type).Msg("异步动作执行失败")
		}
		if s.enableMetrics && s.monitor != nil {
			s.monitor.RecordActionExecution(action.Type, time.Since(start), err == nil, err)
		}
	}()
	return &ActionResult{Type: action.Type, Success: true, Output: map[string]interface{}{"async": true}}, nil
}

// invokeWithOptions 按 timeout / retry 执行处理器
func (s *RuleEngineService) invokeWithOptions(handler ActionHandler, action *Action, point model.Point, rule *Rule) (*ActionResult, error) {
	attempts := 1
	if retryApplies(action.Type) && action.Retry > 0 {
		attempts += action.Retry
	}
	backoff := retryBaseBackoff
	var res *ActionResult
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-s.baseContext().Done():
				return res, err
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > retryMaxBackoff {
				backoff = retryMaxBackoff
			}
		}
		res, err = s.invokeOnce(handler, action, point, rule)
		if err == nil && (res == nil || res.Success) {
			if i > 0 && res != nil {
				if out, ok := res.Output.(map[string]interface{}); ok {
					out["attempts"] = i + 1
				}
			}
			return res, nil
		}
	}
	if attempts > 1 {
		msg := ""
		if err != nil {
			msg = err.Error()
		} else if res != nil {
			msg = res.Error
		}
		err = fmt.Errorf("重试 %d 次后仍然失败: %s", attempts-1, strings.TrimSpace(msg))
		if res != nil {
			res.Success = false
			res.Error = err.Error()
		}
	}
	return res, err
}

// invokeOnce 执行一次处理器；配置了 timeout 时超时返回失败（处理器在后台继续执行到它自己检查 context 为止）
func (s *RuleEngineService) invokeOnce(handler ActionHandler, action *Action, point model.Point, rule *Rule) (*ActionResult, error) {
	if action.Timeout <= 0 || !timeoutApplies(action.Type) {
		return handler.Execute(s.baseContext(), point, rule, action.Config)
	}
	ctx, cancel := context.WithTimeout(s.baseContext(), action.Timeout)
	defer cancel()
	type outcome struct {
		res *ActionResult
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{err: fmt.Errorf("动作 panic: %v", r)}
			}
		}()
		res, err := handler.Execute(ctx, point, rule, action.Config)
		ch <- outcome{res, err}
	}()
	select {
	case o := <-ch:
		return o.res, o.err
	case <-ctx.Done():
		err := fmt.Errorf("动作执行超时（%s）", action.Timeout)
		return &ActionResult{Type: action.Type, Success: false, Error: err.Error()}, err
	}
}
