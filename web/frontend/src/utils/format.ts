/**
 * 纯函数形式的格式化工具（不依赖 React / antd，可在 Node 中直接单元测试）。
 * 测试：npm test（见 scripts/run-unit-tests.mjs 与 tests/*.test.mjs）
 */

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB'];

/** 格式化运行时间（秒） */
// 把 Go 的时长字符串（如 "1h6m42.14s"）换算成秒；无法解析时返回 0
export function parseGoDuration(text: string): number {
  const units: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 1e-3, 'µs': 1e-6, us: 1e-6, ns: 1e-9 };
  let total = 0;
  for (const match of (text || '').matchAll(/(\d+(?:\.\d+)?)(h|ms|µs|us|ns|m|s)/g)) {
    total += Number(match[1]) * units[match[2]];
  }
  return total;
}

// 经纬度的字段名、数据键或曲线名（flat、salon 这类不算）
const COORDINATE = /((^|[._\s-])(lat|lng|lon|latitude|longitude)|纬度|经度)$/i;

// 界面上的数值最多保留 2 位小数，经纬度 6 位（只影响显示）；整数原样保留，不补零
export function roundValue(n: number, name = ''): number {
  if (!Number.isFinite(n) || Number.isInteger(n)) return n;
  const scale = COORDINATE.test(name) ? 1e6 : 100;
  return Math.round(n * scale) / scale + 0; // + 0 把 -0 变成 0
}

// JSON.stringify 的 replacer：嵌套对象里的数值同样处理
export function roundReplacer(key: string, v: unknown): unknown {
  return typeof v === 'number' ? roundValue(v, key) : v;
}

// name 是单个数值对应的数据键，用来识别经纬度
export function formatValue(value: unknown, name = ''): string {
  return JSON.stringify(value, (key, v) => roundReplacer(key || name, v)) ?? '';
}

export function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) {
    seconds = 0;
  }
  if (seconds < 60) {
    return `${Math.floor(seconds)}秒`;
  }
  if (seconds < 3600) {
    return `${Math.floor(seconds / 60)}分钟`;
  }
  if (seconds < 86400) {
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    return `${hours}小时${minutes}分钟`;
  }
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  return `${days}天${hours}小时`;
}

/**
 * 格式化字节数。
 * 以前小于 1 的值会得到负数下标（返回 "NaN undefined"），超过 TB 的值单位为 undefined。
 */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  const k = 1024;
  let i = Math.floor(Math.log(bytes) / Math.log(k));
  i = Math.max(0, Math.min(i, BYTE_UNITS.length - 1));
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${BYTE_UNITS[i]}`;
}

/** 格式化数字（K / M 缩写） */
export function formatNumber(num: number, decimals: number = 1): string {
  if (!Number.isFinite(num)) {
    return '0';
  }
  const abs = Math.abs(num);
  if (abs >= 1000000) {
    return `${(num / 1000000).toFixed(decimals)}M`;
  }
  if (abs >= 1000) {
    return `${(num / 1000).toFixed(decimals)}K`;
  }
  return num.toFixed(decimals);
}

/** 格式化延迟（毫秒） */
export function formatLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) {
    ms = 0;
  }
  if (ms < 1) {
    return `${(ms * 1000).toFixed(0)}μs`;
  }
  if (ms < 1000) {
    return `${ms.toFixed(1)}ms`;
  }
  return `${(ms / 1000).toFixed(2)}s`;
}
