# 规则目录

`rule_engine.rules_dir`（默认 `./rules`，包括子目录）下的 JSON 文件都会被规则引擎加载，修改后自动热加载。这里的文件同时是**示例**和**测试数据**：

- `go test ./internal/rules/...` 会用规则引擎的校验检查这里的所有规则（`TestRepoRuleFilesAreValid`、`TestRepoRulesPassActionValidation`），校验失败的规则在加载时会被跳过。
- 启用规则后，将条件中的设备 ID 和点位键改为实际数据源对应的值。协议联调可使用 [独立南向模拟器](../docs/quick_start.md#用多协议模拟器接入南向数据)。
- `enabled: false` 的规则需要对应的设备或配置才有意义，按需打开。

规则的写法见 [docs/rule_engine.md](../docs/rule_engine.md)，更多场景示例见 [docs/rule_examples.md](../docs/rule_examples.md)。

## 文件说明

### 告警

| 文件 | 默认 | 说明 |
|---|---|---|
| `temperature_alert.json` | 启用 | 温度超过 40 时告警 |
| `temperature_window_alert.json` | 关闭 | 5 分钟内最高温度超过 40 时告警，回落后自动解决（aggregate → alert，告警 `condition` 判断 `agg_max`，`resolve_on_recover`） |
| `humidity_test_always_match.json` | 关闭 | 匹配所有湿度数据的测试告警（没有节流，打开后告警量很大） |

### 过滤

| 文件 | 默认 | 说明 |
|---|---|---|
| `pressure_range_check.json` | 启用 | 压力范围过滤 + 转换 |
| `network_quality_filter.json` | 启用 | 按网络延迟过滤 |
| `vibration_anomaly_filter.json` | 启用 | 振动数据统计异常（Z-score）过滤 |
| `temperature_filter_test.json` | 关闭 | 范围、去重、速率限制三个过滤器串联 |

### 转换

| 文件 | 默认 | 说明 |
|---|---|---|
| `temperature_unit_conversion.json` | 启用 | 摄氏度转华氏度 |
| `lookup_mapping_example.json` | 启用 | 查找表：状态码映射为文本 |
| `network_performance_index.json` | 启用 | 表达式计算网络性能指数 |
| `vibration_energy_calculation.json` | 启用 | 按振动幅度和转速计算能量 |
| `device_id_pattern_validation.json`、`mac_address_validation.json`、`version_string_parsing.json`、`log_pattern_extraction.json` | 启用 | 正则条件 + 转换 + 告警 |
| `complex_regex_test.json` | 关闭 | 复杂正则测试 |
| `advanced_condition_testing.json` | 关闭 | 嵌套条件和表达式测试 |

### 聚合

| 文件 | 默认 | 说明 |
|---|---|---|
| `humidity_monitor.json` | 启用 | 湿度聚合统计 |
| `vibration_performance_monitor.json` | 启用 | 振动性能指标聚合 |
| `vector_statistics_rule.json` | 启用 | 向量 → 模长转换 → 聚合 |
| `array_analysis_rule.json` | 启用 | 数组过滤 → 聚合 |
| `network_latency_trend_analysis.json` | 关闭 | 网络延迟趋势 |

### 复合数据（GPS、向量、颜色、数组）

| 文件 | 默认 | 说明 |
|---|---|---|
| `gps_location_transform.json`、`gps_location_transform_inline.json`、`gps_distance_calculation.json`、`location_analysis_rule.json` | 启用 | GPS 字段访问、距离计算、转发 |
| `vector3d_magnitude_analysis.json` | 启用 | 3D 向量模长 |
| `color_analysis_rule.json` | 启用 | 颜色数据转换 + 聚合 |
| `composite_data_monitor.json` | 启用 | 所有复合类型的综合监控 |
| `color_data_test.json`、`vector_expression.json`、`test_generic_expression.json` | 关闭 | 复合数据表达式函数测试 |
| `composite/01_*.json` ~ `composite/08_*.json` | 部分启用 | 复合数据分类测试：GPS、向量模长、GPS 距离、向量表达式、颜色、通用向量、数组、综合动作 |

### 设备控制

| 文件 | 默认 | 说明 |
|---|---|---|
| `fan_control_write.json` | 关闭 | 温度超过 80 打开风扇、回落后关闭（`write` 动作 + `reset_value`），需要在适配器中把目标点配置为 `writable` |

## 调试

- 规则是否加载：启动日志中搜索规则 ID；校验失败的规则会记录"规则验证失败，已跳过"。
- 规则是否命中：订阅 `iot.rules.matched`（`nats sub iot.rules.matched`），或在 Web 规则页查看。
- 动作输出：聚合结果 `iot.rules.aggregate.>`，forward `iot.rules.forward.>`（或配置的 subject），transform `transformed.>`，告警 `iot.alerts.>`。
