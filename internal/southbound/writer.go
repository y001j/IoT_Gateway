package southbound

import (
	"context"
	"errors"
	"time"
)

// 写入（反向控制）相关的错误，调用方用 errors.Is 判断
var (
	// ErrPointNotWritable 数据点不存在或没有配置为可写
	ErrPointNotWritable = errors.New("数据点不可写")
	// ErrInvalidValue 写入值的类型或范围不合法
	ErrInvalidValue = errors.New("写入值无效")
	// ErrNotConnected 设备当前未连接
	ErrNotConnected = errors.New("设备未连接")
	// ErrWriteUncertain 命令可能已送达，未收到可确认的写入应答。
	ErrWriteUncertain = errors.New("设备写入结果未知")
)

// WritablePoint 一个可写的数据点
type WritablePoint struct {
	Adapter     string   `json:"adapter"`
	DeviceID    string   `json:"device_id"`
	Key         string   `json:"key"`
	DataType    string   `json:"data_type"` // bool、int、float、string
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Description string   `json:"description,omitempty"`
}

// Writer 支持写入的适配器实现的可选接口。
// 只有在适配器配置中明确声明为可写的数据点才能写入；按 device_id + key 寻址，与采集的数据点一致
type Writer interface {
	WritablePoints() []WritablePoint
	WritePoint(ctx context.Context, deviceID, key string, value interface{}) error
}

// WriteResult 区分设备应答与独立读回。读回失败时设备可能已经执行了写入。
type WriteResult struct {
	Status    string      `json:"status"`
	ReadValue interface{} `json:"read_value,omitempty"`
	ReadAt    *time.Time  `json:"read_at,omitempty"`
	Detail    string      `json:"detail,omitempty"`
}

const (
	WriteAcknowledged = "acknowledged"
	WriteVerified     = "verified"
	WriteMismatch     = "mismatch"
	WriteUnknown      = "unknown"
	WriteFailed       = "failed"
	WritePending      = "pending"
)

// VerifiedWriter 在同一设备连接上应答后读回目标点位。
type VerifiedWriter interface {
	WritePointVerified(ctx context.Context, deviceID, key string, value interface{}) (WriteResult, error)
}

// ConfiguredPoint 描述适配器配置里存在的采集点位。
type ConfiguredPoint struct {
	DeviceID    string
	Key         string
	DataType    string
	Interval    time.Duration
	Writable    bool
	Description string
}

type PointCatalog interface {
	ConfiguredPoints() []ConfiguredPoint
}

const ControlAccountRole = "controller"

// WriteActor 为共享控制入口标注调用来源。
type WriteActor struct {
	Source           string `json:"source"`
	AccountCreatedAt string `json:"account_created_at,omitempty"`
	UserID           string `json:"user_id,omitempty"`
	Username         string `json:"username,omitempty"`
	Role             string `json:"-"`
	ClientIP         string `json:"client_ip,omitempty"`
	RuleID           string `json:"rule_id,omitempty"`
	RuleName         string `json:"rule_name,omitempty"`
}

type writeActorKey struct{}

func WithWriteActor(ctx context.Context, actor WriteActor) context.Context {
	return context.WithValue(ctx, writeActorKey{}, actor)
}

func WriteActorFromContext(ctx context.Context) WriteActor {
	if actor, ok := ctx.Value(writeActorKey{}).(WriteActor); ok {
		return actor
	}
	return WriteActor{Source: "internal"}
}
