import { useEffect, useState } from 'react';
import { Alert, Form, Input, Modal, Select, Typography } from 'antd';
import { controlService, type DeviceDetail, type DeviceIdentity, type DeviceMetadata } from '../../services/controlService';
import { errorMessage } from '../../utils/errors';
import DeviceMetadataFields from './DeviceMetadataFields';
import { protocolLabels } from './deviceDisplay';

export default function AddDeviceModal({ onClose, onAdded }: { onClose: () => void; onAdded: (device: DeviceDetail) => void }) {
  const [form] = Form.useForm<DeviceIdentity & DeviceMetadata>();
  const [adapters, setAdapters] = useState<{ name: string; protocol: string }[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    const abort = new AbortController();
    controlService.deviceAdapters(abort.signal)
      .then((items) => { if (!abort.signal.aborted) setAdapters(items); })
      .catch((err: unknown) => { if (!abort.signal.aborted) setError(errorMessage(err, '读取南向适配器失败')); })
      .finally(() => { if (!abort.signal.aborted) setLoading(false); });
    return () => abort.abort();
  }, []);

  const save = async (values: DeviceIdentity & DeviceMetadata) => {
    setSaving(true);
    setError('');
    try {
      onAdded(await controlService.addDevice({ ...values, device_id: values.device_id.trim() }));
    } catch (err) {
      setError(errorMessage(err, '新增设备失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal open title="新增设备" width={620} onCancel={onClose} maskClosable={false}
      closable={!saving} keyboard={!saving} cancelButtonProps={{ disabled: saving }}
      okText="新增" cancelText="取消" okButtonProps={{ disabled: !adapters.length }} confirmLoading={saving} onOk={() => form.submit()}>
      <Typography.Paragraph type="secondary">选择采集该设备的南向适配器。采集地址和点位可在插件管理中配置。</Typography.Paragraph>
      {error && <Alert showIcon type="error" className="device-message" message={error} />}
      {!loading && !error && !adapters.length && <Alert showIcon type="info" className="device-message" message="请先在插件管理中新增南向适配器。" />}
      <Form form={form} layout="vertical" disabled={saving} onFinish={(v) => void save(v)}>
        <Form.Item name="adapter" label="南向适配器" rules={[{ required: true, message: '请选择南向适配器' }]}>
          <Select loading={loading} showSearch optionFilterProp="label" placeholder="选择适配器实例"
            options={adapters.map(({ name, protocol }) => ({ value: name, label: `${name}（${protocolLabels[protocol] ?? protocol}）` }))} />
        </Form.Item>
        <Form.Item name="device_id" label="设备 ID" rules={[{ required: true, whitespace: true, message: '请输入设备 ID' }]}>
          <Input maxLength={256} placeholder="使用采集配置中的设备 ID" />
        </Form.Item>
        <DeviceMetadataFields />
      </Form>
    </Modal>
  );
}
