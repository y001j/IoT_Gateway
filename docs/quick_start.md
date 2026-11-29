# 快速入门

从源码启动网关、打开管理界面、写第一条规则，大约 10 分钟。

## 1. 环境

- Go 1.24+
- Node.js 18+（管理界面）
- 不需要单独安装 NATS：网关默认启动内嵌的 NATS（含 JetStream）

## 2. 启动网关

```bash
git clone https://github.com/y001j/IoT_Gateway.git
cd IoT_Gateway
go run ./cmd/gateway -config config.yaml
# 或者先编译：go build -o bin/gateway ./cmd/gateway && ./bin/gateway -config config.yaml
```

仓库自带的 `config.yaml` 启用了几个模拟器（mock、composite_mock），启动后马上就有数据。端口：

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
- **历史数据**：需要在 `config.yaml` 中开启 `storage.enabled`，见 [本地暂存](design_local_storage.md)。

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
| `modbus` | Modbus TCP/RTU | [Modbus 适配器](modbus_adapter.md)；没有设备时可以用 `go run ./cmd/tools/modbus-sim` 模拟，`config.yaml` 里已有对应的 `modbus_demo` 实例（默认禁用） |
| `mqtt_sub` | 订阅外部 MQTT broker | |
| `http` | 轮询 HTTP 接口 | |
| `mock`、`composite_mock` | 模拟数据 | |

设备也可以直接通过内嵌 MQTT 上报（`gateway.mqtt.enabled`），见 [NATS 消息总线](nats_architecture.md#4-内嵌-mqtt)。

## 7. 输出数据

在 `northbound.sinks` 中添加连接器：`influxdb`、`redis`、`mqtt`、`jetstream`、`websocket`、`console`。默认只接收原始采集数据；要接收规则结果或告警，在连接器上配置 `subscriptions`，见 [NATS 消息总线](nats_architecture.md#3-连接器订阅)。需要断网续传时开启 `storage.enabled` 并在连接器上设置 `buffer.enabled`。

## 8. 常见问题

- **4222 端口被占用**：本机已有 NATS 时网关会直接连接它（同一台机器上运行多个网关会共用这个 NATS）；端口被其他程序占用时改用 14222。
- **前端提示连接失败**：确认网关在运行、8081 端口可访问；`npm run dev` 的代理目标可用环境变量 `VITE_WEB_API_URL` 修改。
- **改了 `config.yaml` 不生效**：配置文件修改后需要重启网关；适配器/连接器的配置可以在 Web 插件页面修改，会自动重启对应实例。
- **规则不生效**：看启动日志里有没有"规则验证失败，已跳过"；确认条件中先用 `key` 选数据点（每个数据点只有一个 key）。
