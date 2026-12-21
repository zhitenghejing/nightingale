import { severityChoices } from '@/components/SeverityLabel';
import React from 'react';
import { Form, Space, Switch, Radio, Checkbox, InputNumber } from 'antd';
import { useTranslation } from 'react-i18next';

interface Props {
  disabled?: boolean;
  prefixName?: string[]; // 列表字段名
}

export default function NodataTrigger(props: Props) {
  const { t } = useTranslation('alertRules');
  const { disabled, prefixName = [] } = props;
  const names = [...prefixName, 'nodata_trigger'];

  return (
    <div>
      <Space className='mb-4'>
        <Form.Item noStyle name={[...names, 'enable']} valuePropName='checked'>
          <Switch />
        </Form.Item>
        {t('nodata_trigger.enable')}
      </Space>
      <div className='mb-4'>
        <Space align='baseline'>
          {t('severity_label')}
          <Form.Item name={[...names, 'severity']} rules={[{ required: true, message: 'Missing severity' }]} noStyle initialValue={2}>
            <Radio.Group disabled={disabled}>
              {severityChoices().map(({ value, label }) => <Radio key={value} value={value}>{label}</Radio>)}
            </Radio.Group>
          </Form.Item>
        </Space>
      </div>
      <div className='mb-4'>
        <Space align='baseline'>
          <Form.Item noStyle name={[...names, 'resolve_after_enable']} valuePropName='checked'>
            <Checkbox />
          </Form.Item>
          {t('nodata_trigger.resolve_after')}
          <Form.Item noStyle name={[...names, 'resolve_after']} initialValue={1800}>
            <InputNumber min={0} />
          </Form.Item>
          {t('nodata_trigger.resolve_after_unit')}
        </Space>
      </div>
    </div>
  );
}
