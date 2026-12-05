package core

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestWebAuthDefaults(t *testing.T) {
	for _, c := range []struct {
		name, yaml        string
		attempts, minimum int
	}{
		{"没有 auth 段", "web_ui: {enabled: true}", 5, 6},
		{"auth 段里没写", "web_ui: {auth: {jwt_secret: x}}", 5, 6},
		{"显式配置", "web_ui: {auth: {max_login_attempts: 3, password_min_length: 12}}", 3, 12},
		{"显式写 0 关闭限制", "web_ui: {auth: {max_login_attempts: 0, password_min_length: 0}}", 0, 0},
	} {
		v := viper.New()
		v.SetConfigType("yaml")
		if err := v.ReadConfig(strings.NewReader(c.yaml)); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadWebConfig(v)
		if err != nil || cfg.Auth.MaxLoginAttempts != c.attempts || cfg.Auth.PasswordMinLength != c.minimum {
			t.Errorf("%s: %d/%d %v", c.name, cfg.Auth.MaxLoginAttempts, cfg.Auth.PasswordMinLength, err)
		}
	}
}
