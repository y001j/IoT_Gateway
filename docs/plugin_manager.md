# 插件管理器

`internal/plugin` 管理南向适配器（采集数据）和北向连接器（输出数据）的实例，并负责把采集到的数据分发给连接器和 NATS。

## 1. 实例和插件类型

**实例**是 `config.yaml` 中 `southbound.adapters` / `northbound.sinks` 的一项，按 `name` 区分；`type` 决定使用哪个插件：

```yaml
southbound:
  adapters:
    - name: plc_line1          # 实例名：Web 插件页面、启停接口、指标都按它区分
      type: modbus             # 插件类型
      enabled: true            # false 时网关启动时不创建，可以在 Web 页面手动启动
      config: { ... }          # 交给插件的配置
```

插件配置有两种写法：嵌套在 `config` 中（如上），或者不写 `config`、直接写在实例这一层（连接器的特有参数放在 `params` 中，参考 `config.yaml` 中的示例）。

**内置插件**编译在网关里，在各自包的 `init()` 中注册：

| 南向适配器 | 说明 |
|---|---|
| `modbus` | Modbus TCP/RTU，多从站、按位、字符串、写入，见 [Modbus 适配器](modbus_adapter.md) |
| `mqtt_sub` | 订阅外部 MQTT broker |
| `http` | 轮询 HTTP 接口，按 JSON 路径取值 |

| 北向连接器 | 说明 |
|---|---|
| `influxdb` | InfluxDB 2.x |
| `redis` | Redis（Pipeline 批量写入） |
| `mqtt` | 发布到 MQTT broker |
| `jetstream` | 发布到 NATS JetStream 流 |
| `websocket` | WebSocket 推送 |
| `console` | 打印到日志 |
| `nats_subscriber` | 兼容已有配置。新增实例直接在目标连接器配置 `subscriptions` |

新增内置插件时，在 `internal/southbound/<名称>` 或 `internal/northbound/<名称>` 中实现接口并调用 `southbound.Register` / `northbound.Register`，**还必须在 `pkg/gateway/builtin.go` 中添加空白导入**，否则不会被注册。

**外部插件**：网关启动时扫描 `gateway.plugins_dir`（默认 `./plugins`）下的插件描述文件，以 sidecar 进程方式运行，通过 ISP 协议通信，见 [ISP 协议](isp_architecture.md)：

```json
{
  "name": "modbus-sensor",
  "version": "1.0.0",
  "type": "adapter",
  "mode": "isp-sidecar",
  "entry": "modbus-sidecar/modbus-sidecar.exe",
  "isp_port": 62000
}
```

## 2. 接口

```go
// 南向适配器
type Adapter interface {
    Name() string
    Init(cfg json.RawMessage) error
    Start(ctx context.Context, ch chan<- model.Point) error // 采集到的数据写入 ch
    Stop() error
}

// 北向连接器
type Sink interface {
    Name() string
    Init(cfg json.RawMessage) error
    Start(ctx context.Context) error
    Publish(batch []model.Point) error
    Stop() error
}
```

可选接口：

