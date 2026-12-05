# 快速入门

从源码启动网关、打开管理界面、写第一条规则，大约 10 分钟。

## 1. 环境

- Go 1.24+
- Node.js 20.19+ 或 22.12+（管理界面）
- 不需要单独安装 NATS：网关默认启动内嵌的 NATS（含 JetStream）

## 2. 启动网关

```bash
git clone https://github.com/y001j/IoT_Gateway.git
cd IoT_Gateway
go run ./cmd/gateway -config config.yaml
# 或者先编译：go build -o bin/gateway ./cmd/gateway && ./bin/gateway -config config.yaml
```

网关启动后即可访问管理界面。采集数据需配置实际设备，或接入独立的 [多协议模拟器](#用多协议模拟器接入南向数据)。端口：

| 端口 | 用途 |
|---|---|
| 4222 | 内嵌 NATS（被占用时改用 14222） |
| 8080 | `/health`、`/metrics`、`/info`、`/storage` |
| 8081 | Web API（`/api/v1/...`）和 WebSocket |

检查是否正常：

```bash
curl http://localhost:8080/health
```

## 3. 打开管理界面

网关进程只提供 API，管理界面是 `web/frontend` 下的单页应用。开发时用 Vite 启动，它会把 `/api` 代理到 8081：

```bash
cd web/frontend
npm install
npm run dev          # 打开 http://localhost:3000
```

部署时执行 `npm run build`，把 `web/frontend/dist` 交给 Nginx 等 Web 服务器托管，并把 `/api/`（包括 WebSocket `/api/v1/ws/`）反向代理到网关的 8081 端口，见 [README 的部署说明](../README.md#部署管理界面)。

**登录**：首次启动时网关创建管理员账号 `admin`，密码取环境变量 `IOT_GATEWAY_ADMIN_PASSWORD`；没有设置时随机生成，写入 `data/initial_admin_password`（启动日志会提示）。登录后请修改密码并删除该文件。

## 4. 看到数据

- **仪表盘 / 连接监控**：各适配器的数据流量。
- **插件管理**：`config.yaml` 中配置的适配器和连接器实例，可以启停、修改配置。
- **历史数据**：本地暂存默认开启（`storage.enabled`），见 [本地暂存](design_local_storage.md)。

也可以直接订阅 NATS（安装 [nats CLI](https://github.com/nats-io/natscli)）：

```bash
nats sub "iot.data.>"          # 所有采集数据：iot.data.<设备>.<键>
```

## 5. 第一条规则

在 `rules/` 下新建 `my_first_rule.json`（保存后自动加载，不用重启）：

```json
{
  "id": "my_first_rule",
  "name": "温度过高",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 30}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 温度 {{.Value}}", "throttle": "1m"}}
  ]
}
```

规则命中后，告警出现在 Web 界面的"告警管理"页面。也可以手工发一个数据点来触发：

```bash
nats sub "iot.alerts.>" &
nats pub iot.data.sensor_1.temperature '{"device_id":"sensor_1","key":"temperature","value":35.5,"type":"float"}'
```

接下来可以试试：

- 把多个动作串起来：先过滤、再换算、再聚合，见 [规则示例](rule_examples.md)。
- 在 Web 界面的"规则管理"页面用表单创建规则。
- 规则的完整说明见 [规则引擎](rule_engine.md)。

## 6. 接入真实设备

在 `config.yaml` 的 `southbound.adapters` 中添加适配器实例（或在 Web 插件页面修改已有实例的配置）：

| 类型 | 用途 | 说明 |
|---|---|---|
| `modbus` | Modbus TCP/RTU | [Modbus 适配器](modbus_adapter.md)；没有设备时可以使用下方的多协议模拟器，默认配置已有 `modbus_demo` 实例 |
| `opcua` | OPC UA 服务器（只读） | [OPC UA 适配器](opcua_adapter.md) |
| `mqtt_sub` | 订阅外部 MQTT broker | |
| `http` | 轮询 HTTP 接口 | |

设备也可以直接通过内嵌 MQTT 上报（`gateway.mqtt.enabled`），见 [NATS 消息总线](nats_architecture.md#4-内嵌-mqtt)。

### 使用设备时间戳（`mqtt_sub` / `http`）

默认情况下，数据点的时间是网关收到消息的时间。消息本身带有测量时间时，在 `mqtt_sub` 的主题或 `http` 的数据点上配置：

```yaml
topics:
  - topic: devices/sensor_01/temperature   # 消息示例 {"value": 23.5, "meta": {"ts": 1796113815123}}
    key: temperature
    type: float
    path: value
    timestamp_path: meta.ts      # 时间字段的路径，写法与 path 相同
    # timestamp_format: unix_ms  # 可省略
```

| `timestamp_format` | 含义 |
|---|---|
| 省略 | 自动识别：数字按数量级判断秒、毫秒、微秒或纳秒，字符串按 RFC 3339 |
| `unix` / `unix_ms` / `unix_us` / `unix_ns` | 指定单位的 Unix 时间戳 |
| `rfc3339` | 如 `2026-12-01T16:30:15+08:00` |
| Go 时间布局 | 如 `"2006-01-02 15:04:05"`；布局不含时区时按网关本地时区解释 |

- 字段缺失、无法解析、早于 2000 年或超前网关 24 小时以上时，**改用网关时间，数据不丢弃**，日志每分钟最多告警一次。消息不是 JSON 对象时同样如此。
- 设备时钟需要自行保证准确，网关不做校正。
- 迟到很久的数据仍会正常转发和续传，但汇总层（`storage.rollup`）对应窗口已写出时不会计入（计为 `late_points`），按时间间隔判断的过滤规则也会按设备时间计算。

### 用多协议模拟器接入南向数据

用管理员账号打开「设备管理 → 设备模拟器」，选择 Modbus TCP、MQTT 或 HTTP 后点击「启动模拟器」。勾选「同时启动采集」可启用对应的示例适配器。也可以先启动模拟器，再点击该行的「启动采集」。设备列表会标记使用本机模拟端点的示例设备，采集后可在详情中查看最新值。

页面启动的模拟器只监听网关本机，互相独立。停止时会同时停止由该模拟器启动、且未独立重启过的采集实例。已由其他方式启动的进程和采集实例仍由原来的入口管理。地址被占用时，页面会提示端口冲突。

| 协议 | 默认地址 | 模拟内容 | 网关适配器 |
|---|---|---|---|
| MQTT | `tcp://127.0.0.1:1884` | 温度、湿度和运行状态，主题前缀 `sim/mqtt_sensor_01/`，每秒发布一次 | `mqtt_sub` |
| HTTP | `http://127.0.0.1:18090/telemetry` | `GET` 返回温度、湿度、运行状态和时间戳 JSON | `http` |
| Modbus TCP | `127.0.0.1:1503` | 从站 1 冷水机组，从站 2 电表。可写温度设定值和水泵线圈 | `modbus` |

仓库默认配置已预置 `sim_mqtt`、`sim_http` 和 `modbus_demo`，三个采集实例均默认停用。自定义配置可从 [南向模拟器配置](../configs/examples/southbound-sim.yaml) 按名称合并实例，保留 `enabled: false` 以便从页面启动。需要换端口时，在网关配置中设置 `gateway.simulator_ports.mqtt`、`gateway.simulator_ports.http` 或 `gateway.simulator_ports.modbus`，同步更新对应采集实例的连接地址，然后重启网关。未设置端口时使用表中的默认值。

也可保留命令行联调方式，独立启动三种协议：

```bash
go run ./cmd/tools/southbound-sim
```

使用命令行模拟器时，在「插件管理」中启动所需的采集实例。命令行参数 `-mqtt-addr`、`-http-addr`、`-modbus-addr` 设置监听地址，传空字符串可关闭对应协议。修改端口后同步更新采集实例的连接地址。`-interval` 设置 MQTT 发布周期，HTTP 和 Modbus 的采样周期由网关配置。旧的独立 Modbus 模拟器默认使用 `1502`。

采集后可在「连接监控 → 适配器监控」查看对应实例，或订阅 `iot.data.mqtt_sensor_01.temperature`、`iot.data.http_sensor_01.temperature`、`iot.data.chiller_1.supply_temp` 和 `iot.data.meter_1.voltage` 检查数据。

## 7. 输出数据

在 `northbound.sinks` 中添加连接器：`influxdb`、`redis`、`mqtt`、`jetstream`、`websocket`、`console`。默认只接收原始采集数据；要接收规则结果或告警，在连接器上配置 `subscriptions`，见 [NATS 消息总线](nats_architecture.md#3-连接器订阅)。`mqtt`、`influxdb` 连接器默认带断网续传（`buffer.enabled: false` 关闭）；其他类型需要时设置 `buffer.enabled: true`。

### MQTT 连接器使用 TLS

`mqtt` 连接器的 broker 使用 `ssl://`（或 `tls://`、`mqtts://`、`wss://`）地址即为加密连接。服务器证书由公共 CA 签发时不需要其他配置，使用系统根证书校验。自建 CA 或要求客户端证书时配置 `tls`：

```yaml
params:
  broker: "ssl://cloud.example.com:8883"
  client_id: "gw01"
  qos: 1
  topic_tpl: "iot/%s/%s"
  tls:
    ca_cert: "./certs/ca.pem"          # 指定后只信任这个 CA
    client_cert: "./certs/client.pem"  # 可选，与 client_key 成对
    client_key: "./certs/client.key"
```

- 证书路径相对于网关的工作目录；broker 地址中的主机名或 IP 必须写在服务器证书里。
- 配置了 `tls` 但 broker 是 `tcp://` 时连接器初始化失败，避免误以为已加密。
- `skip_verify: true` 关闭服务器证书校验，只用于测试。
- 连接不上时查看日志中的"MQTT TLS握手失败"。

## 8. 常见问题

- **4222 端口被占用**：本机已有 NATS 时网关会直接连接它（同一台机器上运行多个网关会共用这个 NATS）；端口被其他程序占用时改用 14222。
- **前端提示连接失败**：确认网关在运行、8081 端口可访问；`npm run dev` 的代理目标可用环境变量 `VITE_WEB_API_URL` 修改。
- **改了 `config.yaml` 不生效**：配置文件修改后需要重启网关；适配器/连接器的配置可以在 Web 插件页面修改，会自动重启对应实例。
- **规则不生效**：看启动日志里有没有"规则验证失败，已跳过"；确认条件中先用 `key` 选数据点（每个数据点只有一个 key）。
