import { useEffect, useState } from 'react';
import { Alert, Button, Card, Checkbox, Popconfirm, Tag, Typography } from 'antd';
import { PlayCircleOutlined, StopOutlined } from '@ant-design/icons';
import { controlService, type DeviceSimulator } from '../../services/controlService';
import { asHttpError, errorMessage } from '../../utils/errors';
import { localTime } from './deviceDisplay';

const protocolNames: Record<DeviceSimulator['protocol'], string> = { modbus: 'Modbus TCP', mqtt: 'MQTT', http: 'HTTP' };

export default function DeviceSimulators() {
  const [instances, setInstances] = useState<DeviceSimulator[]>([]);
  const [selected, setSelected] = useState<Partial<Record<DeviceSimulator['protocol'], boolean>>>({});
  const [pending, setPending] = useState<DeviceSimulator['protocol']>();
  const [error, setError] = useState('');
  const [loadError, setLoadError] = useState('');

  useEffect(() => {
    if (pending) return;
    const abort = new AbortController();
    let timer: number;
    const load = async () => {
      try {
        const result = await controlService.simulators(abort.signal);
        if (!abort.signal.aborted) {
          setInstances(result);
          setLoadError('');
        }
      } catch (err) {
        if (!abort.signal.aborted) setLoadError(errorMessage(err, '无法读取模拟器状态'));
      } finally {
        if (!abort.signal.aborted) timer = window.setTimeout(() => void load(), 4000);
      }
    };
    void load();
    return () => { abort.abort(); window.clearTimeout(timer); };
  }, [pending]);

  const change = async (s: DeviceSimulator, action: 'start' | 'stop', startAdapter = false) => {
    setPending(s.protocol);
    setError('');
    try {
      setInstances(await controlService.changeSimulator(s.protocol, action, startAdapter));
    } catch (err) {
      const data = asHttpError(err).response?.data?.data;
      const reason = errorMessage(err, '模拟器操作失败');
      if (Array.isArray(data)) {
        const statuses = data as DeviceSimulator[];
        setInstances(statuses);
        if (statuses.some((status) => status.protocol === s.protocol && status.error && reason.includes(status.error))) return;
      }
      setError(reason);
    } finally {
      setPending(undefined);
    }
  };

  return (
    <Card size="small" loading={!instances.length && !loadError}>
      <Typography.Paragraph type="secondary">模拟器仅在网关本机监听。启动采集后，模拟数据会进入网关的数据流。</Typography.Paragraph>
      {loadError && <Alert showIcon type="error" className="device-message" message={loadError} />}
      {error && <Alert showIcon type="error" closable onClose={() => setError('')} className="device-message" message={error} />}
      <ul className="device-inventory simulator-list">
        {instances.map((s) => (
          <li key={s.protocol} className="simulator-row">
            <div>
              <Typography.Title level={5} style={{ margin: '0 0 5px' }}>{protocolNames[s.protocol]}</Typography.Title>
              <Typography.Text code>{s.address}{s.protocol === 'http' ? '/telemetry' : ''}</Typography.Text>
              {s.started_at && <Typography.Text type="secondary" className="simulator-meta">启动于 {localTime(s.started_at)}</Typography.Text>}
            </div>
            <div>
              <Tag color={s.running ? 'success' : s.error ? 'error' : 'default'}>{s.running ? '运行中' : s.error ? '启动或运行失败' : '未启动'}</Tag>
              <Typography.Text type="secondary" className="simulator-meta">{s.adapter} · {s.adapter_ready ? s.adapter_running ? s.adapter_owned ? '由模拟器启动' : '已独立运行' : '采集未启动' : '本机采集配置不可用'}</Typography.Text>
            </div>
            <div className="simulator-actions">
              {!s.running ? <>
                <Checkbox checked={s.adapter_ready && !!selected[s.protocol]}
                  disabled={!!pending || !s.adapter_ready || s.adapter_running}
                  onChange={(e) => setSelected((v) => ({ ...v, [s.protocol]: e.target.checked }))}>
                  同时启动采集
                </Checkbox>
                <Button type="primary" icon={<PlayCircleOutlined aria-hidden />} disabled={!!pending}
                  loading={pending === s.protocol} onClick={() => void change(s, 'start', s.adapter_ready && !!selected[s.protocol])}>
                  启动模拟器
                </Button>
              </> : <>
                {s.adapter_ready && !s.adapter_running && <Button disabled={!!pending} onClick={() => void change(s, 'start', true)}>启动采集</Button>}
                <Popconfirm title="停止模拟器？" description={s.adapter_owned ? '本次启动的采集实例也会停止。' : undefined}
                  okText="停止" cancelText="取消" onConfirm={() => change(s, 'stop')}>
                  <Button danger icon={<StopOutlined aria-hidden />} disabled={!!pending} loading={pending === s.protocol}>停止模拟器</Button>
                </Popconfirm>
              </>}
            </div>
            {s.error && <Typography.Text type="danger" className="simulator-error">{s.error}</Typography.Text>}
          </li>
        ))}
      </ul>
    </Card>
  );
}
