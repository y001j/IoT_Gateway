import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalizeChannel, channelRequest, channelConfigTemplate, minLevelText, notificationRecords } from '../.test-build/channels.mjs';

test('normalizeChannel 读取 snake_case 字段', () => {
  const c = normalizeChannel({ id: 'c1', name: '值班', type: 'email', enabled: true, config: { password: '******' },
    min_level: 'error', notify_resolved: true, created_at: '2026-11-28T00:00:00Z' });
  assert.equal(c.minLevel, 'error');
  assert.equal(c.notifyResolved, true);
  assert.equal(c.createdAt.toISOString(), '2026-11-28T00:00:00.000Z');
  assert.equal(normalizeChannel(null).enabled, false);
  assert.equal(normalizeChannel({}).minLevel, '');
});

test('channelRequest 解析配置 JSON', () => {
  const r = channelRequest({ name: ' a ', type: 'webhook', enabled: true, minLevel: 'warning', config: '{"url":"http://x"}' });
  assert.deepEqual(r, { name: 'a', type: 'webhook', enabled: true, config: { url: 'http://x' }, min_level: 'warning', notify_resolved: false });
  assert.deepEqual(channelRequest({ name: 'a', type: 'webhook', enabled: false, config: '' }).config, {});
  assert.throws(() => channelRequest({ name: 'a', type: 'webhook', enabled: true, config: '{bad' }), /JSON/);
  assert.throws(() => channelRequest({ name: 'a', type: 'webhook', enabled: true, config: '[1]' }), /对象/);
});

test('模板、级别文本和投递记录', () => {
  assert.equal(JSON.parse(channelConfigTemplate('email')).smtp_port, 465);
  assert.equal(channelConfigTemplate('unknown'), '{}');
  assert.equal(minLevelText(''), '不自动通知');
  assert.equal(minLevelText('error'), '错误 及以上');
  const recs = notificationRecords({ notifications: [{ channel_id: 'c1', channel_name: '值班', event: 'created', success: false, error: 'HTTP 500', sent_at: '2026-11-28T00:00:00Z' }] });
  assert.equal(recs.length, 1);
  assert.equal(recs[0].channelName, '值班');
  assert.equal(recs[0].success, false);
  assert.deepEqual(notificationRecords({}), []);
  assert.deepEqual(notificationRecords(null), []);
});
