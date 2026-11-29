import { test } from 'node:test';
import assert from 'node:assert/strict';
import { resourceUsage, clampPercent, usageStatus, formatUpdatedAt, percentFormat } from '../.test-build/systemMetrics.mjs';

test('resourceUsage 使用整机内存使用率', () => {
  const r = resourceUsage({
    cpu_usage_percent: 94.4, system_memory_percent: 81.57, system_memory_used_bytes: 21e9, system_memory_total_bytes: 25.7e9,
    disk_usage_percent: 86.6, disk_used_bytes: 400e9, disk_total_bytes: 460e9,
    network_in_bytes: 252e9, network_in_bytes_per_sec: -5,
  });
  assert.equal(r.memory, 81.57);
  assert.equal(r.cpu, 94.4);
  assert.equal(r.diskTotal, 460e9);
  assert.equal(r.netInRate, 0); // 负速率按 0
  // 只有字节数时按 used/total 计算
  assert.equal(Math.round(resourceUsage({ system_memory_used_bytes: 1, system_memory_total_bytes: 4 }).memory), 25);
  assert.equal(resourceUsage(null), null);
  assert.equal(resourceUsage({}).memory, 0);
});

test('百分比、阈值和更新时间', () => {
  assert.equal(clampPercent(120), 100);
  assert.equal(clampPercent(-1), 0);
  assert.equal(clampPercent(NaN), 0);
  assert.equal(usageStatus(86, 85), 'exception');
  assert.equal(usageStatus(85, 85), 'normal');
  assert.equal(formatUpdatedAt(''), '-');
  assert.equal(formatUpdatedAt('0001-01-01T00:00:00Z'), '-');
  assert.match(formatUpdatedAt('2026-11-29T05:02:16Z'), /^\d{2}:\d{2}:\d{2}$/);
});

test('percentFormat：超过阈值时进度条也显示数字（antd 的 exception 状态默认显示 ✕ 图标）', () => {
  assert.equal(percentFormat(94.4), '94%');
  assert.equal(percentFormat(undefined), '0%');
});
