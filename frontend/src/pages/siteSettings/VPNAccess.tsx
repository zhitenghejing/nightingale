import React, { useContext, useEffect, useState } from 'react';
import { Alert, Button, Card, Descriptions, Form, Input, Popconfirm, Space, Spin, Switch, Tag, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import { CommonStateContext } from '@/App';
import { managedSiteSession } from '@/utils/managedSite';
import { RequestMethod } from '@/store/common';
import request from '@/utils/request';
import SiteAccessPanel, { SiteAccessStatus } from './SiteAccessPanel';

type Status = {
  siteAccess?: SiteAccessStatus;
  configured?: boolean;
  gvaOrigin?: string;
  originEditable?: boolean;
  enabled: boolean;
  state: string;
  siteId?: string;
  siteName?: string;
  customerName?: string;
  tunnelAddress?: string;
  server?: string;
  protocol?: string;
  expiresAt?: string;
  problem?: string;
};

export default function VPNAccess() {
  const { t } = useTranslation('siteInfo');
  const { profile } = useContext(CommonStateContext);
  const [form] = Form.useForm<{ code: string; gvaOrigin?: string }>();
  const [automatic, setAutomatic] = useState(false);
  const [status, setStatus] = useState<Status>();
  const [toggling, setToggling] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState('');
  const [testing, setTesting] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [testResult, setTestResult] = useState<Status>();
  const [retry, setRetry] = useState(0);
  const visible = profile?.admin && !managedSiteSession;

  useEffect(() => {
    if (!visible || deleting || toggling || busy || testing) return;
    let active = true;
    const load = () =>
      request('/api/n9e/site-vpn/status', { method: RequestMethod.Get, silence: true })
        .then(({ dat }: { dat: Status }) => {
          if (active) setStatus(dat);
        })
        .catch(() => {
          if (active) {
            setStatus({ configured: true, enabled: false, state: 'unavailable', problem: 'status_failed' });
          }
        });
    load();
    const timer = window.setInterval(load, 5000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [visible, deleting, toggling, busy, testing, retry]);

  useEffect(() => {
    if (status?.originEditable && !form.isFieldTouched('gvaOrigin')) {
      form.setFieldsValue({ gvaOrigin: status.gvaOrigin || '' });
    }
  }, [form, status?.gvaOrigin, status?.originEditable]);

  if (!visible) return null;
  if (!status) return <Spin />;

  if (!status.configured || status.state === 'unavailable') {
    const reason = status.problem || 'connector_unavailable';
    return (
      <Card>
        <Alert
          type='warning'
          showIcon
          message={status.configured ? t('vpn.state.unavailable') : t('vpn.notConfigured')}
          description={status.configured ? t(`vpn.problem.${reason}`, { defaultValue: t('vpn.problem.connector_unavailable') }) : t('vpn.install')}
          action={<Button onClick={() => setRetry((count) => count + 1)}>{t('vpn.retry')}</Button>}
        />
      </Card>
    );
  }

  const downloadCA = async (fingerprint: string) => {
    setFailure('');
    try {
      const blob: Blob = await request(`/api/n9e/site-vpn/lan-ca?fingerprint=${encodeURIComponent(fingerprint)}`, { responseType: 'blob', silence: true });
      if (!blob.type.startsWith('application/x-pem-file')) throw new Error();
      const link = document.createElement('a');
      link.href = URL.createObjectURL(blob);
      link.download = 'nightingale-site-ca.crt';
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
    } catch {
      setFailure('download_failed');
    }
  };

  const testConnection = async () => {
    setTesting(true);
    setTestResult(undefined);
    try {
      const { dat }: { dat: Status } = await request('/api/n9e/site-vpn/test', { method: RequestMethod.Post, silence: true });
      setStatus(dat);
      setTestResult(dat);
    } catch {
      setTestResult({ enabled: true, state: 'unavailable' });
    } finally {
      setTesting(false);
    }
  };

  const deleteConnection = async () => {
    setDeleting(true);
    setFailure('');
    setTestResult(undefined);
    try {
      const { dat }: { dat: Status } = await request('/api/n9e/site-vpn/connection', { method: RequestMethod.Delete, silence: true });
      setStatus(dat);
      form.resetFields();
      setAutomatic(false);
    } catch (error) {
      const reason = (error as { message?: string } | undefined)?.message;
      setFailure(reason || 'delete_failed');
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Card>
      <Space direction='vertical' size='middle' style={{ width: '100%', maxWidth: 760 }}>
        <Space>
          <Typography.Text>{t('vpn.enable')}</Typography.Text>
          <Switch
            aria-label={t('vpn.enable')}
            checked={status.enabled}
            loading={toggling}
            disabled={!status.configured || busy || testing || deleting}
            onChange={async (enabled) => {
              setToggling(true);
              setFailure('');
              setTestResult(undefined);
              try {
                const { dat }: { dat: Status } = await request('/api/n9e/site-vpn/enabled', {
                  method: RequestMethod.Put, data: { enabled }, silence: true,
                });
                setStatus(dat);
              } catch (error) {
                setFailure((error as { message?: string } | undefined)?.message || 'toggle_failed');
              } finally {
                setToggling(false);
              }
            }}
          />
        </Space>
        {status.configured && !status.enabled && <Alert type='info' showIcon message={t('vpn.disabled')} />}
        <Space wrap>
          <Tag color={status.state === 'connected' ? 'success' : 'default'}>{t(`vpn.state.${status.state}`, { defaultValue: t('vpn.state.unavailable') })}</Tag>
          {status.server && <Typography.Text>{t('vpn.server')} {status.server} ({status.protocol?.toUpperCase()})</Typography.Text>}
          {status.expiresAt && <span>{t('vpn.expiresAt', { time: new Date(status.expiresAt).toLocaleString() })}</span>}
        </Space>
        {status.siteId && (
          <Descriptions size='small' column={{ xs: 1, sm: 2, md: 3 }}>
            <Descriptions.Item label={t('vpn.customerName')}>{status.customerName || t('vpn.siteNameMissing')}</Descriptions.Item>
            {status.siteName && <Descriptions.Item label={t('vpn.siteName')}>{status.siteName}</Descriptions.Item>}
            <Descriptions.Item label={t('vpn.tunnelAddress')}>{status.tunnelAddress || '—'}</Descriptions.Item>
            <Descriptions.Item label={t('vpn.siteId')}>{status.siteId}</Descriptions.Item>
          </Descriptions>
        )}
        {status.state === 'connected' && !status.siteAccess && <Alert type='warning' showIcon message={t('vpn.vpnOnly')} />}
        {status.siteAccess && <SiteAccessPanel access={status.siteAccess} download={downloadCA} />}
        {(failure || status.problem) && (
          <Alert type='warning' showIcon message={t(`vpn.problem.${failure || status.problem}`, { defaultValue: t('vpn.problem.enrollment_rejected') })} />
        )}
        <Typography.Text type='secondary'>{t('vpn.description')}</Typography.Text>
        <Form
          form={form}
          layout='vertical'
          onValuesChange={(_, values) => setAutomatic(!!values.code?.includes('.v2.'))}
          onFinish={async ({ code, gvaOrigin }) => {
            setBusy(true);
            setFailure('');
            setTestResult(undefined);
            try {
              const result = await request('/api/n9e/site-vpn/pair', {
                method: RequestMethod.Post,
                data: { code: code.trim(), gvaOrigin: status.originEditable && !code.includes('.v2.') ? gvaOrigin?.trim() : undefined },
                silence: true,
              });
              setStatus(result.dat);
              form.resetFields(['code']);
              setAutomatic(false);
              if (result.dat.originEditable) form.setFieldsValue({ gvaOrigin: result.dat.gvaOrigin });
            } catch (error) {
              const reason = (error as { message?: string } | undefined)?.message;
              setFailure(reason || 'enrollment_rejected');
            } finally {
              setBusy(false);
            }
          }}
        >
          <Form.Item name='code' label={t('vpn.code')} rules={[{ required: true, whitespace: true, message: t('vpn.problem.invalid_code') }]}>
            <Input.Password autoComplete='off' maxLength={2048} disabled={toggling || busy} />
          </Form.Item>
          {!automatic && (
            <details style={{ marginBottom: 16 }}>
              <summary style={{ cursor: 'pointer' }}>{t('vpn.legacy')}</summary>
              {status.originEditable ? (
                <Form.Item
                  name='gvaOrigin'
                  label={t('vpn.origin')}
                  extra={t('vpn.originHint')}
                  rules={[
                    {
                      validator: async (_, value) => {
                        const input = value?.trim() || '';
                        if (!input) return;
                        if (/^https:\/\/[^/?#@\\\s%]+\/?$/i.test(input)) {
                          try {
                            const url = new URL(input);
                            if (url.hostname && url.port !== '0' && !input.replace(/\/$/, '').endsWith(':')) return;
                          } catch {
                            // Show the same validation error for malformed hosts and ports.
                          }
                        }
                        throw new Error(t('vpn.problem.invalid_origin'));
                      },
                    },
                  ]}
                >
                  <Input placeholder='https://gva.example.com' maxLength={512} autoComplete='off' disabled={!status.enabled || toggling || busy} />
                </Form.Item>
              ) : status.gvaOrigin ? (
                <Form.Item label={t('vpn.origin')} extra={t('vpn.pinned')}>
                  <Input value={status.gvaOrigin} readOnly />
                </Form.Item>
              ) : null}
            </details>
          )}
          <Button type='primary' htmlType='submit' loading={busy} disabled={(!status.enabled && !automatic) || toggling || testing || deleting}>
            {t('vpn.pair')}
          </Button>
        </Form>
        <Space wrap>
          <Button loading={testing} disabled={!status.enabled || toggling || busy || deleting || !status.siteId} onClick={testConnection}>
            {t('vpn.test')}
          </Button>
          {(status.siteId || status.problem === 'storage_error') && (
            <Popconfirm
              title={t('vpn.deleteConfirm')}
              okText={t('vpn.delete')}
              cancelText={t('common:btn.cancel')}
              okButtonProps={{ danger: true }}
              onConfirm={deleteConnection}
              disabled={toggling || busy || testing || deleting}
            >
              <Button danger loading={deleting} disabled={toggling || busy || testing}>
                {t('vpn.delete')}
              </Button>
            </Popconfirm>
          )}
        </Space>
        {testResult && (
          <Alert
            showIcon
            type={testResult.state === 'connected' ? 'success' : 'error'}
            message={
              testResult.state === 'connected'
                ? t('vpn.testOK')
                : t(`vpn.state.${testResult.state}`, { defaultValue: t('vpn.testFailed') })
            }
          />
        )}
      </Space>
    </Card>
  );
}
