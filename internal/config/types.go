package config

import (
	"encoding/json"
	"fmt"
	"time"
)

// Common configuration types for adapters and sinks

// Duration is a custom duration type that can unmarshal from string
type Duration time.Duration

// UnmarshalJSON implements json.Unmarshaler interface for Duration
func (d *Duration) UnmarshalJSON(data []byte) error {
	var v interface{}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}

	switch value := v.(type) {
	case float64:
		*d = Duration(time.Duration(value) * time.Millisecond)
	case string:
		duration, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("parse duration: %w", err)
		}
		*d = Duration(duration)
	default:
		return fmt.Errorf("invalid duration type: %T", v)
	}
	return nil
}

// MarshalJSON implements json.Marshaler interface for Duration
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalYAML implements yaml.Unmarshaler interface for Duration
func (d *Duration) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var v interface{}
	if err := unmarshal(&v); err != nil {
		return err
	}

	switch value := v.(type) {
	case int:
		*d = Duration(time.Duration(value) * time.Millisecond)
	case float64:
		*d = Duration(time.Duration(value) * time.Millisecond)
	case string:
		duration, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("parse duration: %w", err)
		}
		*d = Duration(duration)
	default:
		return fmt.Errorf("invalid duration type: %T", v)
	}
	return nil
}

// MarshalYAML implements yaml.Marshaler interface for Duration
func (d Duration) MarshalYAML() (interface{}, error) {
	return time.Duration(d).String(), nil
}

// Duration returns the time.Duration value
func (d Duration) Duration() time.Duration {
	return time.Duration(d)
}

// BaseConfig represents common configuration for all adapters and sinks
type BaseConfig struct {
	Name        string            `json:"name" yaml:"name" validate:"required"`
	Type        string            `json:"type" yaml:"type" validate:"required"`
	Enabled     bool              `json:"enabled" yaml:"enabled"`
	Description string            `json:"description,omitempty" yaml:"description,omitempty"`
	Tags        map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
}

// AdapterConfig represents configuration for southbound adapters
type AdapterConfig struct {
	BaseConfig `json:",inline" yaml:",inline"`
	Interval   Duration `json:"interval,omitempty" yaml:"interval,omitempty"`
	Timeout    Duration `json:"timeout,omitempty" yaml:"timeout,omitempty"`
}

// SinkConfig represents configuration for northbound sinks
type SinkConfig struct {
	BaseConfig   `json:",inline" yaml:",inline"`
	BatchSize    int      `json:"batch_size,omitempty" yaml:"batch_size,omitempty" validate:"min=1,max=10000"`
	BufferSize   int      `json:"buffer_size,omitempty" yaml:"buffer_size,omitempty" validate:"min=1,max=100000"`
	FlushTimeout Duration `json:"flush_timeout,omitempty" yaml:"flush_timeout,omitempty"`
}

