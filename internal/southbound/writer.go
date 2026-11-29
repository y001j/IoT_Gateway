package southbound

import (
	"context"
	"errors"
)

// 写入（反向控制）相关的错误，调用方用 errors.Is 判断
var (
	// ErrPointNotWritable 数据点不存在或没有配置为可写
	ErrPointNotWritable = errors.New("数据点不可写")
	// ErrInvalidValue 写入值的类型或范围不合法
	ErrInvalidValue = errors.New("写入值无效")
	// ErrNotConnected 设备当前未连接
	ErrNotConnected = errors.New("设备未连接")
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
