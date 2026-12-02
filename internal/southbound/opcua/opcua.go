// Package opcua 是 OPC UA 南向适配器：订阅或轮询服务器节点的值。目前只读，不支持写入。
package opcua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	gopcua "github.com/gopcua/opcua"
	"github.com/gopcua/opcua/ua"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/config"
	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/southbound"
)

func init() {
	southbound.Register("opcua", func() southbound.Adapter { return &Adapter{} })
}

const (
	modeSubscribe = "subscribe"
	modePoll      = "poll"

	timeSource  = "source"
	timeServer  = "server"
	timeGateway = "gateway"

	// 单个请求中的节点数上限，服务器通常限制每次读取和创建监控项的数量
	chunkSize  = 500
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
	// 账号或密码被拒绝后的重试间隔：频繁重试可能让服务器锁定账号
	authRetryInterval = 5 * time.Minute
)

// 数据点质量码：0 为正常
const (
	qualityUncertain = 1
	qualityBad       = 2
)

// serverTimeNode 标准节点 Server_ServerStatus_CurrentTime，订阅模式下用来探测连接
var serverTimeNode = ua.NewNumericNodeID(0, 2258)

type node struct {
	id       *ua.NodeID
	nodeID   string
	key      string
	deviceID string
	tags     map[string]string
}

// Adapter OPC UA 适配器。重连由本适配器管理：库自带的自动重连在连接被拒绝时会直接放弃。
type Adapter struct {
	*southbound.BaseAdapter
	southbound.ConnectionState

	cfg      config.OPCUAConfig
	nodes    []node
	interval time.Duration
	timeout  time.Duration
	probe    time.Duration

	authBackoff time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}

	healthMu sync.RWMutex
	health   southbound.HealthStatus

	// 以下字段只在运行协程中访问
	badNodes   map[int]string
	lastValues map[int]lastValue // 每个节点最近一次可用的值，节点变坏时随质量码补发
}

type lastValue struct {
	value    interface{}
	dataType model.DataType
}

// Init 解析并校验配置，不连接服务器
func (a *Adapter) Init(raw json.RawMessage) error {
	parsed, err := config.NewParser[config.OPCUAConfig]().Parse(raw)
	if err != nil {
		return fmt.Errorf("解析OPC UA配置失败: %w", err)
	}
	c := *parsed
	if !strings.HasPrefix(c.Endpoint, "opc.tcp://") {
		return fmt.Errorf("endpoint 必须以 opc.tcp:// 开头: %q", c.Endpoint)
	}
	if c.Mode == "" {
		c.Mode = modeSubscribe
	}
	if c.SecurityPolicy == "" {
		c.SecurityPolicy = "None"
	}
	if c.SecurityMode == "" {
		c.SecurityMode = "None"
	}
	if (c.SecurityPolicy == "None") != (c.SecurityMode == "None") {
		return fmt.Errorf("security_policy 和 security_mode 必须同时为 None 或同时不为 None")
	}
	if c.SecurityMode != "None" && (c.CertFile == "" || c.KeyFile == "") {
		return fmt.Errorf("启用安全模式需要 cert_file 和 key_file")
	}
	for _, file := range []string{c.CertFile, c.KeyFile} {
		if file != "" {
			if _, err := os.Stat(file); err != nil {
				return fmt.Errorf("读取证书文件失败: %w", err)
			}
		}
	}
	if c.Timestamp == "" {
		c.Timestamp = timeSource
		if c.Mode == modePoll {
			// 静态值的设备时间一直不变，轮询时默认用网关时间
			c.Timestamp = timeGateway
		}
	}
	if c.DeviceID == "" {
		c.DeviceID = c.Name
	}

	nodes := make([]node, 0, len(c.Nodes))
	seen := map[[2]string]bool{}
	for _, n := range c.Nodes {
		// ParseNodeID 会把任意文字当作字符串标识，要求写出类型前缀以发现笔误
		if !strings.Contains(n.NodeID, "=") {
			return fmt.Errorf("节点 %s 的 node_id %q 格式错误（示例 ns=2;s=Temperature 或 ns=2;i=1001）", n.Key, n.NodeID)
		}
		id, err := ua.ParseNodeID(n.NodeID)
		if err != nil {
			return fmt.Errorf("节点 %s 的 node_id %q 无效: %w", n.Key, n.NodeID, err)
		}
		deviceID := n.DeviceID
		if deviceID == "" {
			deviceID = c.DeviceID
		}
		k := [2]string{deviceID, n.Key}
		if seen[k] {
			return fmt.Errorf("设备 %s 的数据点 %s 重复", deviceID, n.Key)
		}
		seen[k] = true
		nodes = append(nodes, node{id: id, nodeID: n.NodeID, key: n.Key, deviceID: deviceID, tags: n.Tags})
	}

	a.BaseAdapter = southbound.NewBaseAdapter(c.Name, "opcua")
	a.cfg, a.nodes = c, nodes
	a.interval = c.Interval.Duration()
	if a.interval <= 0 {
		a.interval = time.Second
	}
	a.interval = max(a.interval, 10*time.Millisecond)
	a.timeout = c.Timeout.Duration()
	if a.timeout <= 0 {
		a.timeout = 5 * time.Second
	}
	a.probe = 5 * time.Second
	a.authBackoff = authRetryInterval
	a.setHealth("healthy", "已初始化")

	if c.Username != "" && c.SecurityMode == "None" {
		log.Warn().Str("name", c.Name).Msg("OPC UA 在未加密通道上使用用户名认证，密码是否加密取决于服务器策略")
	}
	return nil
}

