package mqtt

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/y001j/iot-gateway/internal/model"
)

// testPKI 是测试用的自建 CA 以及它签发的服务器、客户端证书
type testPKI struct {
	caFile, clientCert, clientKey string
	server                        tls.Certificate
	pool                          *x509.CertPool
}

func newTestPKI(t *testing.T) testPKI {
	t.Helper()
	dir := t.TempDir()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	write := func(name, typ string, der []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	caKey := newKey()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(serial int64, usage x509.ExtKeyUsage) ([]byte, *ecdsa.PrivateKey) {
		k := newKey()
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "test"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			ExtKeyUsage: []x509.ExtKeyUsage{usage},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		}, ca, &k.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return der, k
	}

	p := testPKI{pool: x509.NewCertPool()}
	p.caFile = write("ca.pem", "CERTIFICATE", caDER)
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	p.pool.AddCert(caCert)

	serverDER, serverKey := issue(2, x509.ExtKeyUsageServerAuth)
	p.server = tls.Certificate{Certificate: [][]byte{serverDER}, PrivateKey: serverKey}

	clientDER, clientKey := issue(3, x509.ExtKeyUsageClientAuth)
	keyDER, err := x509.MarshalECPrivateKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}
	p.clientCert = write("client.pem", "CERTIFICATE", clientDER)
	p.clientKey = write("client.key", "EC PRIVATE KEY", keyDER)
	return p
}

// startTLSBroker 启动开启 MQTT over TLS 的内嵌 NATS，返回订阅用的连接和 broker 地址
func startTLSBroker(t *testing.T, p testPKI, requireClientCert bool) (*nats.Conn, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	opts := &server.Options{
		ServerName: "test-mqtt-tls", Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		JetStream: true, StoreDir: t.TempDir(), JetStreamMaxMemory: 64 << 20, JetStreamMaxStore: 1 << 30,
	}
	opts.MQTT.Host, opts.MQTT.Port = "127.0.0.1", port
	opts.MQTT.TLSConfig = &tls.Config{Certificates: []tls.Certificate{p.server}, MinVersion: tls.VersionTLS12}
	if requireClientCert {
		opts.MQTT.TLSConfig.ClientAuth = tls.RequireAndVerifyClientCert
		opts.MQTT.TLSConfig.ClientCAs = p.pool
	}
	s, err := server.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		t.Fatal("NATS服务器启动超时")
	}
	nc, err := nats.Connect(s.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		nc.Close()
		s.Shutdown()
		s.WaitForShutdown()
	})
	return nc, fmt.Sprintf("ssl://127.0.0.1:%d", port)
}

func newTLSSink(t *testing.T, broker string, tlsParams map[string]string) *MQTTSink {
	t.Helper()
	cfg, err := json.Marshal(map[string]interface{}{
		"name": "m", "type": "mqtt",
		"params": map[string]interface{}{"broker": broker, "client_id": "gw-tls", "qos": 1, "tls": tlsParams},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := NewMQTTSink()
	s.startTimeout = time.Second
	if err := s.Init(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	return s
}

func TestMQTTSinkTLSWithCustomCA(t *testing.T) {
	p := newTestPKI(t)
	cases := []struct {
		name              string
		requireClientCert bool
		params            map[string]string
	}{
		{"自定义CA", false, map[string]string{"ca_cert": p.caFile}},
		{"客户端证书", true, map[string]string{"ca_cert": p.caFile, "client_cert": p.clientCert, "client_key": p.clientKey}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nc, broker := startTLSBroker(t, p, tc.requireClientCert)
			sub, err := nc.SubscribeSync("iot.>")
			if err != nil {
				t.Fatal(err)
			}
			if err := nc.Flush(); err != nil {
				t.Fatal(err)
			}
			s := newTLSSink(t, broker, tc.params)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.WriteBatch(ctx, []model.Point{model.NewPoint("speed", "plc1", 1.5, model.TypeFloat)}); err != nil {
				t.Fatalf("应能发布: %v", err)
			}
			if _, err := sub.NextMsg(5 * time.Second); err != nil {
				t.Fatalf("broker 未收到消息: %v", err)
			}
		})
	}
}

// 服务器证书不受信任时不能连上，且诊断能给出原因
func TestMQTTSinkTLSRejectsUnknownCA(t *testing.T) {
	p := newTestPKI(t)
	_, broker := startTLSBroker(t, p, false)
	for name, params := range map[string]map[string]string{
		"系统根证书": nil,
		"另一个CA": {"ca_cert": newTestPKI(t).caFile},
	} {
		s := newTLSSink(t, broker, params)
		if s.Healthy() == nil {
			t.Errorf("%s: 不应连接成功", name)
		}
		if err := s.checkTLS(); err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Errorf("%s: 应报告证书错误: %v", name, err)
		}
		_ = s.Stop()
	}
}

func TestMQTTSinkTLSConfigErrors(t *testing.T) {
	p := newTestPKI(t)
	cases := map[string]string{
		"CA文件不存在": `"broker":"ssl://127.0.0.1:1","tls":{"ca_cert":"/no/such/ca.pem"}`,
		"CA内容无效":  fmt.Sprintf(`"broker":"ssl://127.0.0.1:1","tls":{"ca_cert":%q}`, p.clientKey),
		"只有客户端证书": fmt.Sprintf(`"broker":"ssl://127.0.0.1:1","tls":{"client_cert":%q}`, p.clientCert),
		"明文地址":    fmt.Sprintf(`"broker":"tcp://127.0.0.1:1","tls":{"ca_cert":%q}`, p.caFile),
	}
	for name, params := range cases {
		cfg := `{"name":"m","type":"mqtt","params":{"client_id":"x",` + params + `}}`
		if err := NewMQTTSink().Init(json.RawMessage(cfg)); err == nil {
			t.Errorf("%s 应报错", name)
		}
	}
	// 空的 tls 段等于没有配置
	if err := NewMQTTSink().Init(json.RawMessage(`{"name":"m","type":"mqtt","params":{"broker":"tcp://127.0.0.1:1","tls":{}}}`)); err != nil {
		t.Errorf("空 tls 段不应报错: %v", err)
	}
}
