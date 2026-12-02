import React, { useContext, useEffect, useState } from 'react';
import { Alert, Button, Card, Form, Input, Space, Tag } from 'antd';
import { useTranslation } from 'react-i18next';
import { CommonStateContext } from '@/App';
import { RequestMethod } from '@/store/common';
import { managedSiteSession } from '@/utils/managedSite';
import request from '@/utils/request';

type Status = {
  enabled: boolean;
  state: string;
  siteId?: string;
  expiresAt?: string;
  problem?: string;
};

export default function VPNAccess() {
  const { t } = useTranslation('siteInfo');
  const { profile } = useContext(CommonStateContext);
  const [form] = Form.useForm<{ code: string }>();
  const [status, setStatus] = useState<Status>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState('');
  const visible = profile?.admin && !managedSiteSession;

  useEffect(() => {
    if (!visible) return;
    let active = true;
    const load = () =>
      request('/api/n9e/site-vpn/status', { method: RequestMethod.Get, silence: true })
        .then(({ dat }: { dat: Status }) => {
          if (active) setStatus(dat);
        })
        .catch(() => {
          if (active) {
            setStatus((previous) => (previous?.enabled ? { enabled: true, state: 'unavailable', problem: 'connector_unavailable' } : previous));
          }
        });
    load();
    const timer = window.setInterval(load, 5000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [visible]);

  if (!visible || !status?.enabled) return null;

  return (
    <Card title={t('vpn.title')}>
      <Space direction='vertical' style={{ width: '100%' }}>
        <Space wrap>
          <Tag color={status.state === 'connected' ? 'success' : 'default'}>{t(`vpn.state.${status.state}`, { defaultValue: t('vpn.state.unavailable') })}</Tag>
          {status.siteId && <span>{status.siteId}</span>}
          {status.expiresAt && <span>{t('vpn.expiresAt', { time: new Date(status.expiresAt).toLocaleString() })}</span>}
        </Space>
        {(failure || status.problem) && (
          <Alert type='warning' showIcon message={t(`vpn.problem.${failure || status.problem}`, { defaultValue: t('vpn.problem.enrollment_rejected') })} />
        )}
        <Form
          form={form}
          layout='inline'
          onFinish={async ({ code }) => {
            setBusy(true);
            setFailure('');
            try {
              const result = await request('/api/n9e/site-vpn/pair', {
                method: RequestMethod.Post,
                data: { code: code.trim() },
                silence: true,
              });
              setStatus(result.dat);
              form.resetFields();
            } catch (error) {
              const reason = (error as { message?: string } | undefined)?.message;
              setFailure(reason || 'enrollment_rejected');
            } finally {
              setBusy(false);
            }
          }}
        >
          <Form.Item name='code' label={t('vpn.code')} rules={[{ required: true, whitespace: true, message: t('vpn.problem.invalid_code') }]}>
            <Input.Password autoComplete='off' maxLength={128} />
          </Form.Item>
          <Button type='primary' htmlType='submit' loading={busy}>
            {t('vpn.pair')}
          </Button>
        </Form>
      </Space>
    </Card>
  );
}
