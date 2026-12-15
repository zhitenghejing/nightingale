import { readFileSync } from 'node:fs';
import { test, expect } from '@playwright/test';

test.beforeAll(async ({ request }) => {
  const response = await request.get('/__preview/info');
  expect(response.ok()).toBe(true);
  const info = await response.json();
  expect(info.role).toBe('development');
  expect(info.ready).toBe(true);
  expect(info.buildId).toBe(process.env.N9E_E2E_BUILD_ID);
  expect(info.frontend.kind).toBe('in-tree');
});

test('anonymous API access is rejected', async ({ request }) => {
  const response = await request.get('/api/n9e/self/profile');
  expect(response.status()).toBe(401);
});

test('production UI rejects a bad password, signs in and survives route reloads', async ({ page }, testInfo) => {
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  page.on('response', (response) => {
    const url = new URL(response.url());
    if (url.origin === new URL(process.env.N9E_E2E_BASE_URL!).origin && response.status() >= 400
        && !url.pathname.includes('/auth/login')) {
      errors.push(`${response.status()} ${url.pathname}`);
    }
  });
  const credentials = JSON.parse(readFileSync(process.env.N9E_E2E_CREDENTIALS_FILE!, 'utf8'));
  await page.goto('/login?admin');
  await page.locator('#username').fill(credentials.username);
  await page.locator('#password').fill('migration-deliberately-invalid-password');
  const rejected = page.waitForResponse((r) => r.url().includes('/auth/login') && r.request().method() === 'POST');
  await page.locator('button.ant-btn-primary').click();
  const failure = await (await rejected).json();
  expect(Boolean(failure.err)).toBe(true);
  await expect(page.locator('.ops-login-error')).toBeVisible();
  await expect(page).toHaveURL(/\/login/);

  let releaseProfile!: () => void;
  const profilePending = new Promise<void>((resolve) => {
    releaseProfile = resolve;
  });
  let releaseGroups!: () => void;
  const groupsPending = new Promise<void>((resolve) => {
    releaseGroups = resolve;
  });
  const initialization: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (path === '/api/n9e/busi-groups' || path === '/api/n9e/self/perms') initialization.push(path);
  });
  await page.route(
    '**/api/n9e/busi-groups?*',
    async (route) => {
      await groupsPending;
      await route.continue();
    },
    { times: 1 },
  );
  await page.route(
    '**/api/n9e/self/profile',
    async (route) => {
      await profilePending;
      await route.continue();
    },
    { times: 1 },
  );

  await page.locator('#password').fill(credentials.password);
  const accepted = page.waitForResponse((r) => r.url().includes('/auth/login') && r.request().method() === 'POST');
  const loader = page.locator('#app-loading');
  try {
    await page.locator('button.ant-btn-primary').click();
    // The app navigates immediately on success; Chromium may discard the response body.
    expect((await accepted).status()).toBe(200);
    await page.waitForURL((url) => !url.pathname.startsWith('/login'));
    const logo = loader.locator('.preloader__logo');
    await expect(logo).toBeVisible();
    await expect.poll(() => logo.evaluate((img) => img instanceof HTMLImageElement && img.naturalWidth > 0)).toBe(true);
    await expect(loader.locator('.preloader__bounce')).toHaveCSS('animation-name', 'preloader-bounce');
    await expect(logo).toHaveCSS('animation-name', 'preloader-squash');
    expect(initialization).toEqual([]);
    releaseProfile();
    // Menu permissions depend on the profile, not on the response for groups.
    await expect.poll(() => initialization).toEqual(expect.arrayContaining(['/api/n9e/busi-groups', '/api/n9e/self/perms']));
  } finally {
    releaseProfile();
    releaseGroups();
  }
  await expect(loader).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => Boolean(localStorage.getItem('access_token')))).toBe(true);

  for (const route of ['/dashboards', '/alert-rules']) {
    const content = page.locator(route === '/dashboards' ? '.dashboards-v2' : '.alert-rules-list-container');
    const expectReady = async () => {
      await expect(page).toHaveURL((url) => url.pathname === route);
      await expect(page.locator('.preloader')).toHaveCount(0);
      await expect(content).toBeVisible();
      await expect(content).toContainText(/Name|名称/);
      await expect(content.locator('.ant-spin-spinning')).toHaveCount(0);
      await expect(page.locator('#username')).toHaveCount(0);
    };
    await page.goto(route);
    await expectReady();
    await page.reload();
    await expectReady();
  }
  await testInfo.attach('preview-build', {
    body: Buffer.from(JSON.stringify({ buildId: process.env.N9E_E2E_BUILD_ID })),
    contentType: 'application/json',
  });
  await testInfo.attach('authenticated-rules-page', {
    body: await page.screenshot(), contentType: 'image/png',
  });
  expect(errors).toEqual([]);
});

