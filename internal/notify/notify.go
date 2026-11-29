// Package notify 发送邮件和短信通知，规则引擎的告警渠道和 Web 告警的通知渠道共用。
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout 单次发送的默认超时
const DefaultTimeout = 15 * time.Second

// EmailConfig SMTP 邮件配置
type EmailConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	To       []string
	// TLS："ssl"（隐式 TLS，465 端口默认）、"starttls"（服务器支持时升级，其他端口默认）、"none"
	TLS string
	// InsecureSkipVerify 跳过证书校验（仅用于内网自签证书）
	InsecureSkipVerify bool
}

// EmailConfigFromMap 从渠道配置解析：smtp_host、smtp_port、username、password、from、
// to 或 recipients（数组或逗号分隔的字符串）、tls、insecure_skip_verify
func EmailConfigFromMap(m map[string]interface{}) (EmailConfig, error) {
	c := EmailConfig{
		Host:     str(m["smtp_host"]),
		Port:     toInt(m["smtp_port"]),
		Username: str(m["username"]),
		Password: str(m["password"]),
		From:     str(m["from"]),
		TLS:      strings.ToLower(str(m["tls"])),
	}
	if b, ok := m["insecure_skip_verify"].(bool); ok {
		c.InsecureSkipVerify = b
	}
	c.To = strList(m["to"])
	if len(c.To) == 0 {
		c.To = strList(m["recipients"])
	}
	if c.Host == "" {
		return c, errors.New("邮件渠道缺少 smtp_host")
	}
	if c.Port == 0 {
		c.Port = 587
	}
	if c.From == "" {
		c.From = c.Username
	}
	if c.From == "" {
		return c, errors.New("邮件渠道缺少 from")
	}
	if len(c.To) == 0 {
		return c, errors.New("邮件渠道缺少收件人（to 或 recipients）")
	}
	if c.TLS == "" {
		if c.Port == 465 {
			c.TLS = "ssl"
		} else {
			c.TLS = "starttls"
		}
	}
	switch c.TLS {
	case "ssl", "starttls", "none":
	default:
		return c, fmt.Errorf("tls 只能是 ssl、starttls 或 none: %q", c.TLS)
	}
	return c, nil
}

// SendEmail 发送 HTML 邮件。以前用 smtp.SendMail，不支持 465 端口的隐式 TLS，也没有超时
func SendEmail(ctx context.Context, c EmailConfig, subject, htmlBody string) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
		defer cancel()
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	tlsCfg := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: c.InsecureSkipVerify} // #nosec G402 -- 仅在配置中显式开启时跳过校验
	dialer := &net.Dialer{}
	var conn net.Conn
	var err error
	if c.TLS == "ssl" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器 %s 失败: %w", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("SMTP 握手失败: %w", err)
	}
	defer func() { _ = client.Close() }()

	if c.TLS == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("STARTTLS 失败: %w", err)
			}
		}
	}
	if c.Username != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
				return fmt.Errorf("SMTP 认证失败: %w", err)
			}
		}
	}
	if err := client.Mail(c.From); err != nil {
		return fmt.Errorf("MAIL FROM 失败: %w", err)
	}
	for _, to := range c.To {
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("收件人 %s 被拒绝: %w", to, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("DATA 失败: %w", err)
	}
	msg := "From: " + c.From + "\r\n" +
		"To: " + strings.Join(c.To, ", ") + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", subject) + "\r\n" +
		"Date: " + time.Now().Format(time.RFC1123Z) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=UTF-8\r\n" +
		"\r\n" + htmlBody + "\r\n"
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("写入邮件内容失败: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("发送邮件失败: %w", err)
	}
	return client.Quit()
}

// SMSConfig 短信网关配置：向 service_url 为每个号码 POST 一个 JSON 请求
type SMSConfig struct {
	ServiceURL   string
	APIKey       string
	APISecret    string
	PhoneNumbers []string
	Headers      map[string]string
	MaxLength    int // 消息最大字符数（按字符而不是字节截断），默认 300
}

// SMSConfigFromMap 从渠道配置解析：service_url、api_key、api_secret、phone_numbers（数组或逗号分隔）、headers、max_length
func SMSConfigFromMap(m map[string]interface{}) (SMSConfig, error) {
	c := SMSConfig{
		ServiceURL:   str(m["service_url"]),
		APIKey:       str(m["api_key"]),
		APISecret:    str(m["api_secret"]),
		PhoneNumbers: strList(m["phone_numbers"]),
		MaxLength:    toInt(m["max_length"]),
		Headers:      map[string]string{},
	}
	if h, ok := m["headers"].(map[string]interface{}); ok {
		for k, v := range h {
			c.Headers[k] = str(v)
		}
	}
	if c.ServiceURL == "" {
		return c, errors.New("短信渠道缺少 service_url")
	}
	if len(c.PhoneNumbers) == 0 {
		return c, errors.New("短信渠道缺少 phone_numbers")
	}
	if c.MaxLength <= 0 {
		c.MaxLength = 300
	}
	return c, nil
}

// SendSMS 通过短信网关发送。请求体：{"api_key","api_secret","phone_number","message"}；
// 任何一个号码失败时返回错误（列出失败的号码）
func SendSMS(ctx context.Context, client *http.Client, c SMSConfig, message string) error {
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	if r := []rune(message); len(r) > c.MaxLength {
		message = string(r[:c.MaxLength-1]) + "…"
	}
	var failed []string
	for _, phone := range c.PhoneNumbers {
		if err := postJSON(ctx, client, c.ServiceURL, c.Headers, map[string]interface{}{
			"api_key": c.APIKey, "api_secret": c.APISecret, "phone_number": phone, "message": message,
		}); err != nil {
			failed = append(failed, phone+"("+err.Error()+")")
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d 个号码发送失败: %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}

func postJSON(ctx context.Context, client *http.Client, url string, headers map[string]string, body interface{}) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func str(v interface{}) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func toInt(v interface{}) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

// strList 解析字符串数组或逗号/分号分隔的字符串
func strList(v interface{}) []string {
	var out []string
	add := func(s string) {
		for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	switch x := v.(type) {
	case string:
		add(x)
	case []interface{}:
		for _, e := range x {
			add(str(e))
		}
	case []string:
		for _, e := range x {
			add(e)
		}
	}
	return out
}
