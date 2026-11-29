import { test } from 'node:test';
import assert from 'node:assert/strict';
import { appendFlowHistory, flowSummary, detectCompositeType, flowSubject, seriesKey, splitSeriesKey, appendFlowTotal, rateByDevice } from '../.test-build/dataFlow.mjs';

const m = (device, key, value, ts, rate = 1, latency = 5) => ({
  device_id: device, key, last_value: value, last_timestamp: ts, data_points_per_sec: rate, bytes_per_sec: rate * 40, latency_ms: latency,
});

test('appendFlowHistory 累积每个序列的历史', () => {
  let h = appendFlowHistory({}, [m('d1', 't', 1, '2026-11-29T00:00:00Z'), m('d1', 'gps', { latitude: 1 }, '2026-11-29T00:00:00Z')], 3);
  h = appendFlowHistory(h, [m('d1', 't', 2, '2026-11-29T00:00:01Z')], 3);
  h = appendFlowHistory(h, [m('d1', 't', 2, '2026-11-29T00:00:01Z')], 3); // 同一时间戳不重复
  h = appendFlowHistory(h, [m('d1', 't', 3, '2026-11-29T00:00:02Z'), m('d1', 't', 4, '2026-11-29T00:00:03Z')], 3);
  assert.deepEqual(h[seriesKey('d1', 't')].map((p) => p.value), [2, 3, 4]); // 最多 3 个点
  assert.equal(h[seriesKey('d1', 'gps')], undefined); // 非数值不画线
  assert.deepEqual(splitSeriesKey(seriesKey('line-1', 'temp-a')), ['line-1', 'temp-a']); // 名称含 - 也能拆开
});

test('flowSummary 汇总速率和活跃序列', () => {
  const now = Date.parse('2026-11-29T00:01:00Z');
  const list = [m('d1', 't', 1, '2026-11-29T00:00:30Z', 10, 4), m('d1', 'h', 1, '2026-11-29T00:00:59Z', 5, 0), m('d2', 't', 1, '2026-11-28T00:00:00Z', 0, 8)];
  const s = flowSummary(list, 'all', 'all', now);
  assert.equal(s.totalSeries, 3);
  assert.equal(s.activeSeries, 2);
  assert.equal(s.totalRate, 15);
  assert.equal(s.devices, 2);
  assert.equal(s.keys, 2);
  assert.equal(s.avgLatencyMs, 6); // 只平均有延迟数据的序列
  assert.equal(flowSummary(list, 'd1', 'all', now).totalSeries, 2);
  assert.equal(flowSummary(list, 'all', 't', now).totalRate, 10);
});

test('detectCompositeType 区分数组和向量', () => {
  assert.equal(detectCompositeType({ values: [1, 2], size: 2, data_type: 'float' }), 'array');
  assert.equal(detectCompositeType({ values: [1, 2], dimension: 2 }), 'vector');
  assert.equal(detectCompositeType({ values: [[1]], rows: 1, cols: 1 }), 'matrix');
  assert.equal(detectCompositeType({ values: [1], timestamps: ['t'] }), 'timeseries');
  assert.equal(detectCompositeType({ latitude: 1, longitude: 2 }), 'location');
  assert.equal(detectCompositeType({ foo: 1 }), 'object');
  assert.equal(flowSubject('d1', 'temp'), 'iot.data.d1.temp');
});

test('appendFlowTotal 只记录实测值', () => {
  const now = Date.parse('2026-11-29T00:01:00Z');
  assert.deepEqual(appendFlowTotal([], [], 2, now), []); // 还没有数据时不画点
  let h = appendFlowTotal([], [m('d1', 't', 1, '2026-11-29T00:00:59Z', 2, 4), m('d2', 't', 1, '2026-11-29T00:00:59Z', 3, 8)], 2, now);
  assert.deepEqual(h, [{ timestamp: now, rate: 5, latencyMs: 6 }]);
  h = appendFlowTotal(h, [], 2, now + 1000); // 数据停止后记录 0
  h = appendFlowTotal(h, [], 2, now + 2000);
  assert.deepEqual(h.map((p) => p.rate), [0, 0]);
  assert.deepEqual(h.map((p) => p.latencyMs), [null, null]);
});

test('rateByDevice 按设备汇总速率', () => {
  const ts = '2026-11-29T00:00:00Z';
  assert.deepEqual(rateByDevice([m('a', 't', 1, ts, 1), m('b', 't', 1, ts, 5), m('a', 'h', 1, ts, 2)]), [
    { name: 'b', value: 5 }, { name: 'a', value: 3 },
  ]);
});