test('expired browser session returns to login', async ({ page, baseURL }) => {
  // Observe the app's entry URL before the managed server redirects to the IdP.
  const origin = new URL(baseURL!).origin;
  await page.route((url) => url.origin === origin && url.pathname === '/login', (route) => route.fulfill({ body: 'Login entry' }));
  const navigations: string[] = [];
  page.on('request', (request) => {
    if (request.isNavigationRequest()) navigations.push(new URL(request.url()).origin);
  });
  await page.addInitScript(() => {
    // Seed an expired session once; let the application's 401 handler clear it.
    if (!sessionStorage.getItem('migration-expired-session-seeded')) {
      localStorage.setItem('access_token', 'invalid-migration-token');
      sessionStorage.setItem('migration-expired-session-seeded', 'true');
    }
  });
  await page.goto('/dashboards');
  await expect(page).toHaveURL((url) => url.origin === origin && url.pathname === '/login' && url.searchParams.get('redirect') === '/dashboards');
  expect(await page.evaluate(() => localStorage.getItem('access_token'))).toBeNull();
  expect(new Set(navigations)).toEqual(new Set([origin]));
});

test('a signed-out home visit reaches login without loading dashboards or SQL scripts', async ({ page, baseURL }) => {
  const scripts: string[] = [];
  const origin = new URL(baseURL!).origin;
  page.on('request', (req) => {
    if (req.resourceType() === 'script') scripts.push(new URL(req.url()).pathname);
  });
  await page.route((url) => url.origin === origin && url.pathname === '/login', (route) => route.fulfill({ body: 'Login entry' }));
  await page.goto('/', { waitUntil: 'commit' });
  await expect(page).toHaveURL(origin + '/login');
  expect(scripts.filter((path) => /\/(main-|node-sql-parser|placement\.|widget\.)/.test(path))).toEqual([]);
});

