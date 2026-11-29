import { test } from 'node:test';
import assert from 'node:assert/strict';
import { healthText, healthColor, componentName } from '../.test-build/health.mjs';

test('健康状态的文字和颜色', () => {
  assert.equal(healthText('degraded'), '降级');
  assert.equal(healthColor('healthy'), 'success'); // 以前只认 pass，healthy 显示成红色
  assert.equal(healthColor('pass'), 'success');
  assert.equal(healthText(''), '未知');
  assert.equal(healthColor('whatever'), 'default');
  assert.equal(componentName('rule_engine'), '规则引擎');
  assert.equal(componentName('custom'), 'custom');
});
