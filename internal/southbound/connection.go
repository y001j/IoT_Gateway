package southbound

import "sync/atomic"

// ConnectionChecker 可选接口：报告适配器当前是否连得上数据源。/health 据此降级。
//
// 与 Health() 不同，这里只反映当前连接状态：故障时返回错误，恢复后必须返回 nil；
// "一段时间没有数据"和历史错误不算。可能在任意协程中调用。
type ConnectionChecker interface {
	ConnectionError() error
}

// ConnectionState 供适配器记录连接状态，可嵌入适配器结构体实现 ConnectionChecker
type ConnectionState struct {
	err atomic.Pointer[error]
}

// SetConnectionError 记录当前连接错误，nil 表示连接正常
func (s *ConnectionState) SetConnectionError(err error) {
	if err == nil {
		s.err.Store(nil)
		return
	}
	s.err.Store(&err)
}

// ConnectionError 实现 ConnectionChecker
func (s *ConnectionState) ConnectionError() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}