test.describe('OIDC callback', () => {
  test.use({ locale: 'zh-CN' });

  test('exchanges the code before the app loads and continues at home without replaying it', async ({ page, baseURL }) => {
    const origin = new URL(baseURL!).origin;
    const documents: string[] = [];
    const scripts: string[] = [];
    let exchanges = 0;
    page.on('request', (request) => {
      const url = new URL(request.url());
      if (url.origin !== origin) return;
      if (request.isNavigationRequest()) documents.push(url.pathname);
      if (request.resourceType() === 'script') scripts.push(url.pathname);
    });
    // Simulate a cold, slow connection without making the test depend on actual bandwidth.
    let release!: () => void;
    const pending = new Promise<void>((resolve) => {
      release = resolve;
    });
    await page.route(/\/(main-|vendor|antdChunk|node-sql-parser|placement\.)/, async (route) => {
      await pending;
      await route.abort();
    });
    await page.route('**/api/n9e/auth/callback?*', async (route) => {
      exchanges++;
      const query = new URL(route.request().url()).searchParams;
      expect(query.get('code')).toBe('example-code');
      expect(query.get('state')).toBe('example-state');
      await route.fulfill({ json: { err: '', dat: { access_token: 'test-access', refresh_token: 'test-refresh', redirect: '/' } } });
    });
    try {
      await page.goto('/callback?state=example-state&code=example-code&redirect=//example.invalid', { waitUntil: 'commit' });
      await expect.poll(() => exchanges, { timeout: 5000 }).toBe(1);
      await expect(page).toHaveURL(origin + '/');
      await expect(page.getByRole('status')).toContainText('登录成功');
      expect(await page.evaluate(() => [localStorage.getItem('access_token'), localStorage.getItem('refresh_token')])).toEqual(['test-access', 'test-refresh']);
      expect(documents).toEqual(['/callback']);
      await expect.poll(() => scripts.some((path) => path.includes('/main-'))).toBe(true);
    } finally {
      release();
    }
  });

  test('shows a useful denial without loading business scripts or reusing the code', async ({ page, baseURL }) => {
    const scripts: string[] = [];
    let exchanges = 0;
    page.on('request', (request) => {
      if (request.resourceType() === 'script') scripts.push(new URL(request.url()).pathname);
    });
    await page.route('**/api/n9e/auth/callback?*', async (route) => {
      exchanges++;
      await route.fulfill({ json: { err: 'site access not approved' } });
    });
    await page.goto('/callback?code=example-code&state=example-state');
    await expect(page.getByRole('status')).toContainText('本站');
    await expect(page).toHaveURL(new URL('/callback', baseURL).href);
    await expect(page.getByRole('link', { name: '返回账号登录' })).toHaveAttribute('href', '/login');
    expect(await page.evaluate(() => localStorage.getItem('access_token'))).toBeNull();
    await page.reload();
    await expect(page.getByRole('status')).toContainText('登录链接已失效');
    expect(exchanges).toBe(1);
    expect(scripts.filter((path) => /\/(main-|vendor|antdChunk|node-sql-parser|placement\.|widget\.)/.test(path))).toEqual([]);
  });

  test('uses only the verified destination and keeps deep links intact', async ({ page, baseURL }) => {
    const next = '/dashboards?view=all#section';
    await page.route('**/api/n9e/auth/callback?*', (route) =>
      route.fulfill({ json: { err: '', dat: { access_token: 'test-access', refresh_token: 'test-refresh', redirect: next } } }),
    );
    await page.route('**/dashboards?view=all', (route) => route.fulfill({ body: 'Dashboard' }));
    await page.goto('/callback?code=example-code&state=example-state&redirect=/login', { waitUntil: 'commit' });
    await expect(page).toHaveURL(new URL(next, baseURL).href);
  });

  test('recovers after a dropped connection, incomplete session or expired sign-in', async ({ page }) => {
    let attempts = 0;
    await page.route('**/api/n9e/auth/callback?*', async (route) => {
      attempts++;
      if (attempts === 1) return route.abort();
      if (attempts === 2) return route.fulfill({ json: { err: '', dat: { access_token: 'incomplete' } } });
      await route.fulfill({ json: { err: 'invalid OIDC transaction' } });
    });
    for (const [index, message] of ['暂时无法连接', '统一登录未完成', '登录链接已失效'].entries()) {
      await page.goto(`/callback?code=test-${index}&state=state-${index}`);
      await expect(page.getByRole('status')).toContainText(message);
      await expect(page.getByRole('link', { name: '返回账号登录' })).toHaveAttribute('href', '/login');
      expect(await page.evaluate(() => localStorage.getItem('access_token'))).toBeNull();
    }
    await page.goto('/callback?error=access_denied&state=unused');
    await expect(page.getByRole('status')).toContainText('登录链接已失效');
    expect(attempts).toBe(3);
  });
});

test('local login keeps the console header geometry on short windows and phones', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  await page.goto('/login?admin');
  const mark = page.locator('.ops-login-mark');
  const selector = page.locator('.gva-theme-mode-selector');
  await expect(mark).toBeVisible();
  const controls = page.locator('.gva-login-content > header button');
  await expect(controls).toHaveCount(3);
  expect(await controls.evaluateAll((buttons) => buttons.map((button) => button.getAttribute('value')))).toEqual(['light', 'dark', 'auto']);
  for (const [width, height, inset, top, logoHeight, fontSize, iconSize] of [
    [1280, 635, 58, 50, 38, 26, 16],
    [1280, 761, 58, 50, 38, 26, 16],
    [768, 620, 36, 34, 38, 26, 16],
    [320, 568, 320 * 0.066, 23, 32, 22, 18],
  ]) {
    await page.setViewportSize({ width, height });
    const logo = (await mark.boundingBox())!;
    const mode = (await selector.boundingBox())!;
    const brand = (await page.locator('.ops-login-brand').boundingBox())!;
    expect(logo.x).toBeCloseTo(inset, 1);
    expect(logo.height).toBe(logoHeight);
    expect(mode.y).toBe(top);
    expect(mode.x + mode.width).toBeCloseTo(width - inset, 1);
    expect(logo.y + logo.height / 2).toBeCloseTo(mode.y + mode.height / 2, 1);
    expect(brand.x + brand.width).toBeLessThan(mode.x);
    await expect(page.locator('.ops-login-brand')).toHaveCSS('font-size', fontSize + 'px');
    await expect(selector.locator('svg').first()).toHaveCSS('width', iconSize + 'px');
  }
});

