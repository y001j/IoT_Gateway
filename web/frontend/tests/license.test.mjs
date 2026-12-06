import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalizeLicenseStatus, normalizeLicenseResult, featureLabel, sourceLabel, daysUntilExpiry, cleanLicenseInput } from '../.test-build/license.mjs';

test('normalizeLicenseStatus 转换 snake_case 字段', () => {
  const s = normalizeLicenseStatus({
    mode: 'commercial', licensed: true, id: 'LIC-1', customer: '某工厂', edition: 'commercial', features: ['video', 'dlt645'],
    issued_at: '2026-12-01T00:00:00Z', expires_at: '2027-12-01T00:00:00Z', machine_bound: true, source: 'file',
    machine_code: 'AAAA-BBBB', file: '/data/license.key', overridden: false, known_features: ['video', 'dlt645'],
  });
  assert.equal(s.machineCode, 'AAAA-BBBB');
  assert.equal(s.expiresAt, '2027-12-01T00:00:00Z');
  assert.equal(s.machineBound, true);
  assert.deepEqual(s.knownFeatures, ['video', 'dlt645']);
  assert.equal(s.licensed, true);
});

test('normalizeLicenseStatus 容忍缺失和异常输入', () => {
  for (const raw of [undefined, null, 'x', {}, { features: 'video', known_features: [1, 'a'] }]) {
    const s = normalizeLicenseStatus(raw);
    assert.equal(s.mode, 'community');
    assert.equal(s.licensed, false);
    assert.ok(Array.isArray(s.features));
  }
  assert.deepEqual(normalizeLicenseStatus({ known_features: [1, 'a'] }).knownFeatures, ['a']);
  assert.equal(normalizeLicenseStatus({}).expiresAt, undefined);
});

test('normalizeLicenseResult', () => {
  const r = normalizeLicenseResult({ status: { licensed: true }, effective: true, replaced: 'OLD', notes: ['a', 3] });
  assert.equal(r.status.licensed, true);
  assert.equal(r.effective, true);
  assert.equal(r.replaced, 'OLD');
  assert.deepEqual(r.notes, ['a']);
  assert.equal(normalizeLicenseResult(null).effective, false);
});

test('功能和来源的显示名', () => {
  assert.equal(featureLabel('video'), '视频推流');
  assert.equal(featureLabel('dlt645'), 'DL/T 645 电能表');
  assert.equal(featureLabel('s7'), '西门子 S7');
  assert.equal(featureLabel('upgrade'), '在线升级');
  assert.equal(featureLabel('future'), 'future');
  assert.match(sourceLabel('env'), /MAIEN_LICENSE/);
  assert.equal(sourceLabel('other'), 'other');
});

test('daysUntilExpiry', () => {
  const now = new Date('2026-12-06T00:00:00Z');
  assert.equal(daysUntilExpiry(undefined, now), undefined);
  assert.equal(daysUntilExpiry('bad', now), undefined);
  assert.equal(daysUntilExpiry('2026-12-16T00:00:00Z', now), 10);
  assert.equal(daysUntilExpiry('2026-12-05T12:00:00Z', now), -1);
});

test('cleanLicenseInput 去掉空白并预检格式', () => {
  assert.deepEqual(cleanLicenseInput(' MAIEN1.abc\n.def \r\n'), { ok: true, token: 'MAIEN1.abc.def' });
  assert.equal(cleanLicenseInput('  ').ok, false);
  assert.equal(cleanLicenseInput('hello').ok, false);
  assert.equal(cleanLicenseInput('MAIEN1.abc').ok, false);
});
