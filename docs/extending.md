# 扩展网关（外部模块）

外部模块（例如商业版）可以在开源核心之上构建自己的可执行文件，只依赖 `pkg/` 下的公开包。`internal/` 下的包不能被其他模块导入。

## 从 v2 升级到 v3（模块路径变更）

Go 要求主版本 ≥ 2 的模块路径带版本后缀，所以 v3.0 起模块路径是 `github.com/y001j/IoT_Gateway/v3`，导入写 `github.com/y001j/IoT_Gateway/v3/pkg/gateway`。v2.x 的路径（无后缀）和已发布的版本不变。

- 依赖本模块的外部代码：把导入路径全部加上 `/v3`，`go get github.com/y001j/IoT_Gateway/v3@v3.0.0`。
- 用 `-ldflags -X` 注入版本、安装统计地址的构建脚本：变量路径同样改为 `github.com/y001j/IoT_Gateway/v3/internal/...`（路径写错时 `-X` 不报错，只是不生效）。
- v3.0 起摄像头按需推流不再包含在开源版中，见 [video.md](video.md)。

## 公开的包

| 包 | 用途 |
|---|---|
| `pkg/model` | 数据点 `Point`、复合类型、总线主题函数（`DataSubject` 等） |
| `pkg/southbound` | 适配器接口 `Adapter`、`BaseAdapter`、`Writer`，`Register` 注册新类型 |
| `pkg/northbound` | 连接器接口 `Sink`、`BatchWriter`、`HealthChecker`，`Register` 注册新类型 |
| `pkg/gateway` | 程序入口 `Main` / `Options`；导入它即带入全部内置适配器和连接器 |

## 最小示例

```go
package main

import (
	"github.com/gin-gonic/gin"

	"github.com/y001j/IoT_Gateway/v3/pkg/gateway"
	_ "example.com/pro/adapters" // 在自己的 init 里调用 southbound.Register
)

func main() {
	gateway.Main(gateway.Options{
		Version: "1.0.0",
		// 运行时创建之后、启动之前：注册额外的服务（rt.Bus 是消息总线连接）
		OnRuntime: func(rt *gateway.Runtime) error {
			rt.RegisterService(myService{})
			return nil
		},
		// 追加 Web 接口，挂在 /api/v1/ext 下，已要求登录
		ExtraRoutes: func(router gin.IRouter, deps gateway.RouteDeps) {
			router.GET("/pro/status", statusHandler)
			router.POST("/pro/reset", deps.RequireRole("admin"), resetHandler)
		},
	})
}
```

- 命令行参数、配置文件和运行方式与开源版一致（`-config`、`-version`、`-telemetry-show`）。
- `rt.RegisterHealthCheck(name, fn)`：给 `/health` 增加附加组件，异常只让整体降级（degraded）。
- 断网续传、规则引擎等行为由开源核心提供。
- **安装统计**：开源版（`cmd/gateway`）没有关闭它的配置项。外部发行版（例如商业版）可以设置 `Options.TelemetryEnabled` 来决定是否启用；它是 Go 层面的选项，不在配置文件里，所以官方开源构建的使用者无法关闭。该选项只应由获得商业授权的发行版使用。
- 版本号也可以在构建时用 `-ldflags "-X github.com/y001j/IoT_Gateway/v3/internal/core.BuildVersion=…"` 注入。

## 目前不能扩展的部分

- **规则动作**：动作接口的签名用到 `internal/rules` 的类型，外部模块无法实现。需要在规则触发后执行自定义逻辑时，可以用 `OnRuntime` 注册一个订阅 `iot.alerts.>`、`iot.rules.>` 的服务。
- **Web 前端页面**：只能追加后端接口；前端需要单独构建和托管。

## 兼容性约定

`pkg/` 下的导出符号是对外接口：

- 小版本和补丁版本不做破坏性修改（不删除或改签名，不改变已有行为的语义）。
- 破坏性修改只在大版本进行，并在发布说明中列出。
- 新增能力优先用新的导出符号，不改动旧的。

`internal/` 下的代码可以随时改动，外部模块不得依赖。

## 许可证

本项目按 AGPL-3.0 或商业授权提供（见 [LICENSING.md](../LICENSING.md)）。基于它构建并分发的程序是否需要开源，取决于所选的许可方式；需要闭源分发请先取得商业授权。
