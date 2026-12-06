package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/rs/zerolog/log"

	"github.com/y001j/IoT_Gateway/internal/core"
	"github.com/y001j/IoT_Gateway/internal/simulator"

	// 导入所有内置连接器以触发注册
	_ "github.com/y001j/IoT_Gateway/internal/northbound/console"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/influxdb"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/jetstream"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/mqtt"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/redis"
	_ "github.com/y001j/IoT_Gateway/internal/northbound/websocket"

	// 导入所有内置适配器以触发注册
	_ "github.com/y001j/IoT_Gateway/internal/southbound/http"
	_ "github.com/y001j/IoT_Gateway/internal/southbound/modbus"
	_ "github.com/y001j/IoT_Gateway/internal/southbound/mqtt_sub"
	_ "github.com/y001j/IoT_Gateway/internal/southbound/opcua"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == simulator.ChildFlag {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := simulator.RunChild(ctx, os.Args[2], os.Args[3], os.Stdin, os.Stdout)
		stop()
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cfgFile := flag.String("config", "config.yaml", "Path to config file")
	version := flag.Bool("version", false, "Print the deployed gateway version")
	showTelemetry := flag.Bool("telemetry-show", false, "Print what installation statistics would be reported, then exit")
	flag.Parse()
	if *showTelemetry {
		if err := core.PrintTelemetry(os.Stdout, *cfgFile); err != nil {
			log.Fatal().Err(err).Msg("telemetry")
		}
		return
	}
	if *version {
		fmt.Println(core.BuildVersion)
		return
	}

	rt, err := core.NewRuntime(*cfgFile)
	if err != nil {
		log.Fatal().Err(err).Msg("init runtime")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		rt.Stop(context.Background())
		log.Fatal().Err(err).Msg("start runtime")
	}
	if err := core.NotifySupervisor(ctx, rt.PluginMgr.PipelineAlive); err != nil {
		rt.Stop(context.Background())
		log.Fatal().Err(err).Msg("start supervisor notification")
	}
	<-ctx.Done()
	rt.Stop(context.Background())
}
