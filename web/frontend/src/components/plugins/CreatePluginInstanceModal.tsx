import { useEffect, useState } from 'react';
import { Alert, Button, Form, Input, Modal, Select } from 'antd';
import { pluginService } from '../../services/pluginService';
import type { BuiltinPluginTypes, PluginKind } from '../../types/plugin';
import { errorMessage } from '../../utils/errors';

interface CreateInstanceFields {
  kind: PluginKind;
  name: string;
  type: string;
  settings: string;
}

interface Props {
  onCancel: () => void;
  onCreated: (name: string) => void;
}

const adapterTemplates: Record<string, Record<string, unknown>> = {
  modbus: {
    config: {
      protocol: 'tcp',
      host: '127.0.0.1',
      port: 502,
      interval: '2s',
      timeout: '1s',
      slaves: [{
        slave_id: 1,
        device_id: 'plc_01',
        registers: [{ address: 0, type: 'holding_register', data_type: 'uint16', key: 'temperature' }],
      }],
    },
  },
  opcua: {
    config: {
      endpoint: 'opc.tcp://127.0.0.1:4840',
      mode: 'subscribe',
      interval: '1s',
      nodes: [{ node_id: 'ns=2;s=Temperature', device_id: 'opcua_device_01', key: 'temperature' }],
    },
  },
  mqtt_sub: {
    config: {
      broker: 'tcp://127.0.0.1:1883',
      client_id: 'gateway_mqtt_01',
      topics: [{ topic: 'devices/sensor_01/temperature', qos: 1, device_id: 'mqtt_sensor_01', key: 'temperature', path: 'value', type: 'float' }],
    },
  },
  http: {
    config: {
      url: 'http://127.0.0.1:18090/telemetry',
      method: 'GET',
      interval: '2s',
      timeout: '2s',
      data_points: [{ device_id: 'http_sensor_01', key: 'temperature', path: 'temperature', type: 'float' }],
    },
  },
};

const sinkTemplates: Record<string, Record<string, unknown>> = {
  mqtt: { broker: 'tcp://127.0.0.1:1883', client_id: 'gateway_output_01', topic_tpl: 'iot/%s/%s', qos: 1 },
  redis: { address: '127.0.0.1:6379', database: 0 },
  influxdb: { url: 'http://127.0.0.1:8086', org: 'your-org', bucket: 'iot', token: '' },
  jetstream: { url: 'nats://127.0.0.1:4222', stream_name: 'IOT_OUTPUT', subject: 'iot.output' },
  websocket: { address: '127.0.0.1:8092', path: '/ws' },
};

export default function CreatePluginInstanceModal({ onCancel, onCreated }: Props) {
  const [form] = Form.useForm<CreateInstanceFields>();
  const kind = Form.useWatch('kind', form);
  const type = Form.useWatch('type', form);
  const [catalog, setCatalog] = useState<BuiltinPluginTypes | null>(null);
  const [catalogError, setCatalogError] = useState('');
  const [catalogAttempt, setCatalogAttempt] = useState(0);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');

  useEffect(() => {
    let active = true;
    pluginService.getBuiltinPluginTypes()
      .then(types => { if (active) setCatalog(types); })
      .catch(caught => { if (active) setCatalogError(errorMessage(caught, '加载插件类型失败')); });
    return () => { active = false; };
  }, [catalogAttempt]);

  const saveInstance = async ({ name, kind, type, settings }: CreateInstanceFields) => {
    let parsed: unknown;
    try {
      parsed = JSON.parse(settings);
    } catch {
      form.setFields([{ name: 'settings', errors: ['请输入有效的 JSON'] }]);
      return;
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      form.setFields([{ name: 'settings', errors: ['配置必须是一个 JSON 对象'] }]);
      return;
    }
    setSaving(true);
    setSaveError('');
    try {
      const instance = await pluginService.createInstance({ name, kind, type, settings: parsed as Record<string, unknown> });
      onCreated(instance.name);
    } catch (caught) {
      setSaveError(errorMessage(caught, '创建实例失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      title="新增插件实例"
      open
      width={680}
      okText="创建"
      cancelText="取消"
      onCancel={onCancel}
      onOk={() => form.submit()}
      confirmLoading={saving}
      okButtonProps={{ disabled: !catalog }}
      cancelButtonProps={{ disabled: saving }}
      closable={!saving}
      keyboard={!saving}
      maskClosable={false}
    >
      {catalogError && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message={catalogError}
          action={<Button size="small" onClick={() => { setCatalogError(''); setCatalogAttempt(n => n + 1); }}>重试</Button>}
        />
      )}
      {saveError && <Alert type="error" showIcon style={{ marginBottom: 16 }} message={saveError} />}
      <Form
        form={form}
        layout="vertical"
        initialValues={{ kind: 'adapter' }}
        onFinish={saveInstance}
        disabled={saving}
      >
        <Form.Item name="kind" label="类别" rules={[{ required: true }]}>
          <Select
            options={[{ value: 'adapter', label: '南向适配器' }, { value: 'sink', label: '北向连接器' }]}
            onChange={() => form.resetFields(['type', 'settings'])}
          />
        </Form.Item>
        <Form.Item name="type" label="插件类型" rules={[{ required: true, message: '请选择插件类型' }]}>
          <Select
            placeholder="选择网关内置的插件类型"
            loading={!catalog && !catalogError}
            disabled={!catalog || saving}
            options={kind ? catalog?.[kind].map(value => ({ value, label: value })) : []}
            onChange={(value: string) => {
              const example = kind === 'adapter'
                ? adapterTemplates[value] || { config: {} }
                : { params: sinkTemplates[value] || {} };
              form.setFieldValue('settings', JSON.stringify(example, null, 2));
            }}
          />
        </Form.Item>
        <Form.Item
          name="name"
          label="实例名称"
          rules={[
            { required: true, message: '请输入实例名称' },
            { pattern: /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/, message: '最多 64 个字母、数字、下划线或短横线，以字母或数字开头' },
            { validator: (_, value) => value === 'rules' ? Promise.reject(new Error('实例名称不能使用 rules')) : Promise.resolve() },
          ]}
        >
          <Input placeholder="例如 workshop_plc_01" />
        </Form.Item>
        <Form.Item
          name="settings"
          label="配置（JSON）"
          extra="按实际设备填写连接地址和点位。创建后可在列表中手动启动。"
          rules={[{ required: true, message: '请输入插件配置' }]}
        >
          <Input.TextArea
            rows={8}
            spellCheck={false}
            disabled={!type || saving}
            style={{ fontFamily: 'monospace', fontSize: 13 }}
          />
        </Form.Item>
      </Form>
    </Modal>
  );
}