test('login services are aligned and unavailable options retain the current service', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  await page.goto('/login?admin');
  const services = page.getByRole('navigation', { name: '运维系统' });
  const infrastructure = services.getByRole('button', { name: /基础架构运维/ });
  const compute = services.getByRole('button', { name: /算力运维/ });
  const database = services.getByRole('button', { name: /数据库运维/ });

  await expect(services.getByRole('button')).toHaveCount(3);
  const iconOffsets = await services.locator('button').evaluateAll((buttons) =>
    buttons.map((button) => button.querySelector('.ops-login-service-icon')!.getBoundingClientRect().left - button.getBoundingClientRect().left),
  );
  expect(iconOffsets).toHaveLength(3);
  expect(Math.max(...iconOffsets) - Math.min(...iconOffsets)).toBeLessThan(1);

  await compute.click();
  await expect(services.getByRole('status')).toContainText('未开通该运维服务，请联系致腾客服咨询');
  await expect(infrastructure).toHaveAttribute('aria-pressed', 'true');
  await expect(compute).toHaveAttribute('aria-pressed', 'false');

  await page.setViewportSize({ width: 320, height: 480 });
  await database.scrollIntoViewIfNeeded();
  await expect(database).toBeInViewport();
  await database.press('Enter');
  await expect(database).toHaveAttribute('aria-pressed', 'false');
  await expect(services.getByRole('status')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
});

test('configured OIDC and local login use their separate real entry points', async ({ page, request }) => {
  const { dat } = await (await request.get('/api/n9e/auth/sso-config')).json();
  test.skip(!dat?.oidcDisplayName, 'This preview has no OIDC provider');
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  const entrance = '/login?redirect=%2Fdashboards';
  const handoff = await request.get(entrance, { maxRedirects: 0 });
  if (handoff.status() === 302) {
    expect(handoff.headers()['cache-control']).toBe('no-store');
    expect(handoff.headers()['referrer-policy']).toBe('no-referrer');
    const destination = new URL(handoff.headers().location);
    if (destination.pathname === '/login') {
      // A LAN ticket can only be redeemed on the configured HTTPS origin.
      expect(destination.protocol).toBe('https:');
      expect(destination.searchParams.has('launch') || destination.searchParams.get('sso') === 'oidc').toBe(true);
    } else {
      expect(destination.searchParams.get('prompt')).toBe('login');
      expect(destination.searchParams.get('response_type')).toBe('code');
      expect(destination.searchParams.get('code_challenge_method')).toBe('S256');
    }
    await page.goto(entrance + '&admin');
    await expect(page.locator('#password')).toBeVisible();
    await expect(page.getByRole('heading', { name: '本地管理员登录' })).toBeVisible();
    // Test the manual switch without following a cross-site flow on CI.
    await page.route((url) => url.pathname === '/login' && !url.searchParams.has('admin'), (route) => route.fulfill({ body: 'Login entry' }));
    await page.getByRole('link', { name: /返回账号登录|Back to account login/ }).click();
    await expect(page).toHaveURL(new URL(entrance, process.env.N9E_E2E_BASE_URL!).href);
    return;
  }
  await page.goto('/login?redirect=%2Fdashboards');
  await expect(page.getByRole('button', { name: '使用运维账号登录' })).toBeVisible();
  await expect(page.locator('#password')).toHaveCount(0);

  await page.getByRole('link', { name: /本地管理员登录/ }).click();
  await expect(page.getByRole('heading', { name: '本地管理员登录' })).toBeVisible();
  await expect(page.locator('#password')).toBeVisible();
  expect(new URL(page.url()).searchParams.get('redirect')).toBe('/dashboards');

  await page.getByRole('link', { name: /返回账号登录/ }).click();
  const oidc = page.getByRole('button', { name: '使用运维账号登录' });
  await expect(oidc).toBeVisible();
  await expect(page.locator('#password')).toHaveCount(0);

  const appOrigin = new URL(page.url()).origin;
  await page.route((url) => url.origin !== appOrigin, (route) => route.fulfill({ body: 'SSO authorization page' }));
  const [response, navigation] = await Promise.all([
    page.waitForResponse((res) => new URL(res.url()).pathname === '/api/n9e/auth/redirect'),
    page.waitForRequest((req) => req.isNavigationRequest() && new URL(req.url()).origin !== appOrigin),
    oidc.click(),
  ]);
  expect(response.ok()).toBe(true);
  expect(new URL(response.url()).searchParams.get('redirect')).toBe('/dashboards');
  const destination = new URL(navigation.url());
  expect(destination.searchParams.get('response_type')).toBe('code');
  await page.waitForURL((url) => url.origin === destination.origin && url.pathname === destination.pathname);
});

