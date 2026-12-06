# 摄像头按需推流

> **迁移预告**：从 v3.0 起，摄像头按需推流将不再包含在开源版中，改为随商业版提供。v2.x 已发布的版本和源码仍按 AGPL-3.0 提供，不受影响。需要继续使用视频功能的 v2.x 使用者可以留在 v2.x；商业授权咨询见 [LICENSING.md](../LICENSING.md)。

网关可以在需要时把现场摄像头的画面推到云端，只做实时观看，不录像、不转码。

```
摄像头 --RTSP--> MediaMTX（网关启动的子进程） --RTMPS--> 云端 MediaMTX --> 浏览器
                     ^ 网关经本机接口开始/停止
```

网关本身不处理音视频数据。默认不启用；MediaMTX 缺失或异常只影响视频功能（`/health` 的 `video` 组件为 `degraded`），数据采集不受影响。

可以经本网关的 Web 接口手动开始和停止，也可以由云平台下发指令（见"云端指令"）。

## 安装 MediaMTX

从 [MediaMTX 发布页](https://github.com/bluenviron/mediamtx/releases)下载对应架构的包（RK3588 等 64 位 ARM 用 `linux_arm64`），校验 `checksums.sha256` 后把 `mediamtx` 放到 `/usr/local/bin`。不需要配置开机自启，也不要单独运行。本功能按 v1.22.1 开发和测试（macOS arm64），**尚未在 Linux ARM 设备上实测**。Docker 镜像不包含 MediaMTX。

## 配置

```yaml
video:
  enabled: true
  mediamtx_path: /usr/local/bin/mediamtx   # 默认在 PATH 中查找 mediamtx
  api_address: 127.0.0.1:9997              # MediaMTX 管理接口，只允许回环地址
  # work_dir: ./data/video                 # 生成的 MediaMTX 配置，默认 <数据目录>/video
  max_streams: 2                           # 同时推流路数上限
  default_duration: 5m                     # 单次观看默认时长
  max_duration: 30m                        # 单次观看时长上限
  target:
    url: rtmps://cloud.example.com:1936/acme/gw01   # 摄像头名接在后面
    username: edge
    password: "CHANGE_ME"
    fingerprint: ""                        # 自签证书时填服务器证书的 SHA256 指纹
  cameras:
    - name: door                           # 字母、数字、_、-
      source: rtsp://admin:CHANGE_ME@192.168.1.64:554/Streaming/Channels/102
```

时长要带单位（`5m`、`90s`）。修改后需要重启网关。

- **摄像头**：建议用子码流，编码设为 H.264，只测过无音频的 H.264。地址里口令的特殊字符要按 URL 编码（如 `@` 写成 `%40`）。
- **推流目标**只能是 `rtmps://`。MediaMTX 的 RTSPS 转发在摄像头 RTP 包较大时会失败（`short buffer`），因此不支持。目标固定在配置中，接口调用方不能改。
- **证书指纹**取服务器证书（不是 CA）：

  ```bash
  openssl s_client -connect cloud.example.com:1936 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
  ```

  服务器更换证书后需要同步修改。不填时按系统根证书校验。
- **推流口令**：云端 MediaMTX 对账号口令的字符有限制（例如不能含空格），建议用字母和数字。

## 云端指令

配置 `video.control` 后，网关连接云平台接收观看指令并上报摄像头状态。IoT_Cloud 在创建网关时会给出完整的配置段。

```yaml
video:
  control:
    broker: ssl://cloud.example.com:8883   # 只有回环地址允许 tcp://
    client_id: acme-gw01-video             # 不能与 MQTT 连接器相同
    username: acme/gw01
    password: "CHANGE_ME"
    topic_prefix: v1/acme/gw01
    tls:
      ca_cert: ./certs/cloud-ca.pem
```

- 订阅 `<前缀>/cmd/video`（QoS 0，忽略保留消息），每 30 秒及每条指令后向 `<前缀>/status/video` 上报摄像头名称、是否推流和错误，不含地址。
- 指令只能让**已配置的摄像头**向 **`target.url`** 推流，时长超过 `max_duration` 时按上限处理；不能停止或修改其他任何东西。
- 指令可以带本次推流的临时账号和云端证书指纹；`target.fingerprint` 有配置时以本地为准。
- 能控制云平台的人可以让现场摄像头开始推流。不需要远程观看时不要配置 `control`。

## 接口

| 方法和路径（前缀 `/api/v1`） | 角色 | 说明 |
|---|---|---|
| `GET /video/cameras` | 登录用户 | 摄像头列表和状态 |
| `POST /video/cameras/{name}/start` | operator | 开始推流，请求体可选 `{"duration_seconds": 120}`；已在推流时重新计时 |
| `POST /video/cameras/{name}/stop` | operator | 停止推流 |

状态字段：`active`、`expires_at`、`source_ready`（摄像头已连接，**不代表云端已收到**）、`error`（最近的错误，如指纹不符、云端连不上）。开始接口返回成功只表示已开始尝试，之后查一次状态确认没有 `error`。开始和停止都记审计日志 `audit=video_stream`。

## 云端要求

云端需要一个开启 RTMPS 的 MediaMTX，允许推流账号向 `<前缀>/<摄像头名>` 发布：

```yaml
rtmp: true
rtmpEncryption: "strict"
rtmpServerCert: server.pem
rtmpServerKey: server.key
```

## 运行与排查

- MediaMTX 只监听 `api_address`，其他服务全部关闭；管理接口口令每次启动随机生成。
- 摄像头和推流账号经接口下发，不写入生成的配置文件。
- MediaMTX 会在日志里记录完整的转发地址，网关转写日志时去除账号口令。
- 异常退出后自动重启（间隔 1 秒到 1 分钟），进行中的推流自动恢复；云端连不上时约每 5 秒重试，直到观看时长到期。
- `api_address` 端口被占用时组件无法就绪。Linux 上网关被强制结束时 MediaMTX 随之结束；其他系统可能残留，需要手动结束。

## 测试

```bash
go test ./internal/video/
# 真实链路（需要 ffmpeg 生成测试画面）
MEDIAMTX_BIN=/path/to/mediamtx go test -run 'TestRealMediaMTX|TestRuntimeWithVideo' ./internal/video/ ./internal/core/
```
