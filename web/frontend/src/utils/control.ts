// 设备控制（写入）的纯函数：值的解析校验和范围显示

export type WritableDataType = 'bool' | 'int' | 'float' | 'string';

export interface WritablePoint {
  adapter: string;
  device_id: string;
  key: string;
  data_type: WritableDataType;
  min?: number;
  max?: number;
  description?: string;
}

/** 数据点的唯一标识（同名数据点可能属于不同的适配器） */
export function pointId(p: Pick<WritablePoint, 'adapter' | 'device_id' | 'key'>): string {
  return JSON.stringify([p.adapter, p.device_id, p.key]);
}

/** 范围显示：[min, max]、≥ min、≤ max，未配置时为空 */
export function formatRange(p: Pick<WritablePoint, 'min' | 'max'>): string {
  const hasMin = typeof p.min === 'number';
  const hasMax = typeof p.max === 'number';
  if (hasMin && hasMax) return `${p.min} ~ ${p.max}`;
  if (hasMin) return `≥ ${p.min}`;
  if (hasMax) return `≤ ${p.max}`;
  return '';
}

export type ParsedValue = { ok: true; value: boolean | number | string } | { ok: false; error: string };

/** 校验并转换输入值；后端还会再校验一次（数据类型范围、换算后的整数范围等） */
export function parseWriteValue(p: Pick<WritablePoint, 'min' | 'max'> & { data_type: string }, input: unknown): ParsedValue {
  if (input === undefined || input === null || (p.data_type !== 'string' && String(input).trim() === '')) return { ok: false, error: '请输入要写入的值' };
  switch (p.data_type) {
    case 'bool':
      if (typeof input === 'boolean') return { ok: true, value: input };
      return { ok: false, error: '开关量只能是开或关' };
    case 'string':
      return { ok: true, value: String(input) };
    case 'int':
    case 'float': {
      const n = typeof input === 'number' ? input : Number(String(input).trim());
      if (!Number.isFinite(n)) return { ok: false, error: '请输入数值' };
      if (p.data_type === 'int' && !Number.isInteger(n)) return { ok: false, error: '请输入整数' };
      if (typeof p.min === 'number' && n < p.min) return { ok: false, error: `不能小于 ${p.min}` };
      if (typeof p.max === 'number' && n > p.max) return { ok: false, error: `不能大于 ${p.max}` };
      if (p.data_type === 'int' && !Number.isSafeInteger(n)) {
        const exact = typeof input === 'string' ? input.trim() : '';
        if (!/^[+-]?\d+$/.test(exact)) return { ok: false, error: '请以十进制输入大整数' };
        return { ok: true, value: exact };
      }
      return { ok: true, value: n };
    }
    default:
      return { ok: false, error: '不支持的数据类型' };
  }
}

/** 确认框中显示的值 */
export function describeValue(p: { data_type: string }, value: boolean | number | string): string {
  if (p.data_type === 'bool') return value ? '开（true）' : '关（false）';
  if (p.data_type === 'string') return `"${value}"`;
  return String(value);
}

/** 只有 operator 和 admin 可以写入 */
export function canWrite(role: string | undefined | null): boolean {
  return role === 'admin' || role === 'administrator' || role === 'operator';
}

// ---- 规则引擎写入动作的配置 ----

export type WriteValueSource = 'value' | 'expression' | 'point';

type Config = Record<string, unknown>;

/** 写入动作当前使用的值来源（value、value_expression、value_from_point 三选一） */
export function writeValueSource(config: Config): WriteValueSource {
  if (config.value_from_point === true) return 'point';
  if (typeof config.value_expression === 'string' && config.value_expression !== '') return 'expression';
  return 'value';
}

/** 切换值来源：删除其他来源的字段，避免后端校验"只能配置一个" */
export function setWriteValueSource(config: Config, source: WriteValueSource): Config {
  const next: Config = { ...config };
  delete next.value;
  delete next.value_expression;
  delete next.value_from_point;
  if (source === 'value') next.value = config.value ?? true;
  if (source === 'expression') next.value_expression = typeof config.value_expression === 'string' && config.value_expression ? config.value_expression : 'value';
  if (source === 'point') next.value_from_point = true;
  return next;
}

export type LiteralKind = 'bool' | 'number' | 'string';

/** 固定值的类型（决定用开关、数字框还是文本框编辑） */
export function literalKind(v: unknown): LiteralKind {
  if (typeof v === 'boolean') return 'bool';
  if (typeof v === 'number') return 'number';
  return 'string';
}

/** 切换固定值类型时给出该类型的默认值 */
export function defaultLiteral(kind: LiteralKind): boolean | number | string {
  if (kind === 'bool') return true;
  if (kind === 'number') return 0;
  return '';
}

/** 设置或清除恢复值（规则不满足时写入） */
export function setResetValue(config: Config, value: unknown): Config {
  const next: Config = { ...config };
  if (value === undefined) delete next.reset_value;
  else next.reset_value = value;
  return next;
}