// ModbusConfig represents Modbus adapter configuration
type ModbusConfig struct {
	AdapterConfig `json:",inline" yaml:",inline"`
	// TCP 模式参数
	Host string `json:"host" yaml:"host"`
	Port int    `json:"port" yaml:"port" validate:"port"`
	// RTU 模式参数
	SerialPort string `json:"serial_port,omitempty" yaml:"serial_port,omitempty"`
	BaudRate   int    `json:"baud_rate,omitempty" yaml:"baud_rate,omitempty"`
	DataBits   int    `json:"data_bits,omitempty" yaml:"data_bits,omitempty"`
	Parity     string `json:"parity,omitempty" yaml:"parity,omitempty" validate:"oneof=N E O"`
	StopBits   int    `json:"stop_bits,omitempty" yaml:"stop_bits,omitempty"`

	SlaveID   byte             `json:"slave_id" yaml:"slave_id" validate:"max=247"`
	Protocol  string           `json:"protocol,omitempty" yaml:"protocol,omitempty" validate:"oneof=tcp rtu"`
	Registers []ModbusRegister `json:"registers,omitempty" yaml:"registers,omitempty"` // 属于 slave_id 的寄存器（单从站写法）
	// 多从站：同一条 RS-485 总线或同一个 Modbus TCP 网关后面的多台设备共用一个连接，轮流采集。
	// 可以和顶层 registers 同时使用，两者至少配置一个寄存器
	Slaves []ModbusSlave `json:"slaves,omitempty" yaml:"slaves,omitempty"`

	// 默认字节序（寄存器未单独配置时使用）：ABCD(大端，默认) / CDAB / BADC / DCBA
	ByteOrder string `json:"byte_order,omitempty" yaml:"byte_order,omitempty" validate:"oneof=ABCD CDAB BADC DCBA"`
	// 合并读取：同类型、地址间隔不超过 MaxReadGap 的寄存器合并为一次请求（默认开启，间隔 10）
	DisableMerge bool   `json:"disable_merge,omitempty" yaml:"disable_merge,omitempty"`
	MaxReadGap   uint16 `json:"max_read_gap,omitempty" yaml:"max_read_gap,omitempty"`
	// 断线重连的最大退避时间（默认 60s）
	ReconnectMaxBackoff Duration `json:"reconnect_max_backoff,omitempty" yaml:"reconnect_max_backoff,omitempty"`
	// 从站连续无响应多少次后暂停采集（默认 3）。暂停期间不再等待它超时，避免拖慢总线上的其他设备；
	// 暂停时间从 interval 开始翻倍，最长 slave_max_backoff（默认 60s），到期后重新尝试
	SlaveFailThreshold int      `json:"slave_fail_threshold,omitempty" yaml:"slave_fail_threshold,omitempty" validate:"min=0,max=100"`
	SlaveMaxBackoff    Duration `json:"slave_max_backoff,omitempty" yaml:"slave_max_backoff,omitempty"`
}

// ModbusSlave 一台 Modbus 从站
type ModbusSlave struct {
	SlaveID byte `json:"slave_id" yaml:"slave_id" validate:"max=247"`
	// 该从站寄存器默认的设备 ID（寄存器可以单独覆盖）
	DeviceID string `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	// 该从站寄存器默认的采集周期，未配置时使用适配器的 interval
	Interval Duration `json:"interval,omitempty" yaml:"interval,omitempty"`
	// 该从站默认字节序，覆盖适配器级别的 byte_order
	ByteOrder string           `json:"byte_order,omitempty" yaml:"byte_order,omitempty" validate:"oneof=ABCD CDAB BADC DCBA"`
	Registers []ModbusRegister `json:"registers" yaml:"registers" validate:"required,min=1"`
}

// ModbusRegister represents a Modbus register configuration
type ModbusRegister struct {
	Address  uint16 `json:"address" yaml:"address"`
	Type     string `json:"type" yaml:"type" validate:"required,oneof=coil discrete_input input_register holding_register"`
	DataType string `json:"data_type,omitempty" yaml:"data_type,omitempty" validate:"oneof=uint16 int16 uint32 int32 float32 uint64 int64 float64 string"`
	// 设备 ID；在 slaves 中可以省略，使用从站的 device_id
	DeviceID string `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	Key      string `json:"key" yaml:"key" validate:"required"`
	// 取寄存器中的某一位（0 为最低位），输出布尔值。按 data_type 的宽度解释：uint16 为 0-15，uint32 为 0-31
	Bit *int `json:"bit,omitempty" yaml:"bit,omitempty"`
	// data_type 为 string 时占用的寄存器数量（每个寄存器 2 个 ASCII 字符），末尾的 \0 和空格会被去掉
	Length uint16 `json:"length,omitempty" yaml:"length,omitempty" validate:"max=125"`
	// 该寄存器的采集周期，覆盖从站和适配器的 interval（例如累计量、配置参数可以一分钟采一次）
	Interval Duration `json:"interval,omitempty" yaml:"interval,omitempty"`

	// 写入（反向控制）：只有 writable 为 true 的线圈和保持寄存器可以通过控制接口写入
	Writable bool `json:"writable,omitempty" yaml:"writable,omitempty"`
	// 写入值的范围（换算后的工程值），超出范围的写入会被拒绝
	Min *float64 `json:"min,omitempty" yaml:"min,omitempty"`
	Max *float64 `json:"max,omitempty" yaml:"max,omitempty"`
	// 单个保持寄存器也用功能码 16（写多个寄存器）写入，用于只支持 FC16 的设备。默认 16 位用 FC06
	WriteMultiple bool `json:"write_multiple,omitempty" yaml:"write_multiple,omitempty"`
	// 说明，显示在控制页面
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	// 线性换算：value*scale + offset。scale 未配置（0）时按 1 处理；
	// 配置了非 1 的 scale 或非 0 的 offset 时输出浮点数，避免小数被截断。
	Scale  float64 `json:"scale,omitempty" yaml:"scale,omitempty"`
	Offset float64 `json:"offset,omitempty" yaml:"offset,omitempty"`
	// 字节序，覆盖适配器级别的 byte_order
	ByteOrder string `json:"byte_order,omitempty" yaml:"byte_order,omitempty" validate:"oneof=ABCD CDAB BADC DCBA"`
}

