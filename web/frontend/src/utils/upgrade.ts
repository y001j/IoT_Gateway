// 商业版升级接口（/api/v1/ext/upgrade）的数据转换：后端是 snake_case，这里转成页面使用的 camelCase。
// 开源版没有这个接口（404），页面据此隐藏。

export interface StagedPackage {
  version: string;
  target: string;
  size: number;
  sha256: string;
  uploadedAt?: string;
  uploadedBy: string;
}

export interface UpgradeResult {
  phase: 'applying' | 'succeeded' | 'failed' | string;
  kind: string;
  version: string;
  previous: string;
  current: string;
  message: string;
  /** 失败后已回到原版本 */
  reverted: boolean;
  requestedBy: string;
  /** Unix 秒 */
  startedAt: number;
  finishedAt: number;
}

export interface UpgradeStatus {
  supported: boolean;
  reason: string;
  currentVersion: string;
  target: string;
  releases: string[];
  staged?: StagedPackage;
  /** 申请已提交，系统服务还没取走 */
  pending: boolean;
  last?: UpgradeResult;
  /** 授权允许使用升级功能 */
  licensed: boolean;
  licenseReason: string;
}

type Raw = Record<string, unknown>;

const obj = (v: unknown): Raw => (v && typeof v === 'object' ? (v as Raw) : {});
const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
const strList = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);

export function normalizeStaged(raw: unknown): StagedPackage | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const r = obj(raw);
  if (str(r.version) === '') return undefined;
  return {
    version: str(r.version),
    target: str(r.target),
    size: num(r.size),
    sha256: str(r.sha256),
    uploadedAt: str(r.uploaded_at) || undefined,
    uploadedBy: str(r.uploaded_by),
  };
}

export function normalizeResult(raw: unknown): UpgradeResult | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const r = obj(raw);
  if (str(r.phase) === '') return undefined;
  return {
    phase: str(r.phase),
    kind: str(r.kind),
    version: str(r.version),
    previous: str(r.previous),
    current: str(r.current),
    message: str(r.message),
    reverted: r.reverted === true,
    requestedBy: str(r.requested_by),
    startedAt: num(r.started_at),
    finishedAt: num(r.finished_at),
  };
}

export function normalizeUpgradeStatus(raw: unknown): UpgradeStatus {
  const r = obj(raw);
  return {
    supported: r.supported === true,
    reason: str(r.reason),
    currentVersion: str(r.current_version),
    target: str(r.target),
    releases: strList(r.releases),
    staged: normalizeStaged(r.staged),
    pending: r.pending === true,
    last: normalizeResult(r.last),
    licensed: r.licensed === true,
    licenseReason: str(r.license_reason),
  };
}

export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '—';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
}

export const MAX_BUNDLE_BYTES = 250 * 1024 * 1024;
export const MAX_SIGNATURE_BYTES = 64 * 1024;

interface FileInfo {
  name: string;
  size: number;
}

/** 上传前的预检（后端会完整校验）：两个文件都要有，大小合规，升级包是 .tar.gz */
export function checkUploadFiles(bundle: FileInfo | null, signature: FileInfo | null): string {
  if (!bundle) return '请选择升级包（.tar.gz）';
  if (!signature) return '请选择签名文件（.sig）';
  if (!/\.(tar\.gz|tgz)$/i.test(bundle.name)) return '升级包应为 .tar.gz 文件';
  if (bundle.size <= 0 || signature.size <= 0) return '文件是空的';
  if (bundle.size > MAX_BUNDLE_BYTES) return `升级包超过 ${MAX_BUNDLE_BYTES / 1024 / 1024} MiB 的限制`;
  if (signature.size > MAX_SIGNATURE_BYTES) return '签名文件过大，请确认选的是 .sig 文件';
  return '';
}

export type ApplyOutcome =
  | { state: 'waiting' }
  | { state: 'succeeded'; message: string }
  | { state: 'failed'; message: string };

/**
 * 判断一次升级/回退申请的结果。after 是提交申请前 status.last 的完成时间（Unix 秒，没有则为 0）：
 * 完成时间不晚于它的结果属于上一次操作，不能当作这次的。用设备自己的时间做基准，避免浏览器和设备时钟不一致。
 * 升级时网关会重启，期间接口不可达，调用方应继续轮询。
 */
export function applyOutcome(status: UpgradeStatus, kind: 'upgrade' | 'rollback', version: string, after: number): ApplyOutcome {
  const last = status.last;
  if (last && last.version === version && last.phase === 'failed' && last.finishedAt > after) {
    const tail = last.reverted ? `已自动回到 ${last.current || status.currentVersion}` : '请检查设备';
    return { state: 'failed', message: `${kind === 'upgrade' ? '升级' : '回退'}失败：${last.message || '未知原因'}（${tail}）` };
  }
  if (!status.pending && status.currentVersion === version) {
    return { state: 'succeeded', message: `${kind === 'upgrade' ? '已升级' : '已回退'}到 ${version}` };
  }
  return { state: 'waiting' };
}

const PHASE_NAMES: Record<string, string> = { applying: '执行中', succeeded: '成功', failed: '失败' };

export function phaseLabel(phase: string): string {
  return PHASE_NAMES[phase] ?? phase;
}

export function kindLabel(kind: string): string {
  return kind === 'rollback' ? '回退' : kind === 'upgrade' ? '升级' : kind || '—';
}
