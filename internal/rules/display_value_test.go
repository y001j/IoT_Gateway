package rules

import "testing"

func TestDisplayValue(t *testing.T) {
	for want, value := range map[string]interface{}{
		"90.6":               90.60000000000001,
		"0.3":                0.1 + 0.2,
		"36.67":              36.666666666666664,
		"31.6":               float32(31.6),
		"0":                  -0.001,
		"1.234567890123e+12": 1234567890123.0, // 整数值与以前的 %v 一致
		"42":                 42,
		"on":                 "on",
	} {
		if got := displayValue(value); got != want {
			t.Errorf("displayValue(%v) = %q, want %q", value, got, want)
		}
	}
}
