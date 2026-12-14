// Exercise the actual production bundle with isolated, deterministic API responses.
// This script neither connects to a live site nor starts an OpenVPN process.
const fs = require('node:fs');
const path = require('node:path');
const { chromium, expect } = require('../frontend/node_modules/@playwright/test');

async function main() {
  const root = path.resolve(__dirname, '../frontend/pub');
  const origin = 'https://nightingale.test';
  if (!fs.existsSync(path.join(root, 'index.html'))) throw new Error('Run make frontend-build first');
  const browser = await chromium.launch({ headless: true });
  const errors = [];
  try {
    const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1440, height: 1040 } });
    page.on('pageerror', (e) => errors.push(e.message));
    await page.addInitScript((host) => { if (window.top === window && location.origin === host) localStorage.setItem('access_token', 'fixture'); }, origin);
    let status = { configured: true, enabled: true, state: 'unpaired', originEditable: true };
    const base = { ...status };
    const access = {
      state: 'pending', proxy: 'ready', siteId: 'business-1', localOrigin: 'http://192.168.0.30:17000',
      remoteOrigin: 'https://site.example.test', issuer: 'https://auth.example.test/realms/gva-local',
      expiresAt: '2030-01-01T00:00:00Z', ingressCaFingerprint: 'a'.repeat(64),
    };
    const code = Buffer.alloc(32, 42).toString('base64url') + '.v2.' + Buffer.from('https://gva.example.test').toString('base64url');
    let paired = false;
    await page.route('**/*', async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      if (url.origin !== origin) return route.abort();
      const p = url.pathname;
      if (p.startsWith('/api/')) {
        let dat = [];
        if (p.endsWith('/site-info')) dat = '{}';
        if (p.endsWith('/install-date')) dat = 1700000000;
        if (p.endsWith('/self/profile')) dat = { id: 1, admin: true, roles: ['Admin'], username: 'test', nickname: 'Admin' };
        if (p.endsWith('/self/perms')) dat = ['/system/site-settings'];
        if (p.endsWith('/version')) dat = { version: 'test', github_verison: 'test', newVersion: false };
        if (p.startsWith('/api/n9e/site-vpn/')) {
          if (p.endsWith('/pair')) {
            const body = request.postDataJSON();
            if (body.code === 'X'.repeat(40)) {
              expect(body.gvaOrigin).toBe('https://gva.example.test');
              status = { ...status, state: 'connected', siteId: 'vpn-1', gvaOrigin: body.gvaOrigin };
            } else {
              expect(body).toEqual({ code });
              paired = true;
              status = { ...status, enabled: true, state: 'connected', siteId: 'vpn-1', siteAccess: access };
            }
          }
          if (p.endsWith('/lan-ca')) {
            expect(url.searchParams.get('fingerprint')).toBe(access.ingressCaFingerprint);
            return route.fulfill({ contentType: 'application/x-pem-file', body: 'public-only' });
          }
          if (p.endsWith('/enabled')) {
            status.enabled = request.postDataJSON().enabled;
            status.state = status.enabled ? 'connected' : 'disabled';
            access.state = status.enabled ? 'ready' : 'disabled';
          }
          if (p.endsWith('/connection') && request.method() === 'DELETE') status = { ...base };
          dat = status;
        }
        return route.fulfill({ json: { dat, err: '' } });
      }
      const file = p === '/system/site-settings' ? path.join(root, 'index.html') : path.resolve(root, '.' + p);
      if (!file.startsWith(root + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) return route.abort();
      return route.fulfill({ path: file });
    });
    await page.goto(origin + '/system/site-settings');
    const tab = page.getByRole('tab', { name: 'OpenVPN 客户端' });
    await expect(tab).toBeVisible({ timeout: 20000 });
    await tab.click();
    await expect(page.locator('#gvaOrigin')).toBeHidden();
    await page.getByText('高级设置（旧版接入码）').click();
    await page.locator('#gvaOrigin').fill('https://gva.example.test');
    await page.locator('#code').fill('X'.repeat(40));
    await page.getByRole('button', { name: '保存并连接' }).click();
    await expect(page.getByText(/业务尚未配对/)).toBeVisible();
    await page.locator('#code').fill(code);
    await page.getByRole('button', { name: '保存并连接' }).click();
    await expect(page.getByText(/正在应用站点配置/)).toBeVisible();
    expect(paired).toBe(true);
    await expect(page.locator('#code')).toHaveValue('');
    access.state = 'sync_failed';
    await page.getByRole('button', { name: '测试连接' }).click();
    await expect(page.getByText(/站点授权尚未同步/)).toBeVisible();
    access.state = 'ready';
    access.ingressCaState = 'renew';
    access.ingressCaExpiresAt = '2030-02-01T00:00:00Z';
    await expect(page.getByText(/已同步站点授权/)).toBeVisible({ timeout: 9000 });
    await expect(page.getByText(/本站根证书将在 90 天内到期/)).toBeVisible();
    await page.getByText('院内 HTTPS 信任配置').click();
    const downloaded = page.waitForEvent('download', { timeout: 10000 });
    await page.getByRole('button', { name: '下载本站公开 CA' }).click();
    const ca = await downloaded;
    expect(ca.suggestedFilename()).toBe('nightingale-site-ca.crt');
    expect(fs.readFileSync(await ca.path(), 'utf8')).toBe('public-only');
    await page.getByRole('switch', { name: '启用 OpenVPN' }).click();
    await expect(page.getByText(/站点接入已停用/)).toBeVisible();
    await expect(page.getByText('院内 HTTPS 信任配置')).toHaveCount(0);
    await page.getByRole('button', { name: '删除连接' }).click();
    await page.locator('.ant-popover').getByRole('button', { name: '删除连接' }).click();
    await expect(page.getByText('未配对', { exact: true })).toBeVisible();
    await expect(page.getByText('致慧云端接入')).toHaveCount(0);
    await page.getByRole('switch', { name: '启用 OpenVPN' }).click();
    await expect(page.getByRole('switch', { name: '启用 OpenVPN' })).not.toBeChecked();
    access.state = 'ready';
    await page.locator('#code').fill(code);
    await page.getByRole('button', { name: '保存并连接' }).click();
    await expect(page.getByText(/已同步站点授权/)).toBeVisible();
    await expect(page.getByRole('switch', { name: '启用 OpenVPN' })).toBeChecked();
    expect(errors).toEqual([]);
    console.log('VPN pairing, status refresh, sync recovery, CA download, disable and deletion passed in Chromium.');
  } finally {
    if (errors.length) console.error(errors);
    await browser.close();
  }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
