# 规则示例

常见场景的规则写法。字段和动作的完整说明见 [规则引擎](rule_engine.md)，仓库 `rules/` 目录下还有一组可以直接运行的示例（见 [rules/README.md](../rules/README.md)）。

本文的 JSON 示例都通过规则引擎的校验（`go test ./internal/rules/actions/ -run TestDocJSONExamplesAreValid`）。

写规则前记住两点：

- **每个数据点只有一个 `key` 和一个 `value`**。条件里先用 `key`（和 `device_id`）选出数据点，再判断 `value`；不要写 `"field": "temperature"`，那会被当成标签名。
- 条件里写明 `device_id` / `key` 的等值条件，规则索引才能跳过无关的数据点。

## 1. 阈值告警

温度超过 40 时告警，同一设备 5 分钟内只告警一次。

```json
{
  "id": "temperature_high",
  "name": "温度过高",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 40}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 温度 {{.Value}}，超过 40", "throttle": "5m"}}
  ]
}
```

## 2. 持续异常才告警，恢复后自动解决

压力持续 1 分钟高于 1.6 才告警；回落后发布恢复事件，Web 端的告警自动解决。

```json
{
  "id": "pressure_sustained_high",
  "name": "压力持续偏高",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "pressure"},
      {"field": "value", "operator": "gt", "value": 1.6}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "critical", "message": "{{.DeviceID}} 压力持续偏高: {{.Value}} MPa", "for": "1m", "resolve_on_recover": true}}
  ]
}
```

## 3. 按窗口统计判断

用 5 分钟窗口的平均值和最大值判断，避免单个毛刺触发告警。聚合结果作为告警的输入，各函数的值在标签 `agg_<函数名>` 中，告警的 `condition` 可以直接写表达式。

```json
{
  "id": "temperature_window",
  "name": "温度窗口统计告警",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "temperature"},
  "actions": [
    {"type": "aggregate", "config": {"window_type": "time", "window": "5m", "functions": ["avg", "max"], "output_key": "{{.Key}}_5m"}},
    {"type": "alert", "config": {
      "level": "warning",
      "message": "{{.DeviceID}} 5 分钟均值 {{.Value}}",
      "condition": "tags.agg_avg > 35 || tags.agg_max > 45",
      "resolve_on_recover": true
    }}
  ]
}
```

条件也可以写成对象：`{"field": "agg_max", "operator": "gt", "value": 45}`（标签字段可以省略 `tags.` 前缀）。

## 4. 数据清洗：范围过滤 + 单位换算

丢弃超出量程的值，再把摄氏度换算成华氏度。转换结果发布到 `transformed.<设备>.temperature_f`。

```json
{
  "id": "temperature_clean_convert",
  "name": "温度清洗与换算",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "temperature"},
  "actions": [
    {"type": "filter", "config": {"type": "range", "min": -40, "max": 125}},
    {"type": "transform", "config": {"type": "unit_convert", "parameters": {"from": "C", "to": "F"}, "output_key": "temperature_f", "precision": 1}}
  ]
}
```

## 5. 降采样后只上传统计值

每台设备每 10 个点输出一次平均值、最小值、最大值，发布到 `iot.rules.aggregate.<设备>.<键>_stats`（以及 `_min`、`_max`）。连接器订阅这些主题、不订阅 `iot.data.>`，就只上传统计结果：

```json
{
  "id": "humidity_downsample",
  "name": "湿度降采样",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "humidity"},
  "actions": [
    {"type": "aggregate", "config": {"window_type": "count", "window_size": 10, "functions": ["avg", "min", "max"], "group_by": ["device_id"], "output_key": "{{.Key}}_stats", "forward": true}}
  ]
}
```

```yaml
northbound:
  sinks:
    - name: cloud_mqtt
      type: mqtt
      subscriptions: ["iot.rules.aggregate.>"]   # 不包含 iot.data.>：不上传原始数据
      config: { ... }
```

注意 count 窗口是滑动窗口：攒满 10 个点后每来一个点都会输出。需要固定间隔输出时用 `time` 窗口并在连接器侧控制频率。

## 6. 状态码映射为文本

