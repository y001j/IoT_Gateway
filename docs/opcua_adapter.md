# OPC UA 适配器

适配器类型 `opcua`：连接一台 OPC UA 服务器，订阅或轮询节点值。**目前只读，不支持写入设备。** 一个实例对应一台服务器。

## 配置

```yaml
southbound:
  adapters:
    - name: line1_plc
      type: opcua
      enabled: true
      config:
        endpoint: "opc.tcp://192.168.1.20:4840"
        mode: subscribe            # subscribe（默认）| poll
        interval: "1s"             # 订阅的发布/采样间隔，或轮询周期
        timeout: "5s"
        # security_policy: Basic256Sha256   # 默认 None
        # security_mode: SignAndEncrypt     # None（默认）| Sign | SignAndEncrypt
        # cert_file: ./certs/gateway.pem    # 安全模式必填
        # key_file: ./certs/gateway.key     # RSA 私钥
        # username: "gateway"               # 不填为匿名登录
        # password: "请修改"
        # timestamp: source                 # source | server | gateway
        device_id: line1
        nodes:
          - {node_id: "ns=2;s=Line1.Temperature", key: temperature, tags: {unit: "C"}}
          - {node_id: "ns=2;i=1001", key: running, device_id: pump_1}
```

`node_id` 需要从服务器上查得（可用 UaExpert 等客户端浏览地址空间）。网关不提供节点浏览功能。

## 采集方式

| 方式 | 行为 |
|---|---|
| `subscribe` | 连接后上报一次当前值，之后只在值变化时上报。长时间不变的点在设备页面可能显示为数据过期 |
| `poll` | 每个周期读取全部节点，值不变也上报 |

## 时间戳

| `timestamp` | 含义 |
|---|---|
| `source` | 设备给出的时间（缺失时用服务器时间）。**订阅模式默认** |
| `server` | OPC UA 服务器时间 |
| `gateway` | 网关收到数据的时间。**轮询模式默认** |

`source` 时间表示值上次变化的时刻：静态值的时间可能很旧，轮询时会反复得到同一时间。时间缺失、早于 2000 年或超前网关 24 小时以上时用网关时间。

## 数据类型与质量

- 支持布尔、整数、浮点、字符串、DateTime（转为 RFC 3339 字符串）、LocalizedText。**数组和结构体不支持**，NaN 和无穷大被丢弃。
- 质量码 `quality`：0 良好，1 不确定，2 错误；非良好时标签 `opcua_status` 带原始状态码。
- 节点给不出可用的值时（状态错误且没有值，或值无法转换），**沿用最近一次的值**补发一个异常数据点：`quality` 非 0，标签 `stale_value=true`，时间为网关时间。订阅模式在状态变化时发一次，轮询模式每个周期发。从未取到过值的节点不产生数据点。
- 规则默认不区分质量，沿用的旧值同样会参与匹配和聚合。需要排除时在条件中使用表达式 `quality == 0`。
- 连接器在质量非 0 时输出 `quality`：MQTT、Redis（JSON 与哈希；哈希总是写入）、InfluxDB（字段）、WebSocket。Redis 字符串模式只有值，无法体现质量。

## 连接与安全

- 服务器不可达或断线时按 1–30 秒退避重连。订阅模式每 5 秒探测一次连接。
- 账号或密码被拒绝时每 5 分钟重试一次，避免账号被锁定。修改配置会重启实例，立即生效。
- 始终使用配置的 `endpoint` 地址，忽略服务器返回的端点主机名。
- 启用安全模式时需要在服务器上信任网关证书。证书的 URI（Subject Alternative Name）应与客户端应用 URI 一致，有些服务器会据此拒绝连接。
- **网关不校验服务器证书是否可信**（所用库未实现），加密可以防窃听，但不能防中间人冒充服务器。应部署在受控网络中。
- `security_mode: None` 时通信是明文的；使用用户名认证建议同时启用加密。
- 不支持 X.509 用户身份认证。
