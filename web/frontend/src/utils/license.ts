// 商业版授权接口（/api/v1/ext/license）的数据转换：后端是 snake_case，这里转成页面使用的 camelCase。
// 开源版没有这个接口（404），页面据此隐藏。

export interface LicenseStatus {
  mode: 'commercial' | 'community';
  licensed: boolean;
  id: string;
  customer: string;
  edition: string;
  features: string[];
  issuedAt?: string;
  expiresAt?: string;
  machineBound: boolean;
  source: string;
  error: string;
  machineCode: string;
  file: string;
  /** 授权码来自环境变量或配置，导入的授权码不会生效 */
  overridden: boolean;
  knownFeatures: string[];
}

export interface LicenseResult {
  status: LicenseStatus;
  effective: boolean;
  replaced: string;
  notes: string[];
}

type Raw = Record<string, unknown>;

const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const strList = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
const optStr = (v: unknown): string | undefined => (typeof v === 'string' && v !== '' ? v : undefined);

export function normalizeLicenseStatus(raw: unknown): LicenseStatus {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Raw;
  return {
    mode: r.mode === 'commercial' ? 'commercial' : 'community',
    licensed: r.licensed === true,
    id: str(r.id),
    customer: str(r.customer),
    edition: str(r.edition),
    features: strList(r.features),
    issuedAt: optStr(r.issued_at),
    expiresAt: optStr(r.expires_at),
    machineBound: r.machine_bound === true,
    source: str(r.source),
    error: str(r.error),
    machineCode: str(r.machine_code),
    file: str(r.file),
    overridden: r.overridden === true,
    knownFeatures: strList(r.known_features),
  };
}

export function normalizeLicenseResult(raw: unknown): LicenseResult {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Raw;
  return {
    status: normalizeLicenseStatus(r.status),
    effective: r.effective === true,
    replaced: str(r.replaced),
    notes: strList(r.notes),
  };
}

const FEATURE_NAMES: Record<string, string> = { video: '视频推流', dlt645: 'DL/T 645 电能表', s7: '西门子 S7', upgrade: '在线升级' };

/** 功能的显示名；不认识的功能（新版本签发的）显示原名 */
export function featureLabel(feature: string): string {
  return FEATURE_NAMES[feature] ?? feature;
}

const SOURCE_NAMES: Record<string, string> = { env: '环境变量 MAIEN_LICENSE', config: '配置 license.key', file: '授权文件' };

export function sourceLabel(source: string): string {
  return SOURCE_NAMES[source] ?? source;
}

/** 距到期的整天数（已到期为负数）；永久授权或时间无效时为 undefined */
export function daysUntilExpiry(expiresAt: string | undefined, now: Date = new Date()): number | undefined {
  if (!expiresAt) return undefined;
  const t = Date.parse(expiresAt);
  if (Number.isNaN(t)) return undefined;
  return Math.floor((t - now.getTime()) / 86_400_000);
}

/** 授权码输入的预检（后端会再完整校验）：去掉复制时带入的空白，检查前缀 */
export function cleanLicenseInput(input: string): { ok: true; token: string } | { ok: false; error: string } {
  const token = input.replace(/\s+/g, '');
  if (token === '') return { ok: false, error: '请粘贴授权码' };
  if (!token.startsWith('MAIEN1.') || token.split('.').length !== 3) return { ok: false, error: '授权码格式不对，应以 MAIEN1. 开头' };
  return { ok: true, token };
}