```json
{
  "id": "status_text",
  "name": "状态码转文本",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "device_id", "operator": "startswith", "value": "pump_"},
      {"field": "key", "operator": "eq", "value": "status_code"}
    ]
  },
  "actions": [
    {"type": "transform", "config": {"type": "lookup", "parameters": {"table": {"0": "停止", "1": "运行", "2": "故障"}, "default": "未知"}, "output_key": "status_text", "output_type": "string"}},
    {"type": "alert", "config": {"level": "error", "message": "{{.DeviceID}} 状态: {{.Value}}", "condition": {"field": "value", "operator": "eq", "value": "故障"}, "resolve_on_recover": true}}
  ]
}
```

## 7. 按设备分组和标签筛选

用正则匹配一组设备，并排除测试设备。

```json
{
  "id": "line_a_vibration",
  "name": "A 线振动超限",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "device_id", "operator": "regex", "value": "^line_a_motor_\\d+$"},
      {"field": "key", "operator": "eq", "value": "vibration"},
      {"not": {"field": "device_id", "operator": "contains", "value": "_test"}},
      {"field": "value", "operator": "gt", "value": 7.1}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 振动 {{.Value}} mm/s", "throttle": "10m"}}
  ]
}
```

引用标签（如 `tags.zone`）时注意：数据点没有该标签会导致条件求值失败、规则不执行，只对一定带有该标签的数据这样写。

## 8. 只在工作时间判断

表达式可以使用 `hour`、`weekday` 等时间变量。

```json
{
  "id": "office_power_after_hours",
  "name": "非工作时间用电",
  "enabled": true,
  "conditions": {
    "type": "expression",
    "expression": "key == 'power' && value > 2000 && (hour < 8 || hour >= 20)"
  },
  "actions": [
    {"type": "alert", "config": {"level": "info", "message": "{{.DeviceID}} 非工作时间功率 {{.Value}} W", "throttle": "1h"}}
  ]
}
```

## 9. 统计异常过滤

偏离最近 30 个点均值 3 倍标准差以上的数据被丢弃，正常数据转发出去。

```json
{
  "id": "flow_anomaly_filter",
  "name": "流量异常值过滤",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "flow"},
  "actions": [
    {"type": "filter", "config": {"type": "statistical_anomaly", "std_threshold": 3, "window_size": 30, "min_samples": 10}},
    {"type": "forward", "config": {"subject": "iot.clean.flow"}}
  ]
}
```

## 10. 联动控制：超温开风扇，回落后关闭

需要在适配器中把 `fan_1/on` 配置为 `writable: true`（见 [Modbus 适配器](modbus_adapter.md#写入反向控制)）。

```json
{
  "id": "fan_control",
  "name": "温度联动风扇",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "device_id", "operator": "eq", "value": "sensor_1"},
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 80}
    ]
  },
  "actions": [
    {"type": "write", "config": {"device_id": "fan_1", "key": "on", "value": true, "reset_value": false, "throttle": "30s"}}
  ]
}
```

数据在 80 上下波动时风扇会来回开关。可以把判断改成窗口统计（先 aggregate，再用 `value_expression` 或配合条件写入），或加大 `throttle`。

## 11. 按测量值计算设定值

把室外温度换算成供水温度设定值写入控制器：`供水温度 = 45 - 0.8 × 室外温度`，结果限制在 30~55 之间（写入点的 `min`/`max` 在适配器中配置）。

```json
{
  "id": "supply_temp_reset",
  "name": "供水温度气候补偿",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "device_id", "operator": "eq", "value": "weather_station"},
      {"field": "key", "operator": "eq", "value": "outdoor_temp"}
    ]
  },
  "actions": [
    {"type": "transform", "config": {"type": "expression", "parameters": {"expression": "45 - 0.8 * value"}, "output_key": "supply_setpoint", "precision": 1}},
    {"type": "transform", "config": {"type": "clamp", "min": 30, "max": 55}},
    {"type": "write", "config": {"device_id": "boiler_1", "key": "supply_setpoint", "value_from_point": true, "throttle": "5m"}}
  ]
}
```

`on_change` 默认开启：换算出的设定值不变时不重复写入。

## 12. 转发到专用主题

把某类设备的数据转发到单独的 NATS 主题，供连接器或外部系统订阅。

```json
{
  "id": "forward_energy",
  "name": "电表数据转发",
  "enabled": true,
  "conditions": {"field": "device_id", "operator": "startswith", "value": "meter_"},
  "actions": [
    {"type": "forward", "config": {"subject": "iot.energy.meters"}}
  ]
}
```

`subject` 是固定的主题，不支持模板；不配置时发布到 `iot.rules.forward.<设备>.<键>`，订阅 `iot.rules.forward.>` 即可按设备区分。