test('shows a waiting message before the login scripts are available and clears it after loading', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  await page.clock.install();
  let releaseScripts!: () => void;
  const blocked = new Promise<void>((resolve) => {
    releaseScripts = resolve;
  });
  await page.route('**/assets/*.js', async (route) => {
    await blocked;
    await route.continue();
  });
  const loader = page.locator('#app-loading');
  try {
    await page.goto('/login?admin', { waitUntil: 'commit' });
    await expect(loader.getByText('正在加载页面…')).toBeVisible();
    await expect(page.locator('#username')).toHaveCount(0);
    await page.clock.fastForward(5100);
    await expect(loader.getByText(/网络较慢，页面仍在加载/)).toBeVisible();
    await expect(loader.getByRole('link', { name: '重新加载' })).toBeVisible();
  } finally {
    releaseScripts();
  }

  await expect(page.locator('#username')).toBeVisible();
  await expect(loader).toHaveCount(0);
});

test('a failed login bootstrap offers a reload that recovers the page', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  let failScripts = true;
  await page.route('**/assets/*.js', (route) => (failScripts ? route.abort('failed') : route.continue()));
  await page.goto('/login?admin');
  const loader = page.locator('#app-loading');
  await expect(loader.getByText('页面加载失败，请重新加载。')).toBeVisible();
  failScripts = false;
  await loader.getByRole('link', { name: '重新加载' }).click();
  await expect(page.locator('#username')).toBeVisible();
  await expect(loader).toHaveCount(0);
});

test('a cold login only loads the sign-in entry and its dependencies', async ({ page }) => {
  const paths: string[] = [];
  page.on('request', (request) => paths.push(new URL(request.url()).pathname));
  await page.goto('/login?admin');
  await expect(page.locator('#username')).toBeVisible();
  await expect(page.locator('#app-loading')).toHaveCount(0);

  for (const file of ['node-sql-parser', 'placement.min.js', 'iconfont.js', 'widget.js']) {
    expect(paths.some((path) => path.includes(file)), file).toBe(false);
  }
  const bytes = await page.evaluate(() =>
    (performance.getEntriesByType('resource') as PerformanceResourceTiming[])
      .filter((resource) => /\.(?:js|css)$/.test(new URL(resource.name).pathname))
      .reduce((sum, resource) => sum + resource.encodedBodySize, 0),
  );
  expect(bytes).toBeGreaterThan(0);
  expect(bytes).toBeLessThan(1024 * 1024);
});

test('local login remains usable while the rack image loads and remembers the chosen theme', async ({ page }) => {
  let releaseImage!: () => void;
  const blocked = new Promise<void>((resolve) => {
    releaseImage = resolve;
  });
  await page.addInitScript(() => localStorage.setItem('language', 'zh_CN'));
  await page.emulateMedia({ colorScheme: 'light' });
  await page.route('**/rack-wide-light-*.webp', async (route) => {
    await blocked;
    await route.continue();
  });
  const imageResponse = page.waitForResponse((response) => response.url().includes('rack-wide-light-'));
  const login = page.locator('.ops-login');
  try {
    await page.goto('/login?admin', { waitUntil: 'domcontentloaded' });
    await expect(page.locator('.ops-login-brand')).toHaveText('致慧平台');
    await expect(login).toHaveCSS('background-color', 'rgb(252, 252, 253)');
    await page.locator('#username').fill('theme-check');
    await expect(page.locator('#password')).toBeEditable();
  } finally {
    releaseImage();
  }
  expect((await imageResponse).ok()).toBe(true);
  await page.getByRole('button', { name: '深色', exact: true }).click();
  await expect(login).toHaveAttribute('data-theme', 'dark');
  await expect(page.locator('#username')).toHaveValue('theme-check');
  await expect(page.locator('.ant-input-password-icon')).toHaveCSS('color', 'rgb(163, 164, 179)');
  await page.locator('.ant-input-password-icon').click();
  await expect(page.locator('#password')).toHaveAttribute('type', 'text');
  await page.reload();
  await expect(login).toHaveAttribute('data-theme', 'dark');
  await page.getByRole('button', { name: '跟随系统' }).click();
  await expect(login).toHaveAttribute('data-theme', 'light');
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect(login).toHaveAttribute('data-theme', 'dark');
});

