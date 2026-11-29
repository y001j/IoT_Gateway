// 数据流监控的纯函数。/monitoring/adapters/data-flow 每个序列（设备 + 数据键）只返回一条汇总：
// 最新值、最近一段时间的速率和延迟。以前前端把它当作数据点列表：每次轮询整体替换，曲线只有一个点，
// "总数据点"实际数的是序列个数

export interface FlowMetric {
  device_id: string;
  key: string;
  data_points_per_sec: number;
  bytes_per_sec: number;
  latency_ms: number;
  last_value: unknown;
  last_timestamp: string;
}

export interface HistoryPoint {
  timestamp: Date;
  value: number;
}

export type FlowHistory = Record<string, HistoryPoint[]>;

/** 序列的内部键（设备 ID 和数据键都可能含 "-"，用不可见字符分隔） */
export const seriesKey = (device: string, key: string) => `${device}\u001f${key}`;

/** 从内部键拆出设备和数据键 */
export function splitSeriesKey(k: string): [string, string] {
  const i = k.indexOf('\u001f');
  return i < 0 ? [k, ''] : [k.slice(0, i), k.slice(i + 1)];
}

/** 实际的 NATS 主题（以前拼成 iot.data.<适配器>.<设备>.<键>） */
export const flowSubject = (device: string, key: string) => `iot.data.${device}.${key}`;

/** 把一次轮询的最新值追加到各序列的历史中（同一时间戳不重复），每个序列最多保留 max 个点 */
export function appendFlowHistory(prev: FlowHistory, metrics: FlowMetric[], max: number): FlowHistory {
  const next: FlowHistory = { ...prev };
  for (const m of metrics) {
    if (typeof m.last_value !== 'number' || !Number.isFinite(m.last_value)) continue;
    const ts = new Date(m.last_timestamp);
    if (isNaN(ts.getTime())) continue;
    const k = seriesKey(m.device_id, m.key);
    const list = next[k] ?? [];
    const last = list[list.length - 1];
    if (last && last.timestamp.getTime() >= ts.getTime()) continue;
    next[k] = [...list, { timestamp: ts, value: m.last_value }].slice(-max);
  }
  return next;
}

export interface FlowSummary {
  activeSeries: number; // 最近 1 分钟有数据的序列
  totalSeries: number;
  totalRate: number; // 点/秒
  totalBytesRate: number; // 字节/秒
  devices: number;
  keys: number;
  avgLatencyMs: number; // 有延迟数据的序列的平均值
}

/** 汇总（按设备、数据键筛选后） */
export function flowSummary(metrics: FlowMetric[], device = 'all', key = 'all', now = Date.now()): FlowSummary {
  const list = metrics.filter((m) => (device === 'all' || m.device_id === device) && (key === 'all' || m.key === key));
  const devices = new Set(list.map((m) => m.device_id));
  const keys = new Set(list.map((m) => m.key));
  const latencies = list.map((m) => m.latency_ms).filter((v) => typeof v === 'number' && v > 0);
  return {
    activeSeries: list.filter((m) => now - new Date(m.last_timestamp).getTime() <= 60_000).length,
    totalSeries: list.length,
    totalRate: list.reduce((s, m) => s + (m.data_points_per_sec || 0), 0),
    totalBytesRate: list.reduce((s, m) => s + (m.bytes_per_sec || 0), 0),
    devices: devices.size,
    keys: keys.size,
    avgLatencyMs: latencies.length ? latencies.reduce((s, v) => s + v, 0) / latencies.length : 0,
  };
}

/** 按字段识别复合数据类型（与 internal/model 的结构一致；数组和向量都有 values，以 dimension / size 区分） */
export function detectCompositeType(obj: Record<string, unknown>): string {
  if (obj.latitude !== undefined && obj.longitude !== undefined) return 'location';
  if (obj.x !== undefined && obj.y !== undefined && obj.z !== undefined) return 'vector3d';
  if (obj.r !== undefined && obj.g !== undefined && obj.b !== undefined) return 'color';
  if (Array.isArray(obj.timestamps) && Array.isArray(obj.values)) return 'timeseries';
  if (obj.rows !== undefined && obj.cols !== undefined) return 'matrix';
  if (Array.isArray(obj.values)) {
    if (obj.dimension !== undefined) return 'vector';
    if (obj.size !== undefined || obj.data_type !== undefined) return 'array';
    return 'vector';
  }
  return 'object';
}

export interface FlowTotal {
  timestamp: number;
  rate: number; // 点/秒
  latencyMs: number | null;
}

/** 记录一次轮询的总速率和平均延迟，只保存实际采到的值，最多 max 个。
 * 以前图表只有最近 3 个点是实测值，更早的点是实测值乘随机数 */
export function appendFlowTotal(prev: FlowTotal[], metrics: FlowMetric[], max: number, now = Date.now()): FlowTotal[] {
  // 刚开始统计时还没有任何序列，不记录
  if (metrics.length === 0 && prev.length === 0) return prev;
  const s = flowSummary(metrics, 'all', 'all', now);
  return [...prev, { timestamp: now, rate: s.totalRate, latencyMs: s.avgLatencyMs > 0 ? s.avgLatencyMs : null }].slice(-max);
}

/** 各设备的速率（点/秒），从高到低 */
export function rateByDevice(metrics: FlowMetric[]): { name: string; value: number }[] {
  const sum = new Map<string, number>();
  for (const m of metrics) sum.set(m.device_id, (sum.get(m.device_id) ?? 0) + (m.data_points_per_sec || 0));
  return Array.from(sum, ([name, value]) => ({ name, value: Math.round(value * 100) / 100 })).sort((a, b) => b.value - a.value);
}
