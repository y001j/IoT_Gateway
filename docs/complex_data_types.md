# 复合数据类型

除了 `int`、`float`、`bool`、`string`、`binary`，数据点的值还可以是复合类型（定义在 `internal/model/point.go`）。规则引擎可以在条件、表达式、转换和聚合中访问它们的子字段。`config.yaml` 中的 `composite_mock_sensors` 适配器会产生所有这些类型的模拟数据，`rules/composite/` 下有对应的示例规则。

## 1. 类型和结构

数据点的 `type` 标识值的类型，`value` 是对应的 JSON 对象：

| type | value 的字段 | 例子 |
|---|---|---|
| `location` | `latitude`、`longitude`、`altitude`、`accuracy`、`speed`、`heading` | GPS 定位 |
| `vector3d` | `x`、`y`、`z` | 加速度计、陀螺仪 |
| `color` | `r`、`g`、`b`、`a` | 颜色传感器 |
| `vector` | `values`（数组）、`dimension`、`labels`、`unit` | 多通道信号 |
| `array` | `values`、`data_type`、`size`、`unit`、`labels` | 多点温度 |
| `matrix` | `values`（二维数组）、`rows`、`cols`、`unit` | 热成像 |
| `timeseries` | `timestamps`、`values`、`unit`、`interval` | 一段采样序列 |

```json
{
  "device_id": "gps_tracker_01",
  "key": "location",
  "type": "location",
  "value": {"latitude": 39.9042, "longitude": 116.4074, "altitude": 45.0, "speed": 25.5, "heading": 120.0, "accuracy": 3.0}
}
```

## 2. 在条件中访问子字段

简单条件用 `value.<子字段>`：

| 类型 | 可用的子字段 |
|---|---|
| `location` | `latitude`、`longitude`、`altitude`、`accuracy`、`speed`、`heading` |
| `vector3d` | `x`、`y`、`z`、`magnitude`（模长）、`x_ratio`/`y_ratio`/`z_ratio`、`dominant_axis` |
| `color` | `r`、`g`、`b`、`a`、`hue`、`saturation`、`lightness` |
| `vector` | `dimension`、`magnitude`/`norm`、`min`、`max`、`sum`、`mean`、`range`、`dominant_dimension`、`dominant_value` |
| `array` | `size`/`length`、`data_type`、`unit` |
| `matrix` | `rows`、`cols`、`unit` |
| `timeseries` | `length`、`unit`、`interval`、`first_value`、`last_value`、`first_timestamp`、`last_timestamp` |

```json
{
  "id": "vehicle_overspeed",
  "name": "车辆超速",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "type", "operator": "eq", "value": "location"},
      {"field": "value.speed", "operator": "gt", "value": 80}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 超速", "throttle": "5m"}}
  ]
}
```

```json
{
  "id": "vibration_magnitude",
  "name": "振动模长超限",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "acceleration"},
      {"field": "value.magnitude", "operator": "gt", "value": 15}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 加速度模长过大", "throttle": "1m"}}
  ]
}
```

以前的写法"任意前缀.子字段"（例如 `location.latitude`、`acceleration.magnitude`）仍然有效。

## 3. 在表达式中使用

表达式可以访问 `value.x`、`value.latitude` 等字段，并提供针对复合数据的函数：

| 类型 | 函数 |
|---|---|
| 向量 | `vectorMagnitude`、`vectorDot`、`vectorCross`、`vectorAngle`、`vectorDistance`、`vectorNormalize`、`genericVectorMagnitude`、`vectorSum`、`vectorMean`、`vectorMin`、`vectorMax` |
| 数组 | `arrayLength`、`arraySum`、`arrayMean`、`arrayMin`、`arrayMax`、`arrayCount`、`arrayGet` |
| 矩阵 | `matrixTrace`、`matrixDeterminant`、`matrixSum`、`matrixMean`、`matrixGet` |
| 时间序列 | `timeSeriesLength`、`timeSeriesMean`、`timeSeriesMin`、`timeSeriesMax`、`timeSeriesTrend`、`timeSeriesVariance`、`timeSeriesStdDev` |
| 通用 | `compositeType`、`compositeSize`、`compositeValidate` |

```json
{"type": "expression", "expression": "compositeType(value) == 'array' && arrayMax(value) > 30"}
```

表达式按 Go 语法解析，`type` 是关键字，不能在表达式中当作变量；判断数据类型请用简单条件 `{"field": "type", ...}` 或 `compositeType(value)`。

## 4. 转换

transform 动作支持以下复合数据转换（参数写法见 `rules/composite/` 和 `rules/` 下的 GPS、向量、颜色、数组示例）：

| 分类 | 转换类型 |
|---|---|
| 地理 | `geo_distance`（到目标点的距离）、`geo_bearing`、`geo_geofence`（是否在圆形围栏内）、`geo_coordinate_convert`、`geo_transform` |
| 向量 | `vector_magnitude`、`vector_normalize`、`vector_stats`、`vector_projection`、`vector_cross`、`vector_dot`、`vector_transform` |
| 颜色 | `color_convert`、`color_similarity`、`color_extract_dominant` |
| 数组/矩阵/序列 | `array_aggregate`、`array_filter`、`array_sort`、`array_slice`、`array_smooth`、`array_normalize`、`array_transform`、`matrix_operation`、`timeseries_analysis`、`composite_to_array` |
| 取子字段 | `extract_field`；或在数值转换上配置 `field`（如 `"field": "value.hue"`），先取出子字段再转换 |

```json
{
  "type": "transform",
  "config": {"type": "round", "field": "value.hue", "precision": 1, "output_key": "hue"}
}
```

## 5. 聚合

聚合函数作用于数值。遇到复合数据时自动取一个代表值：

| 类型 | 取值 |
|---|---|
| `vector3d` | 模长 |
| `location` | `speed` |
| `vector` | 各分量的平均值 |
| `array` | 第一个数值元素 |
| `color` | 亮度（数据中没有亮度字段时无法聚合） |

需要聚合别的字段（例如纬度、红色通道）时，先用 transform 取出该字段，再接 aggregate：

```json
{
  "id": "color_hue_stats",
  "name": "色相统计",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "color_reading"},
  "actions": [
    {"type": "transform", "config": {"type": "round", "field": "value.hue", "precision": 1, "output_key": "hue"}},
    {"type": "aggregate", "config": {"window_type": "count", "window_size": 20, "functions": ["avg", "stddev"], "group_by": ["device_id"]}}
  ]
}
```

## 6. 模拟数据

`composite_mock` 适配器按 `composite_data_types` 生成各类复合数据，完整配置见 `config.yaml` 中的 `composite_mock_sensors`：

```yaml
- name: "composite_mock_sensors"
  type: "composite_mock"
  config:
    interval: "3s"
    composite_data_types:
      - device_id: "gps_tracker_01"
        key: "location"
        data_type: "location"
        location_config:
          start_latitude: 39.9042
          start_longitude: 116.4074
          simulate_movement: true
```
