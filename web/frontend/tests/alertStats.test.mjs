import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalizeAlertStats } from '../.test-build/alertStats.mjs';

test('normalizeAlertStats 读取后端 snake_case 字段', () => {
  const s = normalizeAlertStats({
    total: 5, active: 3, acknowledged: 1, resolved: 1,
    by_level: { warning: 2, critical: 3 },
    by_source: { 'rule-engine': 4, manual: 1 },
    recent_trends: [{ date: '2026-11-27T00:00:00Z', count: 5 }],
  });
  assert.equal(s.total, 5);
  assert.deepEqual(s.byLevel, { warning: 2, critical: 3 });
  assert.deepEqual(s.bySource, { 'rule-engine': 4, manual: 1 });
  assert.equal(s.recentTrends.length, 1);
  assert.ok(s.recentTrends[0].date instanceof Date);
});

test('normalizeAlertStats 处理空值', () => {
  const s = normalizeAlertStats(null);
  assert.equal(s.total, 0);
  assert.deepEqual(s.byLevel, {});
  assert.deepEqual(s.recentTrends, []);
  assert.deepEqual(normalizeAlertStats({ by_level: null }).byLevel, {});
});

test('alertTarget 从 data 中取规则告警的设备和键', async () => {
  const { alertTarget } = await import('../.test-build/alertStats.mjs');
  assert.deepEqual(alertTarget({ data: { device_id: 'd1', key: 'temp', value: 0 } }), { device_id: 'd1', key: 'temp', value: 0 });
  assert.equal(alertTarget({ device_id: 'top', data: { device_id: 'd1' } }).device_id, 'top');
  assert.equal(alertTarget({}).device_id, undefined);
});