// OPCUAConfig OPC UA 适配器配置
type OPCUAConfig struct {
	AdapterConfig `json:",inline" yaml:",inline"`
	Endpoint      string `json:"endpoint" yaml:"endpoint" validate:"required"`
	// 采集方式：subscribe（默认，值变化时上报）| poll（按 interval 轮询）
	Mode           string `json:"mode,omitempty" yaml:"mode,omitempty" validate:"oneof=subscribe poll"`
	SecurityPolicy string `json:"security_policy,omitempty" yaml:"security_policy,omitempty" validate:"oneof=None Basic128Rsa15 Basic256 Basic256Sha256 Aes128_Sha256_RsaOaep Aes256_Sha256_RsaPss"`
	SecurityMode   string `json:"security_mode,omitempty" yaml:"security_mode,omitempty" validate:"oneof=None Sign SignAndEncrypt"`
	CertFile       string `json:"cert_file,omitempty" yaml:"cert_file,omitempty"`
	KeyFile        string `json:"key_file,omitempty" yaml:"key_file,omitempty"`
	Username       string `json:"username,omitempty" yaml:"username,omitempty"`
	Password       string `json:"password,omitempty" yaml:"password,omitempty"`
	DeviceID       string `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	// 时间戳来源：source（设备）| server | gateway。留空时订阅用 source，轮询用 gateway
	Timestamp string      `json:"timestamp,omitempty" yaml:"timestamp,omitempty" validate:"oneof=source server gateway"`
	Nodes     []OPCUANode `json:"nodes" yaml:"nodes" validate:"required,min=1"`
}

// OPCUANode 一个采集节点
type OPCUANode struct {
	NodeID   string            `json:"node_id" yaml:"node_id" validate:"required"` // 如 ns=2;s=Line1.Temperature
	Key      string            `json:"key" yaml:"key" validate:"required"`
	DeviceID string            `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	Tags     map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
}

// HTTPConfig represents HTTP adapter configuration
type HTTPConfig struct {
	AdapterConfig `json:",inline" yaml:",inline"`
	URL           string            `json:"url" yaml:"url" validate:"required,url"`
	Method        string            `json:"method,omitempty" yaml:"method,omitempty" validate:"oneof=GET POST PUT DELETE"`
	Headers       map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
	Body          string            `json:"body,omitempty" yaml:"body,omitempty"`
	DataPoints    []HTTPDataPoint   `json:"data_points,omitempty" yaml:"data_points,omitempty"`
	Parser        HTTPParser        `json:"parser,omitempty" yaml:"parser,omitempty"` // Deprecated, use DataPoints instead
}

