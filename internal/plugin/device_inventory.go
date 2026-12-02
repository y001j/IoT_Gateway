package plugin

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/southbound"
)

const maxRecentPoints = 10000
const maxSampleBytes = 4096
const defaultStaleAfter = 2 * time.Minute

type DeviceIdentity struct {
	Adapter  string `json:"adapter"`
	DeviceID string `json:"device_id"`
}

type devicePointID struct {
	DeviceIdentity
	Key string
}

type PointSample struct {
	Value      interface{} `json:"value"`
	Timestamp  time.Time   `json:"timestamp"`
	ReceivedAt time.Time   `json:"received_at"`
	Quality    int         `json:"quality"`
}

type DevicePoint struct {
	Key         string       `json:"key"`
	DataType    string       `json:"data_type"`
	Description string       `json:"description,omitempty"`
	Writable    bool         `json:"writable"`
	CanWrite    bool         `json:"can_write"`
	Min         *float64     `json:"min,omitempty"`
	Max         *float64     `json:"max,omitempty"`
	Stale       bool         `json:"stale"`
	Sample      *PointSample `json:"sample,omitempty"`
	interval    time.Duration
}

type Device struct {
	DeviceIdentity
	Revision      int64          `json:"revision"`
	Registered    bool           `json:"registered"`
	Simulated     bool           `json:"simulated"`
	Protocol      string         `json:"protocol"`
	Status        string         `json:"status"`
	LastSeen      *time.Time     `json:"last_seen,omitempty"`
	PointCount    int            `json:"point_count"`
	WritableCount int            `json:"writable_count"`
	Points        []DevicePoint  `json:"points,omitempty"`
	Metadata      DeviceMetadata `json:"metadata"`
}

type recentPoint struct {
	id       devicePointID
	dataType string
	sample   PointSample
}

type recentPoints struct {
	mu    sync.Mutex
	items map[devicePointID]*list.Element
	order list.List
}

// observe 保存按实例区分的最新值，与历史存储独立。
func (r *recentPoints) observe(adapter string, p model.Point, received time.Time) {
	if p.DeviceID == "" || p.Key == "" || len(p.DeviceID) > maxSampleBytes || len(p.Key) > maxSampleBytes {
		return
	}
	id := devicePointID{DeviceIdentity{adapter, p.DeviceID}, p.Key}
	sample := PointSample{Value: cacheSampleValue(p.Value), Timestamp: p.Timestamp, ReceivedAt: received, Quality: p.Quality}
	if sample.Timestamp.IsZero() {
		sample.Timestamp = received
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = make(map[devicePointID]*list.Element)
	}
	entry := recentPoint{id: id, dataType: string(p.Type), sample: sample}
	if found := r.items[id]; found != nil {
		// Modbus 的采集批次可能在较新的写入读回结果之后才送达。
		previous := found.Value.(recentPoint).sample
		ts, prevTS := sample.Timestamp, previous.Timestamp
		if ts.After(received) {
			ts = received
		}
		if prevTS.After(previous.ReceivedAt) {
			prevTS = previous.ReceivedAt
		}
		if ts.Before(prevTS) {
			return
		}
		found.Value = entry
		r.order.MoveToFront(found)
		return
	}
	r.items[id] = r.order.PushFront(entry)
	if r.order.Len() > maxRecentPoints {
		old := r.order.Back()
		delete(r.items, old.Value.(recentPoint).id)
		r.order.Remove(old)
	}
}

func displaySampleValue(v interface{}) interface{} {
	switch n := v.(type) {
	case int64:
		if n >= 1<<53 || n <= -(1<<53) {
			return strconv.FormatInt(n, 10)
		}
	case uint64:
		if n >= 1<<53 {
			return strconv.FormatUint(n, 10)
		}
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
	case float32:
		if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
			return nil
		}
	}
	return v
}

