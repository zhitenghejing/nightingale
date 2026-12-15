import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import SiteAccessPanel from './SiteAccessPanel';
import zh from './locale/zh_CN';

jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (name: string) => name.split('.').reduce((obj, key) => obj?.[key], require('./locale/zh_CN').default),
  }),
}));

const status = {
  siteId: 'managed-site',
  localOrigin: 'http://192.168.0.30:17000',
  remoteOrigin: 'https://n9e.example.test',
  issuer: 'https://auth.example.test/realms/gva-local',
  expiresAt: '2027-01-01T00:00:00Z',
  proxy: 'ready',
  state: 'ready',
  ingressCaFingerprint: 'a'.repeat(64),
  clientSecret: 'unexpected-secret',
};

describe('managed site status', () => {
  const render = (state: string, proxy = 'ready') =>
    renderToStaticMarkup(React.createElement(SiteAccessPanel, { access: { ...status, state, proxy }, download: jest.fn() }));

  it('shows exact deployment origins and only public trust data', () => {
    const html = render('ready');
    for (const text of [status.localOrigin, status.remoteOrigin, status.issuer, status.siteId, status.ingressCaFingerprint, zh.vpn.access.download]) {
      expect(html).toContain(text);
    }
    expect(html).not.toContain(status.clientSecret);
    expect(html).toContain(zh.vpn.access.proxy.ready);
  });

  it('shows a five-year CA expiry warning independently of the short-lived certificates', () => {
    const view = (state: string, ingressCaState: string) =>
      renderToStaticMarkup(React.createElement(SiteAccessPanel, { access: { ...status, state, ingressCaState, ingressCaExpiresAt: '2032-01-01T00:00:00Z' }, download: jest.fn() }));
    expect(view('ready', 'renew')).toContain(zh.vpn.access.renewCA);
    expect(view('ready', 'renew')).toContain(zh.vpn.access.caExpiry);
    expect(view('expired', 'expired')).toContain(zh.vpn.access.expiredCA);
    expect(view('expired', 'expired')).not.toContain(zh.vpn.access.state.expired);
    expect(view('ready', '')).not.toContain(zh.vpn.access.renewCA);
  });

  it('distinguishes issuer, grant sync, and LAN failures, and hides downloads on disabled sites', () => {
    for (const state of ['issuer_failed', 'sync_failed', 'ingress_failed', 'lan_failed'] as const) {
      expect(render(state)).toContain(zh.vpn.access.state[state]);
    }
    expect(render('ready', 'unavailable')).toContain(zh.vpn.access.proxy.unavailable);
    expect(render('disabled')).not.toContain(zh.vpn.access.download);
    expect(render('static')).not.toContain(zh.vpn.access.download);
  });
});
