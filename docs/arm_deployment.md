# ARM Linux 部署

网关是纯 Go 程序（SQLite 使用纯 Go 实现 `modernc.org/sqlite`），用 `CGO_ENABLED=0` 交叉编译即可得到静态链接的二进制，不需要 ARM 交叉编译工具链。

## 下载发布版本

不想自己编译时，从 [Releases](https://github.com/y001j/IoT_Gateway/releases) 下载，用同时提供的校验文件核对：

| 文件 | 内容 |
|---|---|
| `iot-gateway-linux-arm64` 等 | 单个网关可执行文件（不含前端和配置），用 `checksums.txt` 校验 |
| `maien-gateway-<版本>-linux-arm64.tar.gz` | 网关、构建好的 Web 前端、工业配置模板，用同名 `.sha256` 校验 |

发布版本只提供 64 位 ARM；32 位 ARM 需自行编译。

## 1. 编译

一键脚本（Linux/macOS 用 `build-arm.sh`，Windows 用 `build-arm.bat`）：

```bash
./build-arm.sh
```

输出到 `bin/arm/`：`gateway-arm64`（64 位，树莓派 3/4/5 的 64 位系统）、`gateway-armv7`（32 位 ARMv7）、`gateway-armv6`（树莓派 Zero/1）。`build-arm.sh` 还会构建前端，并生成一个带启动脚本和 systemd 服务文件的部署包 `iot-gateway-arm-<时间>/`。

手动编译：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-w -s" -o bin/arm/gateway-arm64 ./cmd/gateway
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-w -s" -o bin/arm/gateway-armv7 ./cmd/gateway
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -ldflags="-w -s" -o bin/arm/gateway-armv6 ./cmd/gateway
```

`cmd/tools/benchmark` 和 `cmd/tools/modbus-sim` 也可以同样交叉编译，在设备上测试吞吐量或模拟 Modbus 设备。

## 2. 部署

设备上需要的文件：

```
/opt/iot-gateway/
    gateway-arm64        # 二进制
    config.yaml
    rules/               # 规则目录（rule_engine.rules_dir）
    data/                # 运行时生成：JetStream 数据、SQLite 数据库、JWT 密钥、初始管理员密码
```

```bash
cd /opt/iot-gateway
IOT_GATEWAY_ADMIN_PASSWORD='请设置强密码' ./gateway-arm64 -config config.yaml
```

没有设置 `IOT_GATEWAY_ADMIN_PASSWORD` 时，首次启动会随机生成管理员 `admin` 的密码并写入 `data/initial_admin_password`。

systemd 服务示例：

```ini
[Unit]
Description=IoT Gateway
After=network.target

[Service]
WorkingDirectory=/opt/iot-gateway
ExecStart=/opt/iot-gateway/gateway-arm64 -config config.yaml
Restart=always
RestartSec=5
# 首次启动的管理员密码（启动后可删除）
Environment=IOT_GATEWAY_ADMIN_PASSWORD=请设置强密码

[Install]
WantedBy=multi-user.target
```

**管理界面**：网关只提供 API（8081），前端的 `web/frontend/dist` 需要由 Nginx 等托管，见 [README 的部署说明](../README.md#部署管理界面)。也可以在电脑上运行前端，代理到设备的 8081 端口：`VITE_WEB_API_URL=http://<设备IP>:8081 npm run dev`。

## 3. 资源受限设备的配置

```yaml
gateway:
  log_level: "warn"
  pipeline:
    channel_size: 2000       # 默认 10000
    sink_queue_size: 64      # 默认 256

rule_engine:
  worker_pool:
    max_workers: 2           # 默认 16
    queue_size: 1000         # 默认 5000
  matched_events: sampled    # 规则命中事件抽样，减少开销

storage:
  max_disk: "1GB"            # 本地暂存默认开启，按设备存储容量设置
```

- 内存很紧张时可以关闭 Web 服务（`web_ui.enabled: false`），通过 8080 的 `/health`、`/metrics` 监控。
- 本地暂存**默认开启**，采集数据会持续写入闪存（原始数据默认最多 2 GB / 24 小时）。不需要断网续传和历史查询时设 `storage.enabled: false`；保留时 `storage.sync_interval` 不要设得太短（默认 10s），以延长 SD 卡寿命。
- 不支持文件监控的系统关闭热加载，见 [热加载](HOT_RELOAD_CONFIGURATION.md)。

在设备上测吞吐量：

```bash
./benchmark-armv7 -duration 20s -rules 10 [-storage] [-rate N]
```

## 4. 32 位 ARM 的原子操作对齐

32 位 ARM 上，被 `sync/atomic` 访问的 64 位整数必须 8 字节对齐，否则运行时 panic：

- 优先使用 `atomic.Int64` / `atomic.Uint64` 类型（自动对齐）。
- 使用 `int64` 字段时必须放在结构体开头；包含它的结构体嵌在别的结构体里时，也要放在开头。

检查方法：

```bash
go run ./scripts/verify_alignment.go          # 只检查顶层字段
GOARCH=arm GOARM=7 go test -c ./internal/xxx  # 生成测试二进制，在 ARMv7 设备或 qemu-arm 上运行
```

CI 的 "ARMv7 Tests (QEMU)" 任务会在 QEMU 中运行全部测试。

## 5. 故障排除

| 现象 | 处理 |
|---|---|
| 二进制无法执行（`exec format error`） | 架构不对：`uname -m` 为 `aarch64` 用 arm64，`armv7l` 用 armv7，`armv6l` 用 armv6 |
| 4222/8080/8081 端口占用 | `ss -tlnp` 查看占用进程；4222 被占用时网关会改用 14222 |
| 启动后内存持续增长 | 检查连接器是否积压（`/metrics` 中的分发队列）和规则的聚合窗口大小 |
| 日志 | systemd：`journalctl -u iot-gateway -f` |
