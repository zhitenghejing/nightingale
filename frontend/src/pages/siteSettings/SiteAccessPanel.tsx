import React from 'react';
import { Alert, Button, Descriptions, Space, Typography } from 'antd';
import { useTranslation } from 'react-i18next';

export interface SiteAccessStatus {
  state: string;
  proxy: string;
  siteId: string;
  localOrigin: string;
  remoteOrigin: string;
  issuer: string;
  expiresAt: string;
  ingressCaFingerprint?: string;
  ingressCaState?: string;
  ingressCaExpiresAt?: string;
}

export default function SiteAccessPanel({ access, download }: { access: SiteAccessStatus; download: (fingerprint: string) => void }) {
  const { t } = useTranslation('siteInfo');
  const { state, proxy, ingressCaFingerprint, ingressCaState, ingressCaExpiresAt } = access;
  const inactive = ['static', 'disabled', 'expired'].includes(state);
  const severity = state === 'ready' ? 'success' : ['pending', 'static', 'disabled'].includes(state) ? 'info' : 'warning';
  return (
    <Space direction='vertical' style={{ width: '100%', overflowWrap: 'anywhere' }}>
      <Typography.Text strong>{t('vpn.access.title')}</Typography.Text>
      <Alert
        type={severity}
        showIcon
        message={state === 'expired' && ingressCaState === 'expired' ? t('vpn.access.expiredCA') : t(`vpn.access.state.${state}`, { defaultValue: t('vpn.access.state.pending') })}
      />
      {ingressCaState === 'renew' && state !== 'static' && state !== 'disabled' && <Alert type='warning' showIcon message={t('vpn.access.renewCA')} />}
      <Descriptions size='small' column={1}>
        <Descriptions.Item label={t('vpn.access.siteId')}>{access.siteId}</Descriptions.Item>
        <Descriptions.Item label={t('vpn.access.local')}>{access.localOrigin}</Descriptions.Item>
        <Descriptions.Item label={t('vpn.access.remote')}>{access.remoteOrigin}</Descriptions.Item>
        <Descriptions.Item label={t('vpn.access.issuer')}>{access.issuer}</Descriptions.Item>
        <Descriptions.Item label={t('vpn.access.expiry')}>{new Date(access.expiresAt).toLocaleString()}</Descriptions.Item>
        {ingressCaExpiresAt && <Descriptions.Item label={t('vpn.access.caExpiry')}>{new Date(ingressCaExpiresAt).toLocaleString()}</Descriptions.Item>}
        {!inactive && (
          <Descriptions.Item label={t('vpn.access.relay')}>
            <Typography.Text type={proxy === 'unavailable' ? 'warning' : undefined}>{t(`vpn.access.proxy.${proxy}`, { defaultValue: t('vpn.access.proxy.disabled') })}</Typography.Text>
          </Descriptions.Item>
        )}
      </Descriptions>
      {!inactive && ingressCaFingerprint && (
        <details>
          <summary style={{ cursor: 'pointer' }}>{t('vpn.access.trust')}</summary>
          <Space direction='vertical' style={{ marginTop: 8 }}>
            <Typography.Text type='secondary'>{t('vpn.access.trustHelp')}</Typography.Text>
            <Typography.Text copyable={{ text: ingressCaFingerprint }}>SHA-256 {ingressCaFingerprint}</Typography.Text>
            <Button onClick={() => download(ingressCaFingerprint)}>{t('vpn.access.download')}</Button>
          </Space>
        </details>
      )}
    </Space>
  );
}
