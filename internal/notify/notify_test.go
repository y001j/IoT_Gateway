package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP 最小的 SMTP 服务器：记录 MAIL/RCPT 和邮件内容
type fakeSMTP struct {
	mu    sync.Mutex
	from  string
	rcpts []string
	data  string
	auth  bool
}

func startFakeSMTP(t *testing.T) (*fakeSMTP, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSMTP{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f, ln.Addr().(*net.TCPAddr).Port
}

func (f *fakeSMTP) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			w("250-fake")
			w("250 AUTH PLAIN")
		case strings.HasPrefix(cmd, "AUTH"):
			f.mu.Lock()
			f.auth = true
			f.mu.Unlock()
			w("235 ok")
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			f.mu.Lock()
			f.from = strings.Trim(strings.TrimSpace(line)[10:], "<>")
			f.mu.Unlock()
			w("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			rc := strings.Trim(strings.TrimSpace(line)[8:], "<>")
			if strings.HasPrefix(rc, "reject") {
				w("550 no such user")
				continue
			}
			f.mu.Lock()
			f.rcpts = append(f.rcpts, rc)
			f.mu.Unlock()
			w("250 ok")
		case cmd == "DATA":
			w("354 go")
			var sb strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				sb.WriteString(l)
			}
			f.mu.Lock()
			f.data = sb.String()
			f.mu.Unlock()
			w("250 queued")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func TestSendEmail(t *testing.T) {
	f, port := startFakeSMTP(t)
	cfg, err := EmailConfigFromMap(map[string]interface{}{
		"smtp_host": "127.0.0.1", "smtp_port": float64(port), "username": "u", "password": "p",
		"from": "gw@example.com", "recipients": []interface{}{"a@example.com", "b@example.com"}, "tls": "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := SendEmail(context.Background(), cfg, "【告警】温度过高", "<b>sensor_1</b>"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	auth, from, rcpts, data := f.auth, f.from, len(f.rcpts), f.data
	f.mu.Unlock()
	if !auth || from != "gw@example.com" || rcpts != 2 {
		t.Fatalf("SMTP 会话错误: auth=%v from=%s rcpts=%d", auth, from, rcpts)
	}
	if !strings.Contains(data, "=?utf-8?q?") || !strings.Contains(data, "<b>sensor_1</b>") {
		t.Fatalf("邮件内容错误（中文主题应编码）: %s", data)
	}

	cfg.To = []string{"reject@example.com"}
	if err := SendEmail(context.Background(), cfg, "s", "b"); err == nil || !strings.Contains(err.Error(), "reject@example.com") {
		t.Fatalf("收件人被拒绝应返回错误: %v", err)
	}
}

func TestSendEmailTimeout(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() { // 接受连接但不回应
		c, err := ln.Accept()
		if err == nil {
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	cfg := EmailConfig{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@b", To: []string{"c@d"}, TLS: "none"}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := SendEmail(ctx, cfg, "s", "b"); err == nil || time.Since(start) > time.Second {
		t.Fatalf("服务器无响应时应按超时返回: %v %v", err, time.Since(start))
	}
}

func TestEmailConfigFromMap(t *testing.T) {
	c, err := EmailConfigFromMap(map[string]interface{}{"smtp_host": "smtp.x", "smtp_port": "465", "username": "me@x", "to": "a@x; b@x"})
	if err != nil || c.TLS != "ssl" || c.From != "me@x" || len(c.To) != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	c, _ = EmailConfigFromMap(map[string]interface{}{"smtp_host": "smtp.x", "from": "a@x", "to": "b@x"})
	if c.Port != 587 || c.TLS != "starttls" {
		t.Fatalf("默认端口和 TLS: %+v", c)
	}
	for _, bad := range []map[string]interface{}{
		{"from": "a@x", "to": "b@x"},
		{"smtp_host": "h", "to": "b@x"},
		{"smtp_host": "h", "from": "a@x"},
		{"smtp_host": "h", "from": "a@x", "to": "b@x", "tls": "maybe"},
	} {
		if _, err := EmailConfigFromMap(bad); err == nil {
			t.Errorf("%v 应报错", bad)
		}
	}
}

func TestSendSMS(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		got = append(got, body)
		mu.Unlock()
		if body["phone_number"] == "bad" {
			w.WriteHeader(http.StatusBadRequest)
		}
		if r.Header.Get("X-Token") != "t" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	cfg, err := SMSConfigFromMap(map[string]interface{}{"service_url": srv.URL, "api_key": "k", "phone_numbers": "138,139",
		"headers": map[string]interface{}{"X-Token": "t"}, "max_length": float64(5)})
	if err != nil {
		t.Fatal(err)
	}
	if err := SendSMS(context.Background(), nil, cfg, "温度过高告警"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["message"] != "温度过高…" || got[1]["phone_number"] != "139" {
		t.Fatalf("请求错误（按字符截断）: %v", got)
	}
	cfg.PhoneNumbers = []string{"bad"}
	if err := SendSMS(context.Background(), nil, cfg, "x"); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("失败的号码应返回错误: %v", err)
	}
	if _, err := SMSConfigFromMap(map[string]interface{}{"service_url": "u"}); err == nil {
		t.Fatalf("缺少号码应报错")
	}
}
