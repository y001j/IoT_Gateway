import { Form, Input } from 'antd';

export default function DeviceMetadataFields() {
  return <>
    <div className="device-form-fields">
      <Form.Item name="name" label="名称"><Input maxLength={256} /></Form.Item>
      <Form.Item name="location" label="位置"><Input maxLength={256} /></Form.Item>
      <Form.Item name="group" label="分组"><Input maxLength={256} /></Form.Item>
    </div>
    <Form.Item name="notes" label="备注"><Input.TextArea rows={3} maxLength={4000} /></Form.Item>
  </>;
}
