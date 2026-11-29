import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseWriteValue, formatRange, describeValue, canWrite, pointId } from '../.test-build/control.mjs';

test('parseWriteValue 按类型校验', () => {
  assert.deepEqual(parseWriteValue({ data_type: 'bool' }, true), { ok: true, value: true });
  assert.equal(parseWriteValue({ data_type: 'bool' }, 1).ok, false);
  assert.deepEqual(parseWriteValue({ data_type: 'int' }, '42'), { ok: true, value: 42 });
  assert.equal(parseWriteValue({ data_type: 'int' }, 1.5).ok, false);
  assert.deepEqual(parseWriteValue({ data_type: 'float' }, 1.5), { ok: true, value: 1.5 });
  assert.equal(parseWriteValue({ data_type: 'float' }, 'abc').ok, false);
  assert.equal(parseWriteValue({ data_type: 'float' }, '').ok, false);
  assert.equal(parseWriteValue({ data_type: 'float' }, undefined).ok, false);
  assert.deepEqual(parseWriteValue({ data_type: 'string' }, 'PM2200'), { ok: true, value: 'PM2200' });
});

test('parseWriteValue 检查范围', () => {
  const p = { data_type: 'float', min: 0, max: 100 };
  assert.equal(parseWriteValue(p, 100).ok, true);
  assert.equal(parseWriteValue(p, 0).ok, true);
  const hi = parseWriteValue(p, 100.1);
  assert.equal(hi.ok, false);
  assert.match(hi.error, /不能大于 100/);
  assert.match(parseWriteValue(p, -1).error, /不能小于 0/);
});

test('formatRange 和 describeValue', () => {
  assert.equal(formatRange({ min: 0, max: 10 }), '0 ~ 10');
  assert.equal(formatRange({ min: 5 }), '≥ 5');
  assert.equal(formatRange({ max: 5 }), '≤ 5');
  assert.equal(formatRange({}), '');
  assert.equal(describeValue({ data_type: 'bool' }, false), '关（false）');
  assert.equal(describeValue({ data_type: 'string' }, 'a'), '"a"');
  assert.equal(describeValue({ data_type: 'int' }, 3), '3');
});

test('canWrite 只允许 operator 和 admin', () => {
  assert.equal(canWrite('operator'), true);
  assert.equal(canWrite('admin'), true);
  assert.equal(canWrite('viewer'), false);
  assert.equal(canWrite(undefined), false);
  assert.notEqual(pointId({ adapter: 'a', device_id: 'd', key: 'k' }), pointId({ adapter: 'b', device_id: 'd', key: 'k' }));
});

import { writeValueSource, setWriteValueSource, literalKind, defaultLiteral, setResetValue } from '../.test-build/control.mjs';

test('写入动作的值来源互斥', () => {
  assert.equal(writeValueSource({ value: 1 }), 'value');
  assert.equal(writeValueSource({ value_expression: 'value*2' }), 'expression');
  assert.equal(writeValueSource({ value_expression: '' }), 'value');
  assert.equal(writeValueSource({ value_from_point: true }), 'point');

  const base = { device_id: 'fan', key: 'on', value: false, throttle: '5s' };
  const e = setWriteValueSource(base, 'expression');
  assert.deepEqual(e, { device_id: 'fan', key: 'on', throttle: '5s', value_expression: 'value' });
  const p = setWriteValueSource(e, 'point');
  assert.deepEqual(p, { device_id: 'fan', key: 'on', throttle: '5s', value_from_point: true });
  const v = setWriteValueSource(p, 'value');
  assert.equal(v.value, true);
  assert.equal('value_from_point' in v, false);
  // 原来的固定值保留
  assert.equal(setWriteValueSource(base, 'value').value, false);
});

test('固定值类型和恢复值', () => {
  assert.equal(literalKind(true), 'bool');
  assert.equal(literalKind(3.5), 'number');
  assert.equal(literalKind('a'), 'string');
  assert.equal(literalKind(undefined), 'string');
  assert.equal(defaultLiteral('bool'), true);
  assert.equal(defaultLiteral('number'), 0);
  assert.deepEqual(setResetValue({ a: 1 }, false), { a: 1, reset_value: false });
  assert.deepEqual(setResetValue({ a: 1, reset_value: false }, undefined), { a: 1 });
});

test('明确选择开关值并保留 64 位整数原文', () => {
  assert.equal(parseWriteValue({ data_type: 'bool' }, undefined).ok, false);
  assert.deepEqual(parseWriteValue({ data_type: 'bool' }, false), { ok: true, value: false });
  assert.deepEqual(parseWriteValue({ data_type: 'int' }, '18446744073709551615'), {
    ok: true, value: '18446744073709551615',
  });
  assert.deepEqual(parseWriteValue({ data_type: 'string' }, ''), { ok: true, value: '' });
});

test('点位身份不会因设备 ID 或点位名含有分隔符而冲突', () => {
  assert.notEqual(
    pointId({ adapter: 'a', device_id: 'line\u001f1', key: 'temp' }),
    pointId({ adapter: 'a', device_id: 'line', key: '1\u001ftemp' }),
  );
});
