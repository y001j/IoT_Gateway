import { useEffect, useState } from 'react';
import { Alert, Button, Card, DatePicker, Empty, Input, Select, Space, Table, Tag, Typography } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import type { Dayjs } from 'dayjs';
import { controlService, type ControlRecord, type DeviceIdentity } from '../../services/controlService';
import { errorMessage } from '../../utils/errors';

// 写入记录是审计依据，保留原值，不做小数位处理
const exactValue = (v: unknown) => (v !== null && typeof v === 'object' ? JSON.stringify(v) : String(v ?? ''));
import { commandStates, localTime, sources } from './deviceDisplay';

const columns: ColumnsType<ControlRecord> = [
  { title: '操作', width: 182, render: (_, r) => <Space direction="vertical" size={0}><strong>#{r.id}</strong><span>{localTime(r.started_at)}</span></Space> },
  { title: '目标点位', width: 180, render: (_, r) => <Space direction="vertical" size={0}>
    <strong>{r.device_id} / {r.key}</strong><Typography.Text type="secondary">{r.adapter || '未确定适配器'}</Typography.Text>
  </Space> },
  { title: '来源', width: 120, render: (_, r) => <Space direction="vertical" size={0}>
    <span>{sources[r.actor.source] ?? r.actor.source}</span>
    <Typography.Text type="secondary">{r.actor.username || r.actor.rule_name || r.actor.rule_id}</Typography.Text>
  </Space> },
  { title: '请求值', width: 110, render: (_, r) => <span className="device-value">{r.value_text ?? (r.value === '' ? '（空字符串）' : exactValue(r.value) || '—')}</span> },
  { title: '结果', width: 235, render: (_, r) => <Space direction="vertical" size={2}>
    <Tag color={commandStates[r.status].color}>{commandStates[r.status].label}</Tag>
    {r.read_at && <Typography.Text type="secondary">读回 {exactValue(r.read_value) || '—'} · {localTime(r.read_at)}</Typography.Text>}
    {(r.error || r.detail) && <Typography.Text type="secondary">{[r.error, r.detail].filter(Boolean).join('。')}</Typography.Text>}
  </Space> },
];

export default function ControlRecords({ target, isAdmin }: { target?: DeviceIdentity; isAdmin: boolean }) {
  const [rows, setRows] = useState<ControlRecord[]>([]);
  const [more, setMore] = useState(false);
  const [page, setPage] = useState(1);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [adapter, setAdapter] = useState('');
  const [device, setDevice] = useState('');
  const [source, setSource] = useState<string>();
  const [range, setRange] = useState<[Dayjs | null, Dayjs | null] | null>(null);
  const targetAdapter = target?.adapter;
  const targetDevice = target?.device_id;

  useEffect(() => {
    const abort = new AbortController();
    setLoading(true);
    setError('');
    controlService.records({
      adapter: targetAdapter ?? (adapter || undefined),
      device_id: targetDevice ?? (device || undefined),
      source,
      from: range?.[0]?.toISOString(),
      to: range?.[1]?.toISOString(),
      page,
      page_size: 20,
    }, abort.signal).then((data) => {
      if (abort.signal.aborted) return;
      setRows(data.items);
      setMore(data.has_more);
    }).catch((err: unknown) => {
      if (abort.signal.aborted) return;
      setError(errorMessage(err, '加载控制记录失败'));
      setRows([]);
      setMore(false);
    }).finally(() => {
      if (!abort.signal.aborted) setLoading(false);
    });
    return () => abort.abort();
  }, [targetAdapter, targetDevice, adapter, device, source, range, page, revision]);

  return (
    <Card size="small" className="device-records">
      <div className="device-filters">
        {!target && <>
          <Input.Search placeholder="按适配器实例筛选" aria-label="按适配器实例筛选" allowClear
            onSearch={(v) => { setAdapter(v.trim()); setPage(1); }} />
          <Input.Search placeholder="按设备 ID 筛选" aria-label="按设备 ID 筛选" allowClear
            onSearch={(v) => { setDevice(v.trim()); setPage(1); }} />
        </>}
        {isAdmin && <Select placeholder="全部来源" aria-label="按控制来源筛选" allowClear
          options={Object.entries(sources).map(([value, label]) => ({ value, label }))}
          value={source} onChange={(v) => { setSource(v); setPage(1); }} />}
        <DatePicker.RangePicker showTime allowEmpty={[true, true]} onChange={(value) => { setRange(value); setPage(1); }} />
        <Button icon={<ReloadOutlined />} onClick={() => setRevision((v) => v + 1)} loading={loading}>刷新</Button>
      </div>
      {!isAdmin && <Typography.Paragraph type="secondary">显示此账号提交的 Web 控制记录。</Typography.Paragraph>}
      {error && <Alert className="device-message" showIcon type="error" message={error} />}
      <Table rowKey="id" columns={columns} dataSource={rows} loading={loading} scroll={{ x: 827 }}
        size="small" pagination={false} locale={{ emptyText: <Empty description="没有符合条件的控制记录" /> }} />
      <div className="device-pagination">
        <Button onClick={() => setPage((v) => v - 1)} disabled={page === 1 || loading}>上一页</Button>
        <Typography.Text>第 {page} 页</Typography.Text>
        <Button onClick={() => setPage((v) => v + 1)} disabled={!more || loading}>下一页</Button>
      </div>
    </Card>
  );
}
