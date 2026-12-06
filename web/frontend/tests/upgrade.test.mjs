import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalizeUpgradeStatus, normalizeStaged, normalizeResult, formatSize, checkUploadFiles, applyOutcome, phaseLabel, kindLabel } from '../.test-build/upgrade.mjs';

test('normalizeUpgradeStatus 转换 snake_case 字段', () => {
  const s = normalizeUpgradeStatus({
    supported: true, current_version: '1.0.0', target: 'linux-arm64', releases: ['0.9.0', '1.0.0'], pending: true,
    staged: { version: '1.1.0', target: 'linux-arm64', size: 1024, sha256: 'ab', uploaded_at: '2026-12-07T00:00:00Z', uploaded_by: 'admin' },
    last: { phase: 'failed', kind: 'upgrade', version: '1.1.0', current: '1.0.0', reverted: true, requested_by: 'admin', started_at: 5, finished_at: 9, message: 'x' },
    licensed: true, license_reason: '',
  });
  assert.equal(s.currentVersion, '1.0.0');
  assert.deepEqual(s.releases, ['0.9.0', '1.0.0']);
  assert.equal(s.staged.uploadedBy, 'admin');
  assert.equal(s.staged.uploadedAt, '2026-12-07T00:00:00Z');
  assert.equal(s.last.finishedAt, 9);
  assert.equal(s.last.reverted, true);
  assert.equal(s.pending, true);
  assert.equal(s.licensed, true);
});

test('normalizeUpgradeStatus 容忍缺失和异常输入', () => {
  for (const raw of [undefined, null, 'x', {}, { releases: 'a', staged: 'x', last: 3 }]) {
    const s = normalizeUpgradeStatus(raw);
    assert.equal(s.supported, false);
    assert.equal(s.licensed, false);
    assert.deepEqual(s.releases, []);
    assert.equal(s.staged, undefined);
    assert.equal(s.last, undefined);
  }
  assert.deepEqual(normalizeUpgradeStatus({ releases: [1, '1.0.0'] }).releases, ['1.0.0']);
  assert.equal(normalizeStaged({ size: 1 }), undefined);
  assert.equal(normalizeResult({ version: '1' }), undefined);
});

test('formatSize', () => {
  assert.equal(formatSize(512), '512 B');
  assert.equal(formatSize(2048), '2.0 KiB');
  assert.equal(formatSize(5 * 1024 * 1024), '5.0 MiB');
  assert.equal(formatSize(-1), '—');
  assert.equal(formatSize(NaN), '—');
});

test('checkUploadFiles 预检', () => {
  const ok = { name: 'maien-gateway-1.1.0-linux-arm64.tar.gz', size: 1000 };
  const sig = { name: 'x.sig', size: 256 };
  assert.equal(checkUploadFiles(ok, sig), '');
  assert.match(checkUploadFiles(null, sig), /升级包/);
  assert.match(checkUploadFiles(ok, null), /签名/);
  assert.match(checkUploadFiles({ name: 'a.zip', size: 1 }, sig), /tar\.gz/);
  assert.equal(checkUploadFiles({ name: 'a.TGZ', size: 1 }, sig), '');
  assert.match(checkUploadFiles({ name: 'a.tar.gz', size: 0 }, sig), /空/);
  assert.match(checkUploadFiles({ name: 'a.tar.gz', size: 251 * 1024 * 1024 }, sig), /250/);
  assert.match(checkUploadFiles(ok, { name: 'a.sig', size: 70 * 1024 }), /签名文件过大/);
});

const base = { supported: true, reason: '', currentVersion: '1.0.0', target: '', releases: [], pending: false, licensed: true, licenseReason: '' };

test('applyOutcome：等待、成功、失败', () => {
  // 申请还没被取走，或网关还是旧版本：继续等
  assert.equal(applyOutcome({ ...base, pending: true }, 'upgrade', '1.1.0', 100).state, 'waiting');
  assert.equal(applyOutcome(base, 'upgrade', '1.1.0', 100).state, 'waiting');
  // 当前版本变成目标版本
  assert.equal(applyOutcome({ ...base, currentVersion: '1.1.0' }, 'upgrade', '1.1.0', 100).state, 'succeeded');
  assert.match(applyOutcome({ ...base, currentVersion: '0.9.0' }, 'rollback', '0.9.0', 100).message, /已回退/);
  // 失败并已回滚
  const failed = { phase: 'failed', kind: 'upgrade', version: '1.1.0', current: '1.0.0', message: '健康检查超时', reverted: true, previous: '', requestedBy: '', startedAt: 101, finishedAt: 120 };
  const r = applyOutcome({ ...base, last: failed }, 'upgrade', '1.1.0', 100);
  assert.equal(r.state, 'failed');
  assert.match(r.message, /健康检查超时/);
  assert.match(r.message, /已自动回到 1\.0\.0/);
});

test('applyOutcome：上一次操作遗留的结果不算这次的', () => {
  const old = { phase: 'failed', kind: 'upgrade', version: '1.1.0', current: '1.0.0', message: 'old', reverted: true, previous: '', requestedBy: '', startedAt: 1, finishedAt: 50 };
  assert.equal(applyOutcome({ ...base, last: old }, 'upgrade', '1.1.0', 100).state, 'waiting');
  // 版本不同的失败结果也不算
  const other = { ...old, version: '9.9.9', finishedAt: 200 };
  assert.equal(applyOutcome({ ...base, last: other }, 'upgrade', '1.1.0', 100).state, 'waiting');
});

test('phaseLabel / kindLabel', () => {
  assert.equal(phaseLabel('applying'), '执行中');
  assert.equal(phaseLabel('succeeded'), '成功');
  assert.equal(phaseLabel('failed'), '失败');
  assert.equal(phaseLabel('x'), 'x');
  assert.equal(kindLabel('rollback'), '回退');
  assert.equal(kindLabel('upgrade'), '升级');
  assert.equal(kindLabel(''), '—');
});
