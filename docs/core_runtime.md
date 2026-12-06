# 核心运行时

`internal/core` 负责网关进程的启动和生命周期：读取配置、启动或连接 NATS、创建插件管理器、规则引擎、Web 服务、本地暂存，并提供 8080 端口的运维接口。入口是 `cmd/gateway/main.go`（调用 `pkg/gateway` 的 `Main`，内置适配器和连接器在 `pkg/gateway/builtin.go` 中导入）：

```bash
gateway -config config.yaml      # 唯一的命令行参数，默认 config.yaml
```

## 1. 启动流程（`NewRuntime`）

1. 用 viper 读取配置文件（按扩展名识别 YAML/JSON），设置日志级别 `gateway.log_level`。
2. 解析 `storage`（本地暂存）和 `gateway.mqtt`（内嵌 MQTT）配置，配置错误直接退出。
3. 准备 NATS：
   - `gateway.nats_url: "embedded"`：先检查 4222 端口上是否已有 NATS，有则直接连接（同一台机器上的多个网关会共用它，此时不启动内嵌 MQTT）；没有则启动内嵌 NATS + JetStream（端口被其他程序占用时改用 14222，数据目录 `storage.store_dir`，默认 `./data/jetstream`）。开启 `gateway.mqtt.enabled` 时同一个服务器还监听 MQTT。
   - 其他值：作为外部 NATS 地址连接。
   - 连接参数在 `natsOptions()`：断线无限重连；异步错误（例如慢消费者丢消息）计数并反映到 `/health`。
4. 创建 JetStream 上下文；`storage.enabled`（默认开启）时创建本地暂存（`IOT_RAW` 流，可选 `IOT_ROLLUP` 汇总层）。
5. 创建插件管理器（`internal/plugin`），按 `southbound.adapters`、`northbound.sinks` 初始化实例。
6. `rule_engine.enabled` 时创建规则引擎：注册 filter/transform/forward/aggregate 处理器（alert、write 由规则引擎内置），`SetPointWriter(插件管理器)` 让写入动作能写设备。
7. `web_ui.enabled` 时创建 Web 服务（`internal/core/webservice.go` → `internal/web`，默认端口 8081）。
8. 在 `gateway.http_port`（默认 8080）启动运维 HTTP 服务；设为 0 时这些接口只由 Web 端口提供。
9. `gateway.hot_reload.enabled`（默认 true）时监听配置文件：修改后只记录"需要重启"的提示，见 [热加载](HOT_RELOAD_CONFIGURATION.md)。

单个适配器或连接器初始化失败只记录错误并跳过，不会导致网关退出。

## 2. 生命周期

各组件实现 `core.Service`：

```go
type Service interface {
    Name() string
    Init(cfg any) error
    Start(ctx context.Context) error
    Stop(ctx context.Context) error
}
```

- `Runtime.Start`：先启动插件管理器（开始采集和分发），再按注册顺序 `Init` + `Start` 其他服务（规则引擎、Web 服务……）。服务初始化或启动失败只记录错误。
- `Runtime.Stop`：收到 SIGINT/SIGTERM 后先停止插件管理器（分发器尽量写完队列），再逆序停止其他服务，最后关闭 NATS 连接和内嵌服务器。

## 3. 运维接口（8080）

实现在 `internal/core/gateway_http.go`：

| 路径 | 说明 |
|---|---|
| `/health` | 汇总各组件的真实状态：NATS、插件实例、规则引擎、MQTT、本地暂存等；有适配器未运行或连不上数据源、或配置了缓冲的连接器退回直连模式时为 degraded（HTTP 200），unhealthy 时返回 503 |
| `/metrics` | JSON 指标；`?format=text` 输出 Prometheus 文本格式 |
| `/info` | 网关名称、版本、端口 |
| `/storage` | 本地暂存和缓冲连接器的状态 |

插件的健康状态和指标按配置的实例统计（`PluginMgr.InstanceStatuses()`）。

## 4. 配置

单个 `config.yaml`，顶层配置段：

| 配置段 | 内容 |
|---|---|
| `gateway` | `name`、`log_level`、`http_port`、`nats_url`、`plugins_dir`、`hot_reload`、`pipeline`（批量大小、刷新间隔、队列长度）、`mqtt`（内嵌 MQTT）、`commands`（NATS 写入命令，默认关闭） |
| `storage` | 本地暂存（断网续传）、汇总层、积压告警、查询限制，见 [本地暂存](design_local_storage.md) |
| `rule_engine` | 规则引擎，见 [规则引擎](rule_engine.md#6-配置) |
| `southbound` | 适配器实例 |
| `northbound` | 连接器实例 |
| `web_ui` | Web 服务端口、CORS 白名单、认证（JWT、登录锁定） |
| `database` | Web 服务的用户、会话、告警数据库（SQLite 路径） |

`web_ui.auth` 中没写的项使用默认值：

| 配置项 | 默认值 | 说明 |
|---|---|---|
| `token_duration` | 24h | 登录令牌有效期 |
| `refresh_duration` | 168h | |
| `max_login_attempts` | 5 | 连续失败达到次数后锁定该用户名；写 `0` 表示不限制 |
| `lockout_duration` | 15m | 锁定时长 |
| `password_min_length` | 6 | 修改密码和新建用户时的最小长度；写 `0` 表示不限制 |

环境变量：`IOT_GATEWAY_DATA_DIR`（数据目录，默认 `./data`）、`IOT_GATEWAY_ADMIN_PASSWORD`（首个管理员的初始密码）、`IOT_GATEWAY_ENABLE_OPTIMIZED_AGGREGATE`（分片聚合实现）。viper 的 `AutomaticEnv` 只能覆盖顶层配置项，嵌套配置（如 `gateway.nats_url`）请在配置文件中修改。

## 5. 目录

```
internal/core/
    runtime.go        // NewRuntime、Start/Stop、NATS 启动与连接、指标汇总
    gateway_http.go   // 8080 运维接口
    webservice.go     // Web 服务的 Service 封装
    mqtt.go           // 内嵌 MQTT 配置与端口预检
    bus/              // 发布辅助（对象池复用缓冲区）
```

## 6. 注意事项

- 32 位 ARM 上被 `sync/atomic` 访问的 64 位字段要对齐，见 [ARM 部署](arm_deployment.md#4-32-位-arm-的原子操作对齐)。
- 协程里读取 stop 通道时先捕获到局部变量，`Stop` 必须可以重复调用。

## 适配器连接状态

`/health` 的 `plugins` 组件在适配器连不上数据源时为 degraded，消息中列出实例名（详情见日志）。适配器实现 `southbound.ConnectionChecker` 后参与统计：

| 适配器 | 视为连接异常 |
|---|---|
| `opcua` | 连接或读取失败，直到重新建立采集。个别节点错误不算 |
| `modbus` | 连接失败或断开，或有从站被判定离线（连续无响应）。异常码不算 |
| `mqtt_sub` | 与 broker 的连接断开，或重连后订阅失败 |
| `http` | 最近一次请求失败或返回非 2xx。解析错误不算 |
| 外部 sidecar | 与 sidecar 进程的连接断开（不代表 sidecar 与设备的连接） |

长时间没有数据不算异常。监控探针如果只看 HTTP 状态码，degraded 仍是 200，需要读取响应中的 `status`。
