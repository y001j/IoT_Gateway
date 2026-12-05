package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Build 按配置生成客户端 TLS 配置。没有配置任何项时返回 nil（使用系统根证书的默认行为）。
// 证书路径相对于网关的工作目录。
func (c *TLSConfig) Build() (*tls.Config, error) {
	if c == nil || *c == (TLSConfig{}) {
		return nil, nil
	}
	out := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: c.SkipVerify, // #nosec G402 -- 仅在用户显式配置 skip_verify 时跳过证书校验（测试环境）
	}
	if c.CACert != "" {
		pem, err := os.ReadFile(filepath.Clean(c.CACert))
		if err != nil {
			return nil, fmt.Errorf("读取CA证书文件失败: %w", err)
		}
		// 只信任指定的 CA，不再接受系统根证书签发的证书
		out.RootCAs = x509.NewCertPool()
		if !out.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("解析CA证书失败: %s", c.CACert)
		}
	}
	if (c.ClientCert == "") != (c.ClientKey == "") {
		return nil, errors.New("client_cert 和 client_key 必须同时配置")
	}
	if c.ClientCert != "" {
		cert, err := tls.LoadX509KeyPair(c.ClientCert, c.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("加载客户端证书失败: %w", err)
		}
		out.Certificates = []tls.Certificate{cert}
	}
	return out, nil
}
