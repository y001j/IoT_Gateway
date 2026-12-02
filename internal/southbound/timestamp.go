package southbound

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
)

// 设备时间戳格式（timestamp_format）。留空为自动识别；其他值按 Go 时间布局解析。
const (
	TimestampRFC3339   = "rfc3339"
	TimestampUnix      = "unix"
	TimestampUnixMilli = "unix_ms"
	TimestampUnixMicro = "unix_us"
	TimestampUnixNano  = "unix_ns"
)

// maxClockAhead 设备时间超前网关超过该值时视为设备时钟错误
const maxClockAhead = 24 * time.Hour

// minDeviceTime 早于该时间视为设备时钟未设置（常见为 1970 年）
var minDeviceTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// TimestampSpec 描述从消息中读取设备时间戳的方式。Path 为空表示使用网关时间。
type TimestampSpec struct {
	Path   string
	Format string
}

// Validate 校验配置，避免写错的格式在运行时才发现
func (s TimestampSpec) Validate() error {
	if s.Format == "" {
		return nil
	}
	if s.Path == "" {
		return fmt.Errorf("配置了 timestamp_format 但缺少 timestamp_path")
	}
	switch s.Format {
	case TimestampRFC3339, TimestampUnix, TimestampUnixMilli, TimestampUnixMicro, TimestampUnixNano:
		return nil
	}
	if !strings.Contains(s.Format, "2006") {
		return fmt.Errorf("不支持的 timestamp_format %q（可选 rfc3339/unix/unix_ms/unix_us/unix_ns，或包含年份 2006 的 Go 时间布局）", s.Format)
	}
	return nil
}

// DecodeTimestampDocument 解析 JSON 对象并保留数字原文（纳秒时间戳超出 float64 精度）
func DecodeTimestampDocument(payload []byte) (map[string]interface{}, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var doc map[string]interface{}
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("消息不是 JSON 对象: %w", err)
	}
	return doc, nil
}

// Extract 从 DecodeTimestampDocument 的结果中读取时间戳
func (s TimestampSpec) Extract(doc map[string]interface{}, now time.Time) (time.Time, error) {
	var current interface{} = doc
	for _, part := range strings.Split(s.Path, ".") {
		obj, ok := current.(map[string]interface{})
		if !ok {
			return time.Time{}, fmt.Errorf("时间戳路径 %s 不存在", s.Path)
		}
		if current, ok = obj[part]; !ok {
			return time.Time{}, fmt.Errorf("时间戳路径 %s 不存在", s.Path)
		}
	}

	var text string
	switch v := current.(type) {
	case json.Number:
		text = v.String()
	case string:
		text = strings.TrimSpace(v)
	default:
		return time.Time{}, fmt.Errorf("时间戳字段 %s 的类型 %T 不受支持", s.Path, current)
	}

	t, err := parseTimestamp(text, s.Format)
	if err != nil {
		return time.Time{}, fmt.Errorf("解析时间戳 %q 失败: %w", text, err)
	}
	if !PlausibleDeviceTime(t, now) {
		return time.Time{}, fmt.Errorf("时间戳 %s 超出合理范围", t.Format(time.RFC3339))
	}
	return t, nil
}

// PlausibleDeviceTime 判断设备给出的时间是否可信（时钟已设置且没有超前过多）
func PlausibleDeviceTime(t, now time.Time) bool {
	return !t.Before(minDeviceTime) && !t.After(now.Add(maxClockAhead))
}

func parseTimestamp(text, format string) (time.Time, error) {
	switch format {
	case "":
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return parseEpoch(text, "")
		}
		return time.Parse(time.RFC3339Nano, text)
	case TimestampRFC3339:
		return time.Parse(time.RFC3339Nano, text)
	case TimestampUnix, TimestampUnixMilli, TimestampUnixMicro, TimestampUnixNano:
		return parseEpoch(text, format)
	default:
		// 布局不含时区时按网关本地时区解释
		return time.ParseInLocation(format, text, time.Local)
	}
}

// parseEpoch 解析 Unix 时间戳；format 为空时按数量级判断单位
func parseEpoch(text, format string) (time.Time, error) {
	n, intErr := strconv.ParseInt(text, 10, 64)
	var frac float64 // 不足一个单位的部分
	if intErr != nil {
		f, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(f) || math.Abs(f) >= math.MaxInt64 {
			return time.Time{}, fmt.Errorf("不是有效的数字时间戳")
		}
		whole, rest := math.Modf(f)
		n, frac = int64(whole), rest
	}
	if format == "" {
		switch {
		case n < 1e11: // 秒：到公元 5000 年
			format = TimestampUnix
		case n < 1e14:
			format = TimestampUnixMilli
		case n < 1e17:
			format = TimestampUnixMicro
		default:
			format = TimestampUnixNano
		}
	}
	switch format {
	case TimestampUnix:
		return time.Unix(n, int64(math.Round(frac*1e6))*1e3), nil
	case TimestampUnixMilli:
		return time.UnixMilli(n).Add(time.Duration(frac * float64(time.Millisecond))), nil
	case TimestampUnixMicro:
		return time.UnixMicro(n), nil
	default:
		return time.Unix(0, n), nil
	}
}

// TimestampWarner 限制时间戳读取失败的日志频率（每条消息都可能失败）
type TimestampWarner struct {
	last atomic.Int64
}

// Warn 每分钟最多记录一次
func (w *TimestampWarner) Warn(adapter, key string, err error) {
	now := time.Now().UnixNano()
	last := w.last.Load()
	if now-last < int64(time.Minute) || !w.last.CompareAndSwap(last, now) {
		return
	}
	log.Warn().Err(err).Str("name", adapter).Str("key", key).Msg("读取设备时间戳失败，使用网关时间")
}
