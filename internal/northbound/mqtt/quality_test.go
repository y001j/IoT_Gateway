package mqtt

import (
	"encoding/json"
	"testing"

	"github.com/y001j/IoT_Gateway/internal/model"
)

// 正常数据不带 quality（格式不变），异常数据带上
func TestMessageQuality(t *testing.T) {
	s := &MQTTSink{topicTpl: "iot/%s/%s"}
	for _, quality := range []int{0, 2} {
		p := model.NewPoint("k", "d", 1.0, model.TypeFloat)
		p.Quality = quality
		_, payload, err := s.buildMessage(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]interface{}
		if err := json.Unmarshal(payload, &m); err != nil {
			t.Fatal(err)
		}
		got, ok := m["quality"]
		if ok != (quality != 0) || ok && got != float64(quality) {
			t.Errorf("quality=%d: %s", quality, payload)
		}
	}
}