// HTTPDataPoint represents a data point to extract from HTTP response
type HTTPDataPoint struct {
	Key      string            `json:"key" yaml:"key" validate:"required"`
	Path     string            `json:"path" yaml:"path" validate:"required"`
	Type     string            `json:"type" yaml:"type" validate:"oneof=int float bool string location vector3d color vector array matrix timeseries"`
	DeviceID string            `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	Tags     map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
	// 设备时间戳：留空使用网关时间
	TimestampPath   string `json:"timestamp_path,omitempty" yaml:"timestamp_path,omitempty"`
	TimestampFormat string `json:"timestamp_format,omitempty" yaml:"timestamp_format,omitempty"`
	// 复合对象配置
	Composite *HTTPCompositeConfig `json:"composite,omitempty" yaml:"composite,omitempty"`
}

// HTTPCompositeConfig represents configuration for extracting composite data
type HTTPCompositeConfig struct {
	// Location 类型的字段映射
	Location *HTTPLocationConfig `json:"location,omitempty" yaml:"location,omitempty"`
	// Vector3D 类型的字段映射
	Vector3D *HTTPVector3DConfig `json:"vector3d,omitempty" yaml:"vector3d,omitempty"`
	// Color 类型的字段映射
	Color *HTTPColorConfig `json:"color,omitempty" yaml:"color,omitempty"`
}

// HTTPLocationConfig represents GPS location field mapping
type HTTPLocationConfig struct {
	LatitudePath  string `json:"latitude_path" yaml:"latitude_path" validate:"required"`
	LongitudePath string `json:"longitude_path" yaml:"longitude_path" validate:"required"`
	AltitudePath  string `json:"altitude_path,omitempty" yaml:"altitude_path,omitempty"`
	AccuracyPath  string `json:"accuracy_path,omitempty" yaml:"accuracy_path,omitempty"`
	SpeedPath     string `json:"speed_path,omitempty" yaml:"speed_path,omitempty"`
	HeadingPath   string `json:"heading_path,omitempty" yaml:"heading_path,omitempty"`
}

// HTTPVector3DConfig represents 3D vector field mapping
type HTTPVector3DConfig struct {
	XPath string `json:"x_path" yaml:"x_path" validate:"required"`
	YPath string `json:"y_path" yaml:"y_path" validate:"required"`
	ZPath string `json:"z_path" yaml:"z_path" validate:"required"`
}

// HTTPColorConfig represents color field mapping
type HTTPColorConfig struct {
	RedPath   string `json:"red_path" yaml:"red_path" validate:"required"`
	GreenPath string `json:"green_path" yaml:"green_path" validate:"required"`
	BluePath  string `json:"blue_path" yaml:"blue_path" validate:"required"`
	AlphaPath string `json:"alpha_path,omitempty" yaml:"alpha_path,omitempty"`
}

// HTTPParser represents HTTP response parser configuration
type HTTPParser struct {
	Type     string                 `json:"type" yaml:"type" validate:"oneof=json xml text"`
	JSONPath map[string]string      `json:"json_path,omitempty" yaml:"json_path,omitempty"`
	Fields   map[string]interface{} `json:"fields,omitempty" yaml:"fields,omitempty"`
}

// MQTTSubConfig represents MQTT subscriber adapter configuration
type MQTTSubConfig struct {
	AdapterConfig `json:",inline" yaml:",inline"`
	Broker        string            `json:"broker" yaml:"broker" validate:"required,url"`
	ClientID      string            `json:"client_id,omitempty" yaml:"client_id,omitempty"`
	Username      string            `json:"username,omitempty" yaml:"username,omitempty"`
	Password      string            `json:"password,omitempty" yaml:"password,omitempty"`
	Topics        []MQTTTopicConfig `json:"topics" yaml:"topics" validate:"required,min=1"`
	DefaultQoS    byte              `json:"default_qos,omitempty" yaml:"default_qos,omitempty" validate:"max=2"`
	TLS           *TLSConfig        `json:"tls,omitempty" yaml:"tls,omitempty"`
}

// MQTTTopicConfig represents MQTT topic subscription configuration
type MQTTTopicConfig struct {
	Topic    string            `json:"topic" yaml:"topic" validate:"required"`
	QoS      byte              `json:"qos,omitempty" yaml:"qos,omitempty" validate:"max=2"`
	Key      string            `json:"key" yaml:"key" validate:"required"`
	Type     string            `json:"type,omitempty" yaml:"type,omitempty" validate:"oneof=int float bool string location vector3d color vector array matrix timeseries"`
	Path     string            `json:"path,omitempty" yaml:"path,omitempty"`
	DeviceID string            `json:"device_id,omitempty" yaml:"device_id,omitempty"`
	Tags     map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
	// 设备时间戳：留空使用网关时间
	TimestampPath   string               `json:"timestamp_path,omitempty" yaml:"timestamp_path,omitempty"`
	TimestampFormat string               `json:"timestamp_format,omitempty" yaml:"timestamp_format,omitempty"`
	Composite       *MQTTCompositeConfig `json:"composite,omitempty" yaml:"composite,omitempty"`
}

// MQTTCompositeConfig MQTT复合数据提取配置
type MQTTCompositeConfig struct {
	Location *MQTTLocationConfig `json:"location,omitempty" yaml:"location,omitempty"`
	Vector3D *MQTTVector3DConfig `json:"vector3d,omitempty" yaml:"vector3d,omitempty"`
	Color    *MQTTColorConfig    `json:"color,omitempty" yaml:"color,omitempty"`
}

// MQTTLocationConfig MQTT GPS位置提取配置
type MQTTLocationConfig struct {
	LatitudePath  string `json:"latitude_path" yaml:"latitude_path" validate:"required"`
	LongitudePath string `json:"longitude_path" yaml:"longitude_path" validate:"required"`
	AltitudePath  string `json:"altitude_path,omitempty" yaml:"altitude_path,omitempty"`
	AccuracyPath  string `json:"accuracy_path,omitempty" yaml:"accuracy_path,omitempty"`
	SpeedPath     string `json:"speed_path,omitempty" yaml:"speed_path,omitempty"`
	HeadingPath   string `json:"heading_path,omitempty" yaml:"heading_path,omitempty"`
}

// MQTTVector3DConfig MQTT 3D向量提取配置
type MQTTVector3DConfig struct {
	XPath string `json:"x_path" yaml:"x_path" validate:"required"`
	YPath string `json:"y_path" yaml:"y_path" validate:"required"`
	ZPath string `json:"z_path" yaml:"z_path" validate:"required"`
}

// MQTTColorConfig MQTT颜色提取配置
type MQTTColorConfig struct {
	RedPath   string `json:"red_path" yaml:"red_path" validate:"required"`
	GreenPath string `json:"green_path" yaml:"green_path" validate:"required"`
	BluePath  string `json:"blue_path" yaml:"blue_path" validate:"required"`
	AlphaPath string `json:"alpha_path,omitempty" yaml:"alpha_path,omitempty"`
}

// TLSConfig represents TLS configuration for secure connections
type TLSConfig struct {
	CACert     string `json:"ca_cert,omitempty" yaml:"ca_cert,omitempty"`
	ClientCert string `json:"client_cert,omitempty" yaml:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty" yaml:"client_key,omitempty"`
	SkipVerify bool   `json:"skip_verify,omitempty" yaml:"skip_verify,omitempty"`
}

