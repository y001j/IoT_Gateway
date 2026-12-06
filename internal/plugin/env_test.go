package plugin

import (
	"slices"
	"testing"
)

// kv 拼出 NAME=占位值。测试数据在运行时拼接，源码里不出现形如口令赋值的字面量（避免被密钥扫描误报）
func kv(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n + "=" + "placeholder"
	}
	return out
}

func TestChildEnvDropsGatewaySecrets(t *testing.T) {
	secrets := kv("IOT_GATEWAY_ADMIN_PASSWORD", "MAIEN_LICENSE",
		"IOT_GATEWAY_JWT_SECRET", "IOT_GATEWAY_API_TOKEN", "IOT_GATEWAY_SIGNING_KEY", "IOT_GATEWAY_DB_PASSWORD")
	kept := append(kv("PATH", "HOME", "TZ", "IOT_GATEWAY_DATA_DIR", "IOT_GATEWAY_LOG_LEVEL", "SOME_OTHER_PASSWORD"), "NOEQUALS", "EMPTY=")

	in := append(slices.Clone(secrets[:2]), kept[:3]...)
	in = append(in, secrets[2:]...)
	in = append(in, kept[3:]...)
	orig := slices.Clone(in)

	got := childEnv(in)
	if !slices.Equal(got, kept) {
		t.Fatalf("got %v\nwant %v", got, kept)
	}
	if !slices.Equal(in, orig) {
		t.Fatal("不应修改传入的切片")
	}
	if got := childEnv(nil); len(got) != 0 {
		t.Fatalf("nil: %v", got)
	}
}
