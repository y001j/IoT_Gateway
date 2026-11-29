# 热加载

网关有两处文件监控，可以分别开关。不支持文件变更通知（inotify 被关闭、某些容器或嵌入式系统）时把它们关掉，避免启动时报错；`config_no_hotreload.yaml` 是两者都关闭的示例配置。

## 1. 规则文件（会重新加载）

```yaml
rule_engine:
  hot_reload:
    enabled: true             # 监控 rules_dir（包括子目录）
    debounce_delay: "100ms"   # 同一文件的多次变更合并处理
    resync_interval: "30s"    # 定期按修改时间和大小核对规则文件，补上丢失的事件；"0" 关闭
    graceful_fallback: true   # 监控器启动失败时记录警告并继续运行（false 时规则引擎启动失败）
```

配置示例中出现的 `retry_interval`、`max_retries` 是保留项，目前没有重试逻辑，不生效。监控器启动失败（`graceful_fallback: true`）后规则文件的变更不会自动生效，需要重启网关，或通过 Web 界面修改规则。

- 新增、修改、删除规则文件后自动生效；删除文件会移除该文件定义的所有规则。
- 修改后的规则同样要通过校验，校验失败的规则被跳过，日志中有"规则验证失败，已跳过"。
- 监控运行中出错或丢失事件时，`resync_interval` 的定期核对会补上。
- 通过 Web 界面或 `/api/v1/rules` 修改规则时直接生效，不依赖文件监控。

## 2. 网关配置文件（只提示，不重新加载）

```yaml
gateway:
  hot_reload:
    enabled: true             # false 时不监控 config.yaml
```

修改 `config.yaml` 后网关只记录一条警告"配置文件已修改：需要重启网关才会生效"，**不会**重新加载。

- 适配器和连接器的配置可以在 Web 插件页面修改：校验后写回 `config.yaml` 并重启该实例，不需要重启网关。
- 其他配置（端口、NATS、规则引擎参数、本地暂存等）需要重启网关。

## 3. 常见问题

| 日志 / 现象 | 原因与处理 |
|---|---|
| `operation not permitted` | 系统不支持文件监控或权限不足：保持 `graceful_fallback: true`，或关闭 `enabled` |
| `too many open files` / `no space left on device` | 文件描述符或 inotify 监控数达到上限：调大系统限制（`fs.inotify.max_user_watches`），或关闭热加载 |
| 修改规则文件后没有生效 | 看日志是否有校验失败；在编辑器"原子保存"（先写临时文件再改名）时事件可能丢失，等待 `resync_interval` 或重新保存 |
