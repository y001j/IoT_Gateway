package actions

import (
	"fmt"
	"strings"

	"github.com/y001j/IoT_Gateway/v3/internal/rules"
)

// 动作配置校验：规则加载和 Web 规则接口（rules.ValidateRule）都会调用，配置错误在保存时就报出来，
// 而不是运行时每个数据点都失败一次
func init() {
	rules.RegisterActionValidator("filter", validateFilterConfig)
	rules.RegisterActionValidator("transform", validateTransformConfig)
	rules.RegisterActionValidator("aggregate", validateAggregateConfig)
	rules.RegisterActionValidator("forward", validateForwardConfig)
}

// filterTypes 与 FilterHandler.shouldFilter 支持的类型一致
var filterTypes = map[string]bool{
	"duplicate": true, "range": true, "rate_limit": true, "pattern": true, "null": true, "threshold": true,
	"time_window": true, "quality": true, "change_rate": true, "statistical_anomaly": true, "consecutive": true,
}

// filterRequired 各过滤类型必须配置的参数（任意一个即可的用 "a|b" 表示）
var filterRequired = map[string][]string{
	"range": {"min|max"}, "rate_limit": {"max_rate"}, "pattern": {"pattern"}, "threshold": {"threshold"},
	"change_rate": {"max_change_rate"}, "quality": {"allowed_quality"}, "consecutive": {"consecutive_count"},
}

func validateFilterConfig(config map[string]interface{}) error {
	v, ok := config["type"]
	if !ok {
		return nil
	}
	t, _ := v.(string)
	if !filterTypes[t] {
		return fmt.Errorf("不支持的过滤类型: %v", v)
	}
	return requireParams("过滤类型 "+t, config, filterRequired[t])
}

// transformRequired 数值转换必须配置的参数（参数可以写在 parameters 中或 config 顶层）
var transformRequired = map[string][]string{
	"scale": {"factor"}, "offset": {"offset"}, "unit_convert": {"from", "to"}, "expression": {"expression"},
	"lookup": {"table"}, "map": {"mapping"}, "clamp": {"min|max"}, "format": {"format"},
}

// requireParams 检查参数是否配置：参数名写错时处理器会静默使用默认值或每次执行都失败
func requireParams(what string, config map[string]interface{}, required []string) error {
	params, _ := config["parameters"].(map[string]interface{})
	has := func(k string) bool {
		if _, ok := params[k]; ok {
			return true
		}
		_, ok := config[k]
		return ok
	}
	for _, req := range required {
		found := false
		for _, k := range strings.Split(req, "|") {
			if has(k) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s 需要配置参数 %s", what, strings.ReplaceAll(req, "|", " 或 "))
		}
	}
	return nil
}

// transformTypes 与 TransformHandler 的数值转换（applyValueTransform）和复合数据转换（transformCompositePoint）支持的类型一致
var transformTypes = map[string]bool{
	// 数值
	"pass_through": true, "identity": true, "scale": true, "offset": true, "unit_convert": true, "format": true,
	"expression": true, "lookup": true, "round": true, "clamp": true, "map": true,
	// 复合数据
	"geo_distance": true, "geo_bearing": true, "geo_transform": true, "geo_geofence": true, "geo_coordinate_convert": true,
	"vector_transform": true, "vector_magnitude": true, "vector_normalize": true, "vector_stats": true,
	"vector_projection": true, "vector_cross": true, "vector_dot": true,
	"extract_field": true, "color_convert": true, "color_similarity": true, "color_extract_dominant": true,
	"array_aggregate": true, "matrix_operation": true, "timeseries_analysis": true, "composite_to_array": true,
	"array_filter": true, "array_sort": true, "array_slice": true, "array_smooth": true, "array_normalize": true,
	"array_transform": true,
}

func validateTransformConfig(config map[string]interface{}) error {
	if v, ok := config["type"]; ok {
		t, _ := v.(string)
		if !transformTypes[t] {
			return fmt.Errorf("不支持的转换类型: %v", v)
		}
		if err := requireParams("转换类型 "+t, config, transformRequired[t]); err != nil {
			return err
		}
	}
	if v, ok := config["error_action"]; ok {
		switch v {
		case "error", "ignore", "default":
		default:
			return fmt.Errorf("error_action 只能是 error、ignore 或 default: %v", v)
		}
	}
	return nil
}

func validateAggregateConfig(config map[string]interface{}) error {
	return (&AggregateHandler{}).Validate(config)
}

func validateForwardConfig(config map[string]interface{}) error {
	v, ok := config["subject"]
	if !ok {
		return nil
	}
	subject, isStr := v.(string)
	if !isStr {
		return fmt.Errorf("subject 必须是字符串")
	}
	if subject == "" {
		return nil
	}
	if strings.ContainsAny(subject, " \t\r\n*>") || strings.HasPrefix(subject, ".") || strings.HasSuffix(subject, ".") || strings.Contains(subject, "..") {
		return fmt.Errorf("subject %q 不是合法的发布主题（不能包含空白、通配符或空的层级）", subject)
	}
	return nil
}