// ConfiguredPoints 实现 southbound.PointCatalog
func (a *Adapter) ConfiguredPoints() []southbound.ConfiguredPoint {
	interval := a.interval
	if a.cfg.Mode == modeSubscribe {
		interval = 0 // 订阅模式只在值变化时上报，没有固定周期
	}
	points := make([]southbound.ConfiguredPoint, 0, len(a.nodes))
	for _, n := range a.nodes {
		points = append(points, southbound.ConfiguredPoint{DeviceID: n.deviceID, Key: n.key, Interval: interval, Description: n.nodeID})
	}
	return points
}

// Health 覆盖基础实现：订阅模式下值长时间不变是正常现象，不能按"多久没有数据"判断
func (a *Adapter) Health() (southbound.HealthStatus, error) {
	a.healthMu.RLock()
	defer a.healthMu.RUnlock()
	return a.health, nil
}

func (a *Adapter) setHealth(status, message string) {
	a.healthMu.Lock()
	a.health = southbound.HealthStatus{Status: status, Message: message, LastCheck: time.Now()}
	a.healthMu.Unlock()
}

// Start 在后台连接并采集；服务器暂时不可达时持续重试
func (a *Adapter) Start(ctx context.Context, ch chan<- model.Point) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	a.cancel, a.done = cancel, done
	a.SetConnectionError(nil)
	a.lastValues = map[int]lastValue{}
	a.setHealth("degraded", "正在连接")
	a.SetRunning(true)
	go func() {
		defer close(done)
		a.run(runCtx, ch)
	}()
	return nil
}

// Stop 停止采集并断开连接，可重复调用
func (a *Adapter) Stop() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel == nil {
		return nil
	}
	a.cancel()
	<-a.done
	a.cancel = nil
	a.SetRunning(false)
	return nil
}

