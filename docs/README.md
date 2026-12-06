# 文档

## 入门

- [快速入门](quick_start.md)：启动网关和管理界面、写第一条规则、接入设备
- 项目概况、部署（编译、管理界面、Docker）见根目录的 [README](../README.md)

## 规则引擎

- [规则引擎](rule_engine.md)：条件、动作管道（告警、转换、过滤、聚合、转发、写入设备）、校验、配置
- [规则示例](rule_examples.md)：常见场景的规则写法
- [聚合函数](aggregation_functions.md)：26 种聚合函数和窗口配置
- [复合数据类型](complex_data_types.md)：GPS、向量、颜色、数组、矩阵、时间序列
- [告警与通知](alerts.md)：告警的产生、合并、自动解决、通知渠道
- 仓库 `rules/` 目录下的示例规则：[rules/README.md](../rules/README.md)

## 采集与输出

- [Modbus 适配器](modbus_adapter.md)：TCP/RTU、多从站、按位、字符串、采集周期、故障隔离、写入、本地模拟器
- [OPC UA 适配器](opcua_adapter.md)：订阅/轮询、安全模式、时间戳与限制
- [插件管理器](plugin_manager.md)：实例、内置适配器和连接器、数据管道、在线修改配置
- [扩展网关（外部模块）](extending.md)：`pkg/` 公开包、`gateway.Main` 入口、追加适配器、服务和 Web 接口、兼容性约定
- [NATS 消息总线](nats_architecture.md)：主题、连接器订阅、内嵌 MQTT
- [工业网关部署与验收](industrial_deployment.md)：生产安装、签名升级、备份、下行命令与现场测试
- [本地暂存](design_local_storage.md)：断网续传、近期数据查询、汇总层
- [ISP 协议](isp_architecture.md)：外部插件（sidecar 进程）
- [摄像头按需推流](video.md)：MediaMTX 安装、配置、接口、云端要求
- [安装统计](telemetry.md)：内置的硬件和部署概况上报，字段清单

## 运行与部署

- [核心运行时](core_runtime.md)：启动流程、生命周期、运维接口、配置段
- [热加载](HOT_RELOAD_CONFIGURATION.md)：规则文件和配置文件的监控
- [ARM 部署](arm_deployment.md)：交叉编译、设备部署、资源调优、32 位原子操作对齐

## 历史记录

- [项目评审（2026-11）](project_review_2026-11.md)、[修复报告（2026-11）](fix_report_2026-11.md)：记录当时的代码状态和修改，当前行为以上面的文档为准

## 维护

- 文档中的 ```json 规则/动作/条件示例由 `go test ./internal/rules/actions/ -run TestDocJSONExamplesAreValid` 用规则引擎的校验检查；说明性的片段（带注释或省略号）请用 ```jsonc。
- 修改了配置项、接口或行为时，同步更新对应文档和 `CLAUDE.md`。
