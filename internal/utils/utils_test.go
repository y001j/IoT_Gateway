package utils

import (
	"net/http/httptest"
	"testing"
)

func TestCheckOrigin(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		origin  string
		allowed []string
		want    bool
	}{
		{"无Origin（非浏览器客户端）", "gw:8081", "", nil, true},
		{"同源", "gw:8081", "http://gw:8081", nil, true},
		{"同源大小写不敏感", "GW:8081", "http://gw:8081", nil, true},
		{"跨域默认拒绝", "gw:8081", "http://evil.com", nil, false},
		{"白名单允许", "gw:8081", "http://ui.local:3000", []string{"http://ui.local:3000"}, true},
		{"白名单末尾斜杠", "gw:8081", "http://ui.local:3000", []string{"http://ui.local:3000/"}, true},
		{"通配符", "gw:8081", "http://any.com", []string{"*"}, true},
		{"非法Origin", "gw:8081", "::bad", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://"+c.host+"/ws", nil)
			r.Host = c.host
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if got := CheckOrigin(r, c.allowed); got != c.want {
				t.Fatalf("CheckOrigin = %v, want %v", got, c.want)
			}
		})
	}
}

func TestOriginAllowed(t *testing.T) {
	if ok, wc := OriginAllowed("http://a.com", nil); ok || wc {
		t.Fatalf("空白名单不应允许")
	}
	if ok, wc := OriginAllowed("http://a.com", []string{"http://a.com"}); !ok || wc {
		t.Fatalf("白名单匹配应允许且非通配")
	}
	if ok, wc := OriginAllowed("http://b.com", []string{"*"}); !ok || !wc {
		t.Fatalf("通配符应允许")
	}
	if ok, _ := OriginAllowed("", []string{"http://a.com"}); ok {
		t.Fatalf("空 Origin 不应匹配白名单")
	}
}

func TestSaturatingInt64(t *testing.T) {
	if SaturatingInt64(5) != 5 {
		t.Fatal("普通值应原样转换")
	}
	if SaturatingInt64(1<<63) != 1<<63-1 || SaturatingInt64(^uint64(0)) != 1<<63-1 {
		t.Fatal("超出范围时应取 MaxInt64")
	}
}
