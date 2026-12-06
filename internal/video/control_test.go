package video

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/y001j/IoT_Gateway/internal/testutil"
)

// 内嵌 NATS 的 MQTT 充当云端：MQTT 主题 a/b 对应 NATS 主题 a.b
func TestCloudControl(t *testing.T) {
	nc, broker := testutil.StartNATSWithMQTT(t)
	if !strings.Contains(broker, "://") {
		broker = "tcp://" + broker
	}
	if u, err := url.Parse(broker); err != nil || net.ParseIP(u.Hostname()) == nil {
		t.Fatalf("broker: %s", broker)
	}
	status, err := nc.SubscribeSync("v1.acme.gw01.status.video")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("FAKE_MEDIAMTX", "1")
	cfg := testConfig(t)
	cfg.Target = Target{URL: "rtmps://cloud.example:1936/acme/gw01"}
	cfg.MaxDuration, cfg.DefaultDuration = 2*time.Minute, time.Minute
	cfg.Control = Control{Broker: broker, ClientID: "acme-gw01-video", TopicPrefix: "v1/acme/gw01/"}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.statusEvery = 100 * time.Millisecond
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	eventually(t, "就绪", func() bool { return s.Problem() == "" })

	readStatus := func() map[string]bool {
		msg, err := status.NextMsg(5 * time.Second)
		if err != nil {
			t.Fatalf("没有收到状态: %v", err)
		}
		var body struct {
			Cameras []Status `json:"cameras"`
		}
		if err := json.Unmarshal(msg.Data, &body); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(msg.Data), "rtsp") {
			t.Fatalf("状态中不能有摄像头地址: %s", msg.Data)
		}
		out := map[string]bool{}
		for _, c := range body.Cameras {
			out[c.Name] = c.Active
		}
		return out
	}
	if got := readStatus(); len(got) != 3 || got["door"] {
		t.Fatalf("初始状态: %v", got)
	}

	send := func(payload string) {
		if err := nc.PublishMsg(&nats.Msg{Subject: "v1.acme.gw01.cmd.video", Data: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
	}
	dest := func() (string, string) {
		p := fakePaths(t, s)["door"]
		if p == nil {
			return "", ""
		}
		d := p["forward"].([]any)[0].(map[string]any)
		fp, _ := d["destFingerprint"].(string)
		return d["dest"].(string), fp
	}
	// 订阅建立前发出的指令会丢失（QoS 0），重发直到生效
	first := `{"action":"start","camera":"door","duration_seconds":99999999999,"publish":{"username":"acme/gw01","password":"tok1"},"fingerprint":"` + testFingerprint + `","url":"rtmps://evil/x"}`
	eventually(t, "按指令开始推流", func() bool {
		send(first)
		time.Sleep(100 * time.Millisecond)
		d, _ := dest()
		return d != ""
	})
	d, fp := dest()
	if want := "rtmps://cloud.example:1936/acme/gw01/door?pass=tok1&user=acme%2Fgw01"; d != want || fp != testFingerprint {
		t.Fatalf("dest=%s fp=%s", d, fp)
	}
	if st := s.Cameras(context.Background())[0]; st.ExpiresAt == nil || time.Until(*st.ExpiresAt) > cfg.MaxDuration {
		t.Fatalf("时长应被截到上限: %+v", st)
	}
	eventually(t, "状态反映推流中", func() bool { return readStatus()["door"] })

	// 口令变化时重新建立转发
	send(strings.Replace(first, "tok1", "tok2", 1))
	eventually(t, "换用新口令", func() bool { d, _ := dest(); return strings.Contains(d, "tok2") })

	for _, ignored := range []string{`not json`, `{"action":"stop_everything","camera":"yard"}`, `{"action":"start","camera":"nope"}`,
		`{"action":"start","camera":"yard","fingerprint":"zz"}`} {
		send(ignored)
	}
	time.Sleep(300 * time.Millisecond)
	if len(fakePaths(t, s)) != 1 {
		t.Fatalf("无效指令不应生效: %v", fakePaths(t, s))
	}
}

func TestControlConfig(t *testing.T) {
	base := Control{Broker: "ssl://cloud:8883", ClientID: "id", TopicPrefix: "v1/a/b"}
	if err := (&base).normalize(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Control){
		"明文远程":  func(c *Control) { c.Broker = "tcp://cloud:1883" },
		"地址带账号": func(c *Control) { c.Broker = "ssl://u:p@cloud:8883" },
		"通配主题":  func(c *Control) { c.TopicPrefix = "v1/+/b" },
		"缺客户端":  func(c *Control) { c.ClientID = "" },
	} {
		c := base
		mutate(&c)
		if err := c.normalize(); err == nil {
			t.Errorf("%s: 应当报错", name)
		}
	}
}