func (a *Adapter) run(ctx context.Context, ch chan<- model.Point) {
	backoff := minBackoff
	for ctx.Err() == nil {
		connected, err := a.session(ctx, ch)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = minBackoff
		}
		a.SetLastError(err)
		a.SetConnectionError(err)
		a.setHealth("unhealthy", err.Error())
		delay := backoff
		if isAuthError(err) {
			delay = a.authBackoff
			log.Error().Err(err).Str("name", a.Name()).Dur("retry_in", delay).Msg("OPC UA身份认证被拒绝，请检查账号密码；放慢重试以免账号被锁定")
		} else {
			log.Warn().Err(err).Str("name", a.Name()).Dur("retry_in", delay).Msg("OPC UA连接中断，稍后重连")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// isAuthError 判断是否为身份认证失败。只看这几个状态码，证书和网络错误仍按正常退避重试
func isAuthError(err error) bool {
	return errors.Is(err, ua.StatusBadUserAccessDenied) ||
		errors.Is(err, ua.StatusBadIdentityTokenInvalid) ||
		errors.Is(err, ua.StatusBadIdentityTokenRejected)
}

// session 建立一次连接并采集，直到出错或停止。connected 表示是否连接成功过。
func (a *Adapter) session(ctx context.Context, ch chan<- model.Point) (connected bool, err error) {
	client, err := a.connect(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), a.timeout)
		defer cancel()
		_ = client.Close(closeCtx)
	}()

	a.badNodes = map[int]string{}
	log.Info().Str("name", a.Name()).Str("endpoint", a.cfg.Endpoint).Str("mode", a.cfg.Mode).Msg("OPC UA已连接")
	if a.cfg.Mode == modePoll {
		return true, a.poll(ctx, client, ch)
	}
	return true, a.subscribe(ctx, client, ch)
}

func (a *Adapter) connect(ctx context.Context) (*gopcua.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	endpoints, err := gopcua.GetEndpoints(ctx, a.cfg.Endpoint, gopcua.DialTimeout(a.timeout))
	if err != nil {
		return nil, fmt.Errorf("获取服务器端点失败: %w", err)
	}
	mode := ua.MessageSecurityModeFromString(a.cfg.SecurityMode)
	ep, err := gopcua.SelectEndpoint(endpoints, a.cfg.SecurityPolicy, mode)
	if err != nil {
		return nil, fmt.Errorf("服务器没有匹配 %s/%s 的端点: %w", a.cfg.SecurityPolicy, a.cfg.SecurityMode, err)
	}

	token, auth := ua.UserTokenTypeAnonymous, gopcua.AuthAnonymous()
	if a.cfg.Username != "" {
		token, auth = ua.UserTokenTypeUserName, gopcua.AuthUsername(a.cfg.Username, a.cfg.Password)
	}
	opts := []gopcua.Option{
		gopcua.SecurityPolicy(a.cfg.SecurityPolicy),
		gopcua.SecurityModeString(a.cfg.SecurityMode),
		auth,
		gopcua.SecurityFromEndpoint(ep, token),
		gopcua.AutoReconnect(false),
		gopcua.DialTimeout(a.timeout),
		gopcua.RequestTimeout(a.timeout),
	}
	if a.cfg.CertFile != "" {
		opts = append(opts, gopcua.CertificateFile(a.cfg.CertFile), gopcua.PrivateKeyFile(a.cfg.KeyFile))
	}
	// 使用配置的地址：服务器返回的端点地址常是内网主机名
	client, err := gopcua.NewClient(a.cfg.Endpoint, opts...)
	if err != nil {
		return nil, fmt.Errorf("创建客户端失败: %w", err)
	}
	if err := client.Connect(ctx); err != nil {
		return nil, fmt.Errorf("连接服务器失败: %w", err)
	}
	return client, nil
}