test.describe('managed login recovery', () => {
  test.use({ locale: 'zh-CN' });
  test.beforeEach(async ({ request }) => {
    const entry = await request.get('/login', { maxRedirects: 0 });
    test.skip(entry.status() !== 302, 'This preview does not redirect to managed sign-in');
  });

  test('uses the same scene, theme preference and services without the app bundle', async ({ page }) => {
    const resources: URL[] = [];
    page.on('request', (req) => resources.push(new URL(req.url())));
    await page.emulateMedia({ colorScheme: 'light' });
    await page.goto('/login?launch=expired');
    await expect(page.getByRole('heading', { name: '登录链接已失效' })).toBeVisible();
    const theme = page.locator('.gva-login');
    const selector = page.locator('.gva-theme-mode-selector');
    await expect(page.locator('.ops-login-brand')).toHaveText('致慧平台');
    await expect(theme).toHaveAttribute('data-theme', 'light');
    await expect(page.getByRole('button', { name: /基础架构运维/ })).toHaveAttribute('aria-pressed', 'true');
    await page.getByRole('button', { name: /算力运维/ }).click();
    await expect(page.getByText(/未开通该运维服务/)).toBeVisible();
    await page.getByRole('button', { name: /基础架构运维/ }).click();
    await expect(page.getByText(/未开通该运维服务/)).toHaveCount(0);
    await page.getByRole('button', { name: '深色', exact: true }).click();
    await expect(theme).toHaveAttribute('data-theme', 'dark');
    await page.reload();
    await expect(theme).toHaveAttribute('data-theme', 'dark');
    await expect(selector).toHaveCSS('height', '39px');
    expect(resources.some((u) => /rack-wide-dark-.*\.webp$/.test(u.pathname))).toBe(true);
    expect(resources.every((u) => u.origin === new URL(page.url()).origin && !u.pathname.endsWith('.js'))).toBe(true);
    await page.getByRole('button', { name: '跟随系统' }).click();
    await expect(theme).toHaveAttribute('data-theme', 'light');
    await page.emulateMedia({ colorScheme: 'dark' });
    await expect(theme).toHaveAttribute('data-theme', 'dark');
    for (const [width, height, inset, top] of [[1280, 635, 58, 50], [768, 620, 36, 34], [320, 568, 320 * 0.066, 23]]) {
      await page.setViewportSize({ width, height });
      const logo = (await page.locator('.ops-login-mark').boundingBox())!;
      const mode = (await selector.boundingBox())!;
      expect(logo.x).toBeCloseTo(inset, 1);
      expect(mode.y).toBe(top);
      expect(mode.x + mode.width).toBeCloseTo(width - inset, 1);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      await expect(page.locator('#login-destination')).toBeInViewport();
    }
  });

  test('gives prompt feedback, protects against repeat clicks and offers recovery on slow navigation', async ({ page }) => {
    await page.clock.install();
    await page.goto('/login?launch=expired&redirect=%2Fdashboards');
    let launches = 0;
    // Keep the recovery page on screen as if navigation were still waiting for the remote site.
    await page.route((url) => url.searchParams.get('sso') === 'oidc', async (route) => {
      launches++;
      await route.fulfill({ status: 204 });
    });
    const login = page.locator('#login-destination');
    await login.click();
    await expect(login).toHaveAttribute('aria-busy', 'true', { timeout: 1200 });
    await expect(login).toContainText('正在连接');
    await login.press('Enter');
    expect(launches).toBe(1);
    await page.clock.fastForward(5100);
    await expect(page.getByText(/响应较慢/)).toBeVisible();
    await expect(login).toContainText('重新连接');
    await login.click();
    await expect.poll(() => launches).toBe(2);
    await page.getByRole('link', { name: /本地管理员登录/ }).click();
    await expect(page.locator('#password')).toBeVisible();
    expect(new URL(page.url()).searchParams.get('redirect')).toBe('/dashboards');
    await page.goBack();
    await expect(login).toHaveText('重试统一登录');
  });

  test('both sign-in links work without JavaScript or the theme stylesheet', async ({ browser, baseURL }) => {
    const page = await browser.newPage({ baseURL, locale: 'en-US', javaScriptEnabled: false });
    try {
      await page.route('**/login-choice.css', (route) => route.abort());
      await page.goto('/login?launch=expired&redirect=%2Ftargets');
      await expect(page.getByRole('link', { name: 'Retry sign-in' })).toHaveAttribute('href', '/login?redirect=%2Ftargets&sso=oidc');
      await expect(page.getByRole('link', { name: /Local administrator login/ })).toHaveAttribute('href', '/login?admin=&redirect=%2Ftargets');
    } finally {
      await page.close();
    }
  });
});