// MQTTSinkConfig represents MQTT sink configuration
type MQTTSinkConfig struct {
	SinkConfig `json:",inline" yaml:",inline"`
	Broker     string `json:"broker" yaml:"broker" validate:"required,url"`
	ClientID   string `json:"client_id,omitempty" yaml:"client_id,omitempty"`
	Username   string `json:"username,omitempty" yaml:"username,omitempty"`
	Password   string `json:"password,omitempty" yaml:"password,omitempty"`
	Topic      string `json:"topic" yaml:"topic" validate:"required"`
	QoS        byte   `json:"qos,omitempty" yaml:"qos,omitempty" validate:"max=2"`
	Retain     bool   `json:"retain,omitempty" yaml:"retain,omitempty"`
}

// InfluxDBConfig represents InfluxDB sink configuration
type InfluxDBConfig struct {
	SinkConfig    `json:",inline" yaml:",inline"`
	URL           string                 `json:"url" yaml:"url" validate:"required,url"`
	Token         string                 `json:"token" yaml:"token" validate:"required"`
	Org           string                 `json:"org" yaml:"org" validate:"required"`
	Bucket        string                 `json:"bucket" yaml:"bucket" validate:"required"`
	Precision     string                 `json:"precision,omitempty" yaml:"precision,omitempty" validate:"oneof=ns us ms s"`
	FlushInterval int                    `json:"flush_interval_ms,omitempty" yaml:"flush_interval_ms,omitempty" validate:"min=100"`
	Points        map[string]PointConfig `json:"points,omitempty" yaml:"points,omitempty"`
}

// PointConfig represents InfluxDB point configuration
type PointConfig struct {
	Measurement string            `json:"measurement" yaml:"measurement" validate:"required"`
	Tags        map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Fields      map[string]string `json:"fields,omitempty" yaml:"fields,omitempty"`
}

