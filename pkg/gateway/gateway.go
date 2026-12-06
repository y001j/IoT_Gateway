// Package gateway 是网关程序的入口，供外部模块（例如商业版）在开源核心之上构建自己的可执行文件：
//
//	func main() {
//		gateway.Main(gateway.Options{
//			Version: "1.0.0",
//			OnRuntime: func(rt *gateway.Runtime) error {
//				rt.RegisterService(myService{})
//				return nil
//			},
//		})
//	}
//
// 适配器和连接器通过 pkg/southbound、pkg/northbound 的 Register 注册（在自己的 init 里）；
// 内置的适配器和连接器已随本包带入。
package gateway

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/y001j/IoT_Gateway/v3/internal/core"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
	"github.com/y001j/IoT_Gateway/v3/internal/web/api"
)

type (
	// Runtime 网关运行时。OnRuntime 中可以用 RegisterService 追加服务，用 Bus 访问消息总线
	Runtime = core.Runtime
	// Service 运行时管理的服务，按注册顺序初始化和启动
	Service = core.Service
	// RouteDeps 传给 ExtraRoutes 的依赖
	RouteDeps = api.RouteDeps
)

// Options 对网关的定制，零值即开源版的默认行为
type Options struct {
	// Version 覆盖 -version 和各接口显示的版本号；为空时使用构建时注入的版本
	Version string
	// OnRuntime 在运行时创建之后、启动之前调用，用于注册额外的服务。返回错误则不启动
	OnRuntime func(rt *Runtime) error
	// ExtraRoutes 追加 Web 接口，挂在 /api/v1/ext 下，已要求登录；web_ui 未启用时不生效
	ExtraRoutes func(router gin.IRouter, deps RouteDeps)
	// TelemetryEnabled 由外部发行版决定是否启用安装统计，参数是已读取的配置。
	// 为 nil 时始终启用。开源版（cmd/gateway）不设置它，安装统计无法关闭
	TelemetryEnabled func(v *viper.Viper) bool
	// Args 命令行参数（不含程序名），默认 os.Args[1:]
	Args []string
	// Stdout 默认 os.Stdout
	Stdout io.Writer
}

// Main 解析命令行并运行网关，直到收到退出信号。出错时记录日志并以非零状态退出
func Main(opts Options) {
	args := opts.Args
	if args == nil {
		args = os.Args[1:]
	}
	if err := run(args, opts); err != nil {
		log.Fatal().Err(err).Msg("gateway")
	}
}

func run(args []string, opts Options) error {
	out := opts.Stdout
	if out == nil {
		out = os.Stdout
	}
	if opts.Version != "" {
		core.BuildVersion = opts.Version
	}

	// 供适配器模拟器使用的子进程模式
	if len(args) == 3 && args[0] == simulator.ChildFlag {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return simulator.RunChild(ctx, args[1], args[2], os.Stdin, out)
	}

	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	cfgFile := fs.String("config", "config.yaml", "Path to config file")
	version := fs.Bool("version", false, "Print the deployed gateway version")
	showTelemetry := fs.Bool("telemetry-show", false, "Print what installation statistics would be reported, then exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showTelemetry {
		return core.PrintTelemetry(out, *cfgFile)
	}
	if *version {
		_, err := fmt.Fprintln(out, core.BuildVersion)
		return err
	}

	rt, err := core.NewRuntimeWithOptions(*cfgFile, core.RuntimeOptions{ExtraRoutes: opts.ExtraRoutes, TelemetryEnabled: opts.TelemetryEnabled})
	if err != nil {
		return fmt.Errorf("init runtime: %w", err)
	}
	if opts.OnRuntime != nil {
		if err := opts.OnRuntime(rt); err != nil {
			rt.Stop(context.Background())
			return fmt.Errorf("on runtime: %w", err)
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		rt.Stop(context.Background())
		return fmt.Errorf("start runtime: %w", err)
	}
	if err := core.NotifySupervisor(ctx, rt.PluginMgr.PipelineAlive); err != nil {
		rt.Stop(context.Background())
		return fmt.Errorf("start supervisor notification: %w", err)
	}
	<-ctx.Done()
	rt.Stop(context.Background())
	return nil
}