- `southbound.Writer`：支持写入（反向控制），见 [Modbus 适配器](modbus_adapter.md#写入反向控制)。
- `northbound.BatchWriter`：断网续传模式下按批写入并确认；`northbound.HealthChecker`：目标不健康时暂停补发。
- 公共逻辑在 `southbound/base_adapter.go`（健康状态、指标、`SafeSendDataPoint`）和 `northbound/base.go`。值转换用 `northbound.NormalizeValue` / `ToFloat64`，时间戳用 `northbound.PointTime(point)`（采集时间）。

## 3. 数据管道

```
适配器 ──► dataChan ──► runPipeline（按 batch_size / flush_interval 组批）
                              │
              ┌───────────────┼──────────────────────────┐
              ▼               ▼                          ▼
   每个连接器的分发器     NATS iot.data.<设备>.<键>     本地暂存 IOT_RAW（storage.enabled）
   （深拷贝、独立队列）    （规则引擎订阅）               └─► 缓冲连接器的 SinkRunner（断网续传）
```

- 每个连接器有独立的有界队列和写入协程（`dispatcher.go`）。队列满时丢弃并计数，慢的连接器不会阻塞管道和其他连接器。
- 缓冲的连接器（`mqtt`、`influxdb` 默认开启，其他类型需 `buffer.enabled: true`）不走分发器，由 `SinkRunner` 从持久化流读取：目标不可用时数据留在本地磁盘，恢复后按原顺序补发，见 [本地暂存](design_local_storage.md)。
- 主题用 `model.DataSubject` 构造，设备 ID 和键中的 `.`、`*`、`>`、空白会被转义。

管道参数：

```yaml
gateway:
  pipeline:
    batch_size: 100          # 每批最多多少个点
    flush_interval: "50ms"   # 不满一批时最长等待
    channel_size: 10000      # 适配器到管道的通道长度
    sink_queue_size: 256     # 每个连接器分发队列的批数
```

### 连接器接收哪些数据

默认只接收原始采集数据。配置 `subscriptions` 可以接收规则结果、告警，`filter` 按设备和数据键过滤（`sink_routing.go`）：

```yaml
northbound:
  sinks:
    - name: influx_main
      type: influxdb
      subscriptions: ["iot.data.>", "iot.rules.aggregate.>", {subject: "iot.alerts.>", data_type: alert}]
      filter:
        devices: ["temp_*"]
        keys: ["temperature"]
      config: { ... }
```

详见 [NATS 消息总线](nats_architecture.md#3-连接器订阅)。

## 4. 运行时管理

| 操作 | 方式 |
|---|---|
| 查看实例状态 | Web 插件页面；`GET /api/v1/plugins`；`/health` 的 `plugins` 组件 |
| 启动、停止、重启实例 | Web 插件页面；`POST /api/v1/plugins/:name/start|stop|restart`（operator） |
| 新增内置实例 | 管理员在 Web 插件页面点「新增实例」，选择类别和插件类型，填写名称、连接参数和点位。保存后立即出现在列表中，可以按需启动 |
| 修改实例配置 | Web 插件页面；`PUT /api/v1/plugins/:name/config`（admin）。校验通过后只替换 `config.yaml` 中该实例一项（注释保留），`******` 占位的敏感字段沿用原值，运行中的实例用新配置重启，失败则回滚 |
| 缓冲连接器运维 | Web 历史数据页面；`POST /api/v1/storage/sinks/:name/pause|resume|skip|replay`（admin） |
| 写入设备 | Web 设备管理页面；`POST /api/v1/control/write`（管理员或已授权的操作员）；规则的 `write` 动作 |

创建内置实例时，页面通过 `GET /api/v1/plugin-types` 获取可新建实例的内置类型，再通过 `POST /api/v1/plugins` 保存。这两个接口要求管理员权限。创建请求包含 `kind`（`adapter` 或 `sink`）、`type`、`name` 和 `settings`。例如，`settings` 可以包含适配器的 `config` 或连接器的 `params`、`subscriptions` 等配置。

新实例写入网关当前使用的 YAML 配置文件，默认停用，无需重启网关。名称在南向、北向和外部插件之间必须唯一。保存时校验配置，设备和目标系统的连接在手动启动时建立。外部插件仍由网关扫描插件目录发现。

## 5. 文件

```
internal/plugin/
    manager.go          // 实例初始化、启停、管道
    dispatcher.go       // 每个连接器的分发队列
    sink_routing.go     // 连接器 subscriptions / filter
    instances.go        // 实例状态（Web、/health、指标使用）
    instance_config.go  // 在线创建和修改实例配置
    control.go          // 写入路由、NATS 写入命令（gateway.commands）
    loader.go           // 外部插件扫描和 sidecar 进程
    isp_*.go            // ISP 协议客户端和适配器代理
```