func cacheSampleValue(value interface{}) interface{} {
	v := displaySampleValue(value)
	switch x := v.(type) {
	case string:
		if len(x) > maxSampleBytes {
			return nil
		}
	case nil, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, bool:
	default:
		if binary, ok := v.([]byte); ok && len(binary) > maxSampleBytes {
			return nil
		}
		raw, err := json.Marshal(v)
		if err != nil || len(raw) > maxSampleBytes {
			return nil
		}
		return json.RawMessage(raw)
	}
	return v
}

func (r *recentPoints) snapshot() []recentPoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recentPoint, 0, len(r.items))
	for e := r.order.Front(); e != nil; e = e.Next() {
		out = append(out, e.Value.(recentPoint))
	}
	return out
}

func (m *Manager) startAdapter(ctx context.Context, name string, adapter southbound.Adapter) error {
	startedAt := time.Now()
	collectCtx, cancel := context.WithCancel(ctx)
	if observable, ok := adapter.(interface{ SetPointObserver(func(model.Point)) }); ok {
		observable.SetPointObserver(func(p model.Point) {
			if collectCtx.Err() == nil {
				m.recent.observe(name, p, time.Now())
			}
		})
		if err := adapter.Start(collectCtx, m.dataChan); err != nil {
			cancel()
			return err
		}
		m.adapterCollectors.Store(name, cancel)
		m.startedAt.Store(name, startedAt)
		return nil
	}
	// 兼容直接实现 Adapter、未使用 BaseAdapter 的适配器。
	input := make(chan model.Point, min(cap(m.dataChan), 256))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-collectCtx.Done():
				return
			case point, ok := <-input:
				if !ok {
					return
				}
				m.recent.observe(name, point, time.Now())
				select {
				case m.dataChan <- point:
				case <-collectCtx.Done():
					return
				}
			}
		}
	}()
	stop := func() { cancel(); <-done }
	if err := adapter.Start(collectCtx, input); err != nil {
		stop()
		return err
	}
	m.adapterCollectors.Store(name, context.CancelFunc(stop))
	m.startedAt.Store(name, startedAt)
	return nil
}

func (m *Manager) stopAdapterCollector(name string) {
	if stop, ok := m.adapterCollectors.LoadAndDelete(name); ok {
		stop.(context.CancelFunc)()
	}
}

type cachedPointCatalog struct {
	config [sha256.Size]byte
	points []southbound.ConfiguredPoint
}

func (m *Manager) configuredPoints(name, typ string) []southbound.ConfiguredPoint {
	cfg, ok := m.InstanceConfig(name)
	if !ok {
		return nil
	}
	raw, err := adapterConfigData(cfg, name, typ)
	if err != nil {
		return nil
	}
	fingerprint := sha256.Sum256(raw)
	if cached, ok := m.pointCatalogs.Load(name); ok && cached.(cachedPointCatalog).config == fingerprint {
		return cached.(cachedPointCatalog).points
	}
	a, ok := southbound.Create(typ)
	if !ok || a.Init(raw) != nil {
		return nil
	}
	p, ok := a.(southbound.PointCatalog)
	if !ok {
		return nil
	}
	points := p.ConfiguredPoints()
	m.pointCatalogs.Store(name, cachedPointCatalog{config: fingerprint, points: points})
	return points
}

// RegisteredDevice constructs the inventory entry for a device without acquired points.
func (m *Manager) RegisteredDevice(id DeviceIdentity, instance InstanceStatus) Device {
	status := "stopped"
	if instance.Running {
		status = "unseen"
	}
	return Device{DeviceIdentity: id, Protocol: instance.Type, Status: status,
		Simulated: m.isSimulatedAdapter(id.Adapter)}
}

func (m *Manager) DeviceInventory() []Device {
	return m.deviceInventory(nil)
}

func (m *Manager) DeviceDetail(id DeviceIdentity) (Device, bool) {
	ds := m.deviceInventory(&id)
	if len(ds) == 0 {
		return Device{}, false
	}
	return ds[0], true
}