func (a *Adapter) read(ctx context.Context, client *gopcua.Client, ids []*ua.NodeID) ([]*ua.DataValue, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	req := &ua.ReadRequest{TimestampsToReturn: ua.TimestampsToReturnBoth}
	for _, id := range ids {
		req.NodesToRead = append(req.NodesToRead, &ua.ReadValueID{NodeID: id, AttributeID: ua.AttributeIDValue})
	}
	res, err := client.Read(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(res.Results) != len(ids) {
		return nil, fmt.Errorf("服务器返回 %d 个结果，请求了 %d 个节点", len(res.Results), len(ids))
	}
	return res.Results, nil
}

func (a *Adapter) poll(ctx context.Context, client *gopcua.Client, ch chan<- model.Point) error {
	ids := make([]*ua.NodeID, len(a.nodes))
	for i, n := range a.nodes {
		ids[i] = n.id
	}
	a.setHealth("healthy", "采集正常")
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		start := time.Now()
		for from := 0; from < len(ids); from += chunkSize {
			values, err := a.read(ctx, client, ids[from:min(from+chunkSize, len(ids))])
			if err != nil {
				return fmt.Errorf("读取节点失败: %w", err)
			}
			a.SetConnectionError(nil)
			for i, v := range values {
				a.emit(ch, from+i, v, start)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *Adapter) subscribe(ctx context.Context, client *gopcua.Client, ch chan<- model.Point) error {
	notifications := make(chan *gopcua.PublishNotificationData, 256)
	setupCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	sub, err := client.Subscribe(setupCtx, &gopcua.SubscriptionParameters{Interval: a.interval}, notifications)
	if err != nil {
		return fmt.Errorf("创建订阅失败: %w", err)
	}

	monitored := 0
	for from := 0; from < len(a.nodes); from += chunkSize {
		var items []*ua.MonitoredItemCreateRequest
		for i := from; i < min(from+chunkSize, len(a.nodes)); i++ {
			// ClientHandle 为节点下标
			item := gopcua.NewMonitoredItemCreateRequestWithDefaults(a.nodes[i].id, ua.AttributeIDValue, uint32(i)) // #nosec G115 -- 节点数量远小于 uint32 上限
			item.RequestedParameters.SamplingInterval = float64(a.interval) / float64(time.Millisecond)
			items = append(items, item)
		}
		res, err := sub.Monitor(setupCtx, ua.TimestampsToReturnBoth, items...)
		if err != nil {
			return fmt.Errorf("添加监控项失败: %w", err)
		}
		for i, result := range res.Results {
			if result.StatusCode == ua.StatusOK {
				monitored++
				continue
			}
			a.nodeFailed(from+i, result.StatusCode.Error())
		}
	}
	if monitored == 0 {
		return errors.New("没有任何节点订阅成功，请检查 node_id")
	}
	a.SetConnectionError(nil)
	a.updateHealth()

	probe := time.NewTicker(a.probe)
	defer probe.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-probe.C:
			// 值不变化时没有通知，主动读取一次以发现断线
			if _, err := a.read(ctx, client, []*ua.NodeID{serverTimeNode}); err != nil {
				return fmt.Errorf("连接探测失败: %w", err)
			}
		case n := <-notifications:
			if n.Error != nil {
				return fmt.Errorf("订阅出错: %w", n.Error)
			}
			switch v := n.Value.(type) {
			case *ua.DataChangeNotification:
				received := time.Now()
				for _, item := range v.MonitoredItems {
					if int(item.ClientHandle) < len(a.nodes) {
						a.emit(ch, int(item.ClientHandle), item.Value, received)
					}
				}
			case *ua.StatusChangeNotification:
				return fmt.Errorf("订阅状态变化: %v", v.Status)
			}
		}
	}
}

func (a *Adapter) nodeFailed(i int, reason string) {
	if _, known := a.badNodes[i]; !known {
		n := a.nodes[i]
		a.SetLastError(fmt.Errorf("节点 %s: %s", n.nodeID, reason))
		log.Warn().Str("name", a.Name()).Str("node_id", n.nodeID).Str("key", n.key).Str("reason", reason).Msg("OPC UA节点读取失败")
	}
	a.badNodes[i] = reason
}

func (a *Adapter) updateHealth() {
	if len(a.badNodes) == 0 {
		a.setHealth("healthy", "采集正常")
		return
	}
	a.setHealth("degraded", fmt.Sprintf("%d/%d 个节点异常", len(a.badNodes), len(a.nodes)))
}

// emit 把一个节点的值转换为数据点并发送。
// 节点给不出可用的值时，沿用最近一次的值并标记质量，否则下游只看得到旧的正常值。
func (a *Adapter) emit(ch chan<- model.Point, i int, dv *ua.DataValue, received time.Time) {
	var status ua.StatusCode
	if dv != nil {
		status = dv.Status
	}

	var value interface{}
	var dataType model.DataType
	var reason string
	if dv == nil || dv.Value == nil || dv.Value.Value() == nil {
		reason = "没有值"
		if status != ua.StatusOK {
			reason = status.Error()
		}
	} else {
		var err error
		if value, dataType, err = convertValue(dv.Value.Value()); err != nil {
			reason = err.Error()
		}
	}

	// 状态码最高两位为严重级别：00 良好，01 不确定，10/11 错误
	quality := qualityBad
	switch uint32(status) >> 30 {
	case 0:
		quality = 0
	case 1:
		quality = qualityUncertain
	}

	if reason != "" {
		a.nodeFailed(i, reason)
		a.updateHealth()
		last, ok := a.lastValues[i]
		if !ok {
			return // 从未取到过值，无法构造数据点
		}
		if quality == 0 {
			quality = qualityBad
		}
		// 用网关时间：服务器给的时间可能仍是旧值的时间
		point := a.newPoint(i, last.value, last.dataType, quality, status, received)
		point.AddTag("stale_value", "true")
		a.SafeSendDataPoint(ch, point, received)
		return
	}

	if quality != qualityBad {
		a.lastValues[i] = lastValue{value: value, dataType: dataType}
	}
	if _, wasBad := a.badNodes[i]; wasBad && quality == 0 {
		delete(a.badNodes, i)
		a.updateHealth()
	}
	a.SafeSendDataPoint(ch, a.newPoint(i, value, dataType, quality, status, a.pointTime(dv, received)), received)
}

func (a *Adapter) newPoint(i int, value interface{}, dataType model.DataType, quality int, status ua.StatusCode, ts time.Time) model.Point {
	n := a.nodes[i]
	point := model.NewPoint(n.key, n.deviceID, value, dataType)
	point.Timestamp = ts
	point.Quality = quality
	point.AddTag("source", "opcua")
	point.AddTag("node_id", n.nodeID)
	if status != ua.StatusOK {
		point.AddTag("opcua_status", "0x"+strconv.FormatUint(uint64(status), 16))
	}
	for k, v := range n.tags {
		point.AddTag(k, v)
	}
	return point
}

// pointTime 按配置选择时间戳；设备或服务器时间缺失、不可信时用网关时间
func (a *Adapter) pointTime(dv *ua.DataValue, received time.Time) time.Time {
	var t time.Time
	switch a.cfg.Timestamp {
	case timeSource:
		t = dv.SourceTimestamp
		if t.IsZero() {
			t = dv.ServerTimestamp
		}
	case timeServer:
		t = dv.ServerTimestamp
	}
	if southbound.PlausibleDeviceTime(t, received) {
		return t
	}
	return received
}

// convertValue 把 OPC UA 值转换为网关数据类型。数组和结构体暂不支持。
func convertValue(v interface{}) (interface{}, model.DataType, error) {
	switch x := v.(type) {
	case bool:
		return x, model.TypeBool, nil
	case int8:
		return int64(x), model.TypeInt, nil
	case int16:
		return int64(x), model.TypeInt, nil
	case int32:
		return int64(x), model.TypeInt, nil
	case int64:
		return x, model.TypeInt, nil
	case uint8:
		return int64(x), model.TypeInt, nil
	case uint16:
		return int64(x), model.TypeInt, nil
	case uint32:
		return int64(x), model.TypeInt, nil
	case uint64:
		return x, model.TypeInt, nil
	case float32:
		// 按 float32 的最短表示转换，避免 0.1 变成 0.10000000149
		f, err := strconv.ParseFloat(strconv.FormatFloat(float64(x), 'g', -1, 32), 64)
		if err != nil {
			return nil, "", err
		}
		return finite(f)
	case float64:
		return finite(x)
	case string:
		return x, model.TypeString, nil
	case time.Time:
		return x.Format(time.RFC3339Nano), model.TypeString, nil
	case *ua.LocalizedText:
		return x.Text, model.TypeString, nil
	default:
		return nil, "", fmt.Errorf("不支持的值类型 %T", v)
	}
}

// finite 拒绝 NaN 和无穷大：JSON 无法表示
func finite(f float64) (interface{}, model.DataType, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, "", fmt.Errorf("值为 %v", f)
	}
	return f, model.TypeFloat, nil
}