// RedisConfig represents Redis sink configuration
type RedisConfig struct {
	SinkConfig `json:",inline" yaml:",inline"`
	Host       string `json:"host" yaml:"host" validate:"required"`
	Port       int    `json:"port" yaml:"port" validate:"port"`
	Password   string `json:"password,omitempty" yaml:"password,omitempty"`
	DB         int    `json:"db,omitempty" yaml:"db,omitempty" validate:"min=0,max=15"`
	KeyPrefix  string `json:"key_prefix,omitempty" yaml:"key_prefix,omitempty"`
	Expiration int    `json:"expiration,omitempty" yaml:"expiration,omitempty" validate:"min=0"`
}

// ConsoleConfig represents Console sink configuration
type ConsoleConfig struct {
	SinkConfig `json:",inline" yaml:",inline"`
	Format     string `json:"format,omitempty" yaml:"format,omitempty" validate:"oneof=json table plain"`
	Colors     bool   `json:"colors,omitempty" yaml:"colors,omitempty"`
}

// WebSocketConfig represents WebSocket sink configuration
type WebSocketConfig struct {
	SinkConfig `json:",inline" yaml:",inline"`
	Port       int      `json:"port" yaml:"port" validate:"port"`
	Path       string   `json:"path,omitempty" yaml:"path,omitempty"`
	Origins    []string `json:"origins,omitempty" yaml:"origins,omitempty"`
}

// JetStreamConfig represents JetStream sink configuration
type JetStreamConfig struct {
	SinkConfig `json:",inline" yaml:",inline"`
	Stream     string `json:"stream" yaml:"stream" validate:"required"`
	Subject    string `json:"subject" yaml:"subject" validate:"required"`
	Durable    string `json:"durable,omitempty" yaml:"durable,omitempty"`
}

// GetDefaults returns default values for each configuration type
func GetDefaultModbusConfig() ModbusConfig {
	return ModbusConfig{
		AdapterConfig: AdapterConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			Interval: Duration(5 * time.Second),
			Timeout:  Duration(3 * time.Second),
		},
		Port:     502,
		SlaveID:  1,
		Protocol: "tcp",
	}
}

func GetDefaultHTTPConfig() HTTPConfig {
	return HTTPConfig{
		AdapterConfig: AdapterConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			Interval: Duration(10 * time.Second),
			Timeout:  Duration(5 * time.Second),
		},
		Method: "GET",
		Parser: HTTPParser{
			Type: "json",
		},
	}
}

func GetDefaultMQTTSubConfig() MQTTSubConfig {
	return MQTTSubConfig{
		AdapterConfig: AdapterConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
		},
		DefaultQoS: 0,
	}
}

func GetDefaultMQTTSinkConfig() MQTTSinkConfig {
	return MQTTSinkConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:    1,
			BufferSize:   1000,
			FlushTimeout: Duration(5 * time.Second),
		},
		QoS:    0,
		Retain: false,
	}
}

func GetDefaultInfluxDBConfig() InfluxDBConfig {
	return InfluxDBConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:    100,
			BufferSize:   10000,
			FlushTimeout: Duration(10 * time.Second),
		},
		Precision:     "ms",
		FlushInterval: 1000,
	}
}

func GetDefaultRedisConfig() RedisConfig {
	return RedisConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:    10,
			BufferSize:   1000,
			FlushTimeout: Duration(5 * time.Second),
		},
		Port: 6379,
		DB:   0,
	}
}

func GetDefaultConsoleConfig() ConsoleConfig {
	return ConsoleConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:  1,
			BufferSize: 100,
		},
		Format: "json",
		Colors: true,
	}
}

func GetDefaultWebSocketConfig() WebSocketConfig {
	return WebSocketConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:  1,
			BufferSize: 1000,
		},
		Port: 8083,
		Path: "/ws",
	}
}

func GetDefaultJetStreamConfig() JetStreamConfig {
	return JetStreamConfig{
		SinkConfig: SinkConfig{
			BaseConfig: BaseConfig{
				Enabled: true,
			},
			BatchSize:    100,
			BufferSize:   10000,
			FlushTimeout: Duration(5 * time.Second),
		},
	}
}
