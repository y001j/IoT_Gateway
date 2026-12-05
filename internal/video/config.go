// Package video 管理现场摄像头的按需推流。
//
// 网关不处理音视频数据：它启动并监管一个 MediaMTX 子进程，需要观看时通过
// MediaMTX 的本机接口添加路径（从摄像头拉 RTSP，经 RTMPS 转发到云端），到时删除。
package video

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config 配置段 video
type Config struct {
	Enabled bool `mapstructure:"enabled"`
	// MediaMTXPath MediaMTX 可执行文件，默认在 PATH 中查找 mediamtx
	MediaMTXPath string `mapstructure:"mediamtx_path"`
	// WorkDir 存放生成的 MediaMTX 配置文件
	WorkDir string `mapstructure:"work_dir"`
	// APIAddress MediaMTX 管理接口地址，只允许回环地址
	APIAddress string `mapstructure:"api_address"`
	// MaxStreams 同时推流的路数上限
	MaxStreams int `mapstructure:"max_streams"`
	// DefaultDuration / MaxDuration 单次观看的默认时长和上限，到时自动停止
	DefaultDuration time.Duration `mapstructure:"default_duration"`
	MaxDuration     time.Duration `mapstructure:"max_duration"`
	Target          Target        `mapstructure:"target"`
	Cameras         []Camera      `mapstructure:"cameras"`
	Control         Control       `mapstructure:"control"`
}

// Target 推流目标。固定在配置中，启动指令不能指定，避免画面被转发到别处
type Target struct {
	// URL 形如 rtmps://host:1936 或 rtmps://host:1936/前缀，摄像头名接在后面
	URL      string `mapstructure:"url"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	// Fingerprint 服务器证书的 SHA256 指纹（自签证书时必填），可带冒号
	Fingerprint string `mapstructure:"fingerprint"`
}

// Camera 一路摄像头
type Camera struct {
	Name string `mapstructure:"name"`
	// Source 摄像头的 RTSP 地址（建议 H.264 子码流）
	Source string `mapstructure:"source"`
}

var cameraNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ConfigFromViper 读取并校验 video 配置段。未启用时不做校验
func ConfigFromViper(v *viper.Viper, dataDir string) (Config, error) {
	var cfg Config
	if v == nil || !v.GetBool("video.enabled") {
		return cfg, nil
	}
	if err := v.UnmarshalKey("video", &cfg); err != nil {
		return cfg, err
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = filepath.Join(dataDir, "video")
	}
	return cfg, cfg.normalize()
}

// normalize 填充默认值并校验。错误信息中不能包含地址原文（可能带口令）
func (c *Config) normalize() error {
	if c.MediaMTXPath == "" {
		c.MediaMTXPath = "mediamtx"
	}
	if c.APIAddress == "" {
		c.APIAddress = "127.0.0.1:9997"
	}
	if c.MaxStreams == 0 {
		c.MaxStreams = 2
	}
	if c.DefaultDuration == 0 {
		c.DefaultDuration = 5 * time.Minute
	}
	if c.MaxDuration == 0 {
		c.MaxDuration = 30 * time.Minute
	}
	if c.MaxStreams < 0 {
		return fmt.Errorf("max_streams 不能为负数")
	}
	// 时长写成不带单位的数字会被解释为纳秒
	if c.DefaultDuration < time.Second || c.MaxDuration < c.DefaultDuration {
		return fmt.Errorf("需要 1s <= default_duration <= max_duration（时长要带单位，如 5m）")
	}
	host, _, err := net.SplitHostPort(c.APIAddress)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("api_address 必须是回环地址和端口，如 127.0.0.1:9997")
	}

	u, err := url.Parse(c.Target.URL)
	if err != nil || u.Scheme != "rtmps" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("target.url 必须形如 rtmps://host:port[/前缀]，账号写在 username/password 中")
	}
	if c.Target.Fingerprint != "" {
		fp, err := normalizeFingerprint(c.Target.Fingerprint)
		if err != nil {
			return fmt.Errorf("target.fingerprint: %w", err)
		}
		c.Target.Fingerprint = fp
	}
	if err := c.Control.normalize(); err != nil {
		return err
	}

	if len(c.Cameras) == 0 {
		return fmt.Errorf("至少需要配置一路摄像头 (cameras)")
	}
	seen := map[string]bool{}
	for i, cam := range c.Cameras {
		if !cameraNameRe.MatchString(cam.Name) {
			return fmt.Errorf("cameras[%d].name 只能包含字母、数字、下划线和连字符（1-64 个字符）", i)
		}
		if seen[cam.Name] {
			return fmt.Errorf("摄像头名称重复: %s", cam.Name)
		}
		seen[cam.Name] = true
		su, err := url.Parse(cam.Source)
		if err != nil || (su.Scheme != "rtsp" && su.Scheme != "rtsps") || su.Host == "" {
			return fmt.Errorf("摄像头 %s 的 source 必须是 rtsp:// 或 rtsps:// 地址", cam.Name)
		}
	}
	return nil
}

func normalizeFingerprint(s string) (string, error) {
	fp := strings.ToLower(strings.ReplaceAll(s, ":", ""))
	if b, err := hex.DecodeString(fp); err != nil || len(b) != 32 {
		return "", fmt.Errorf("必须是证书的 SHA256 指纹（64 个十六进制字符）")
	}
	return fp, nil
}

// destination 返回某路摄像头的转发地址。MediaMTX 的 RTMPS 转发只接受查询参数形式的账号
func (t Target) destination(camera string) string {
	dest := strings.TrimRight(t.URL, "/") + "/" + camera
	q := url.Values{}
	if t.Username != "" {
		q.Set("user", t.Username)
	}
	if t.Password != "" {
		q.Set("pass", t.Password)
	}
	if len(q) > 0 {
		dest += "?" + q.Encode()
	}
	return dest
}