func (m *Manager) deviceInventory(target *DeviceIdentity) []Device {
	now := time.Now()
	instances := make(map[string]InstanceStatus)
	simulated := make(map[string]bool)
	devices := make(map[DeviceIdentity]map[string]DevicePoint)
	put := func(id DeviceIdentity, p DevicePoint) {
		if target != nil && id != *target {
			return
		}
		if devices[id] == nil {
			devices[id] = make(map[string]DevicePoint)
		}
		devices[id][p.Key] = p
	}
	for _, inst := range m.InstanceStatuses() {
		if inst.Kind != string(TypeAdapter) || target != nil && inst.Name != target.Adapter {
			continue
		}
		instances[inst.Name] = inst
		simulated[inst.Name] = m.isSimulatedAdapter(inst.Name)
		switch inst.Type {
		case "modbus", "http", "mqtt_sub", "opcua":
			for _, p := range m.configuredPoints(inst.Name, inst.Type) {
				put(DeviceIdentity{inst.Name, p.DeviceID}, DevicePoint{Key: p.Key, DataType: p.DataType,
					Description: p.Description, Writable: p.Writable, interval: p.Interval})
			}
		}
	}
	for _, p := range m.WritablePoints() {
		id := DeviceIdentity{p.Adapter, p.DeviceID}
		existing := devices[id][p.Key]
		existing.Key, existing.DataType, existing.Writable = p.Key, p.DataType, true
		existing.Description, existing.Min, existing.Max = p.Description, p.Min, p.Max
		put(id, existing)
	}
	for _, entry := range m.recent.snapshot() {
		if target != nil && entry.id.DeviceIdentity != *target {
			continue
		}
		inst, exists := instances[entry.id.Adapter]
		if !exists {
			continue
		}
		p, configured := devices[entry.id.DeviceIdentity][entry.id.Key]
		if !configured && (inst.Type == "modbus" || inst.Type == "http" || inst.Type == "mqtt_sub" || inst.Type == "opcua") {
			continue
		}
		p.Key = entry.id.Key
		if p.DataType == "" {
			p.DataType = entry.dataType
		}
		p.Sample = &entry.sample
		put(entry.id.DeviceIdentity, p)
	}
	out := make([]Device, 0, len(devices))
	for id, points := range devices {
		inst := instances[id.Adapter]
		d := Device{DeviceIdentity: id, Protocol: inst.Type, Simulated: simulated[id.Adapter], Status: "unseen", PointCount: len(points)}
		fresh := false
		for _, p := range points {
			if p.Writable {
				d.WritableCount++
			}
			p.Stale = true
			if p.Sample != nil {
				if d.LastSeen == nil || p.Sample.ReceivedAt.After(*d.LastSeen) {
					d.LastSeen = &p.Sample.ReceivedAt
				}
				threshold := defaultStaleAfter
				if p.interval > 0 {
					threshold = max(5*time.Second, p.interval) // 至少给短周期点位 5 秒
					if threshold <= (1<<63-1)/3 {
						threshold *= 3
					}
				}
				p.Stale = !inst.Running || now.Sub(p.Sample.ReceivedAt) > threshold ||
					inst.StartedAt != nil && p.Sample.ReceivedAt.Before(*inst.StartedAt)
				fresh = fresh || !p.Stale
			}
			if target != nil {
				d.Points = append(d.Points, p)
			}
		}
		switch {
		case !inst.Running:
			d.Status = "stopped"
		case fresh:
			d.Status = "reporting"
		case d.LastSeen != nil:
			d.Status = "stale"
		}
		sort.Slice(d.Points, func(i, j int) bool { return d.Points[i].Key < d.Points[j].Key })
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Adapter != out[j].Adapter {
			return out[i].Adapter < out[j].Adapter
		}
		return out[i].DeviceID < out[j].DeviceID
	})
	return out
}
