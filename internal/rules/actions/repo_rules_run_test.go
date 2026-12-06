package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/rules"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

// repoRulePoints 为规则示例提供确定性的标量和复合值，覆盖实际发布到 NATS 的数据结构。
func repoRulePoints() []model.Point {
	var points []model.Point
	now := time.Now()
	for i := 0; i < 24; i++ {
		v := float64(i)
		batch := []model.Point{
			model.NewPoint("temperature", "temp_sensor_01", 20+v, model.TypeFloat),
			model.NewPoint("humidity", "temp_sensor_01", 45+2*v, model.TypeFloat),
			model.NewPoint("pressure", "pressure_sensor_01", 900+8*v, model.TypeFloat),
			model.NewPoint("altitude", "pressure_sensor_01", 80*v, model.TypeFloat),
			model.NewPoint("vibration", "vibration_sensor_01", v/3, model.TypeFloat),
			model.NewPoint("rotation_speed", "vibration_sensor_01", 1000+120*v, model.TypeFloat),
			model.NewPoint("location", "gps_tracker_01", &model.LocationData{Latitude: 39.9042 + v/1000, Longitude: 116.4074, Altitude: 45, Speed: 2 * v}, model.TypeLocation),
			model.NewPoint("acceleration", "accelerometer_01", &model.Vector3D{X: v/2 - 4, Y: 3, Z: 6}, model.TypeVector3D),
			model.NewPoint("color_reading", "rgb_sensor_01", &model.ColorData{R: 160, G: 60, B: 70, A: 255}, model.TypeColor),
			model.NewPoint("signal_vector", "vector_sensor_01", &model.VectorData{Dimension: 5, Values: []float64{v, 15, 25, 35, 45}, Unit: "voltage"}, model.TypeVector),
			model.NewPoint("measurement_array", "array_sensor_01", &model.ArrayData{Size: 8, Values: []interface{}{v + 10, 20.0, 30.0, 40.0, 50.0, 60.0, 70.0, 80.0}, DataType: "float", Unit: "celsius"}, model.TypeArray),
		}
		for _, p := range batch {
			p.Timestamp = now.Add(time.Duration(i) * 20 * time.Millisecond)
			points = append(points, p)
		}
	}
	return points
}

// TestRepoRulesRunWithoutActionErrors 用代表性数据验证仓库示例规则。
func TestRepoRulesRunWithoutActionErrors(t *testing.T) {
	if _, err := os.Stat("../../../rules"); err != nil {
		t.Skip("rules 目录不存在")
	}
	mgr := rules.NewManager("../../../rules")
	if err := mgr.LoadRules(); err != nil {
		t.Fatal(err)
	}
	points := repoRulePoints()
	// 规则引擎实际收到的是经过 NATS（JSON）传输的数据点，复合值反序列化后是 map
	for _, p := range points[:len(points):len(points)] {
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var decoded model.Point
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		points = append(points, decoded)
	}

	_, nc := testutil.StartNATS(t)
	handlers := map[string]rules.ActionHandler{
		"filter":    NewFilterHandler(),
		"transform": NewTransformHandler(nc),
		"forward":   NewForwardHandler(nc),
		"aggregate": newAggregateActionHandler(),
	}
	evaluator := rules.NewEvaluator()
	var mu sync.Mutex
	failures := map[string]int{}
	matchedRules := 0

	for _, rule := range mgr.ListRules() {
		matched := false
		for _, p := range points {
			ok, err := evaluator.Evaluate(rule.Conditions, p)
			if err != nil {
				failures[fmt.Sprintf("%s 条件: %v", rule.ID, err)]++
				continue
			}
			if !ok {
				continue
			}
			matched = true
			current := p
			for i, action := range rule.Actions {
				h, ok := handlers[action.Type]
				if !ok {
					continue // alert 由规则引擎内置处理器提供
				}
				res, err := h.Execute(context.Background(), current, rule, action.Config)
				if err == nil && res != nil && !res.Success {
					err = fmt.Errorf("%s", res.Error)
				}
				if err != nil {
					mu.Lock()
					failures[fmt.Sprintf("%s 动作[%d] %s (%s/%s): %v", rule.ID, i, action.Type, p.DeviceID, p.Key, err)]++
					mu.Unlock()
					continue
				}
				out, _ := res.Output.(map[string]interface{})
				if f, _ := out["filtered"].(bool); f {
					break
				}
				switch tp := out["transformed_point"].(type) {
				case model.Point:
					current = tp
				case *model.Point:
					current = *tp
				}
			}
		}
		if matched {
			matchedRules++
		}
	}
	keys := make([]string, 0, len(failures))
	for k := range failures {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		t.Errorf("示例规则执行出错（%d 种）:\n%s", len(keys), strings.Join(keys, "\n"))
	}
	t.Logf("%d 个数据点，%d 条规则，其中 %d 条有匹配的数据", len(points), len(mgr.ListRules()), matchedRules)
}
