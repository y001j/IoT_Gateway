package southbound

import (
	"testing"
	"time"
)

func TestTimestampSpecExtract(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	want := time.Date(2026, 12, 1, 8, 30, 15, 0, time.UTC)
	ms := want.Add(123 * time.Millisecond)
	cases := []struct {
		name, value, format string
		want                time.Time // 零值表示应当失败
	}{
		{"自动-秒", `1796113815`, "", want},
		{"自动-秒带小数", `1796113815.123`, "", ms},
		{"自动-毫秒", `1796113815123`, "", ms},
		{"自动-微秒", `1796113815123456`, "", want.Add(123456 * time.Microsecond)},
		{"自动-纳秒保持精度", `1796113815123456789`, "", want.Add(123456789)},
		{"自动-数字字符串", `"1796113815123"`, "", ms},
		{"自动-RFC3339 带时区", `"2026-12-01T16:30:15+08:00"`, "", want},
		{"指定毫秒", `1796113815123`, TimestampUnixMilli, ms},
		{"自定义布局按本地时区", `"2026-12-01 08:30:15"`, "2006-01-02 15:04:05",
			time.Date(2026, 12, 1, 8, 30, 15, 0, time.Local)},
		{"时钟未设置", `0`, "", time.Time{}},
		{"超前过多", `"2027-12-01T00:00:00Z"`, "", time.Time{}},
		{"无法解析", `"昨天"`, "", time.Time{}},
		{"类型错误", `true`, "", time.Time{}},
		{"NaN", `"NaN"`, "", time.Time{}},
	}
	for _, c := range cases {
		doc, err := DecodeTimestampDocument([]byte(`{"meta":{"ts":` + c.value + `}}`))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, err := TimestampSpec{Path: "meta.ts", Format: c.format}.Extract(doc, now)
		if c.want.IsZero() {
			if err == nil {
				t.Errorf("%s: 应当失败，得到 %v", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if d := got.Sub(c.want); d < -time.Microsecond || d > time.Microsecond {
			t.Errorf("%s: 得到 %v，期望 %v", c.name, got, c.want)
		}
	}
	if _, err := (TimestampSpec{Path: "meta.none"}).Extract(map[string]interface{}{}, now); err == nil {
		t.Error("路径不存在应当失败")
	}
}

func TestTimestampSpecValidate(t *testing.T) {
	for _, s := range []TimestampSpec{{}, {Path: "ts"}, {Path: "ts", Format: "unix_ms"}, {Path: "ts", Format: "2006/01/02 15:04"}} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, s := range []TimestampSpec{{Format: "unix"}, {Path: "ts", Format: "unixms"}} {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v 应当校验失败", s)
		}
	}
}
