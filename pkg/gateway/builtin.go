package gateway

// 导入所有内置适配器和连接器以触发注册。
// 任何导入 pkg/gateway 的程序（包括外部模块）都会带上它们。
import (
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/console"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/influxdb"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/jetstream"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/mqtt"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/redis"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/websocket"

	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/http"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/modbus"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/mqtt_sub"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/opcua"
)
