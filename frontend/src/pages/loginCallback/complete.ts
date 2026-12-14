import { basePrefix } from '@/utils/basePrefix';
import { loginEntryPath, loginReturnPath } from '@/utils/loginNavigation';
import { LOGIN_NAME } from '@/pages/login/constants';

// Keep this on the small bootstrap entry. Importing the normal request client
// here would make the one-time code wait for React, Ant Design and the app.
export async function completeOIDCLogin(): Promise<boolean> {
  const params = new URLSearchParams(location.search);
  const code = params.get('code');
  const state = params.get('state');
  // A reload or the Back button must not submit the same authorization code twice.
  history.replaceState(null, '', location.pathname);

  document.title = LOGIN_NAME;
  const zh = document.documentElement.lang.startsWith('zh');
  const loading = document.getElementById('app-loading')!;
  const status = loading.querySelector<HTMLElement>('p[data-phase="loading"]')!;
  const retry = loading.querySelector<HTMLAnchorElement>('a[data-phase="failed"]')!;
  const fail = (message: string) => {
    loading.querySelector<HTMLElement>('p[data-phase="failed"]')!.textContent = message;
    retry.href = loginEntryPath;
    retry.textContent = zh ? '返回账号登录' : 'Back to account login';
    loading.dataset.state = 'failed';
    return false;
  };

  const storageError = zh ? '无法保存登录状态，请允许本站使用浏览器存储后重试。' : 'Allow storage for this site and sign in again.';
  try {
    const theme = localStorage.getItem('nightingale.login.theme');
    const dark = theme === 'dark' || (theme !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches);
    loading.dataset.loginTheme = dark ? 'dark' : 'light';
  } catch {
    return fail(storageError);
  }

  const expired = zh ? '登录链接已失效，请重新登录。' : 'This sign-in link has expired. Please sign in again.';
  if (params.has('error') || !code || !state || params.getAll('code').length !== 1 || params.getAll('state').length !== 1) {
    return fail(expired);
  }

  // Keep the generic app reload action hidden while the code is being consumed.
  loading.dataset.state = 'verifying';
  status.textContent = zh ? '正在验证统一账号…' : 'Verifying your account…';
  let result;
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 45000);
  try {
    const query = new URLSearchParams({ code, state });
    const response = await fetch(`${basePrefix}/api/n9e/auth/callback?${query}`, {
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal: controller.signal,
    });
    if (!response.ok) throw new Error();
    result = await response.json();
  } catch {
    return fail(zh ? '暂时无法连接登录服务，请重新登录。' : 'Could not reach the sign-in service. Please sign in again.');
  } finally {
    clearTimeout(timeout);
  }

  if (result?.err === 'site access not approved') {
    return fail(zh ? '账号暂时无法访问本站，请联系管理员核对员工名册和站点权限。' : 'Site access was denied. Ask your administrator to check your enrollment.');
  }
  if (result?.err === 'invalid OIDC transaction' || result?.err === 'invalid OIDC browser state') {
    return fail(expired);
  }
  const session = result?.dat;
  if (result?.err !== '' || typeof session?.access_token !== 'string' || !session.access_token || typeof session.refresh_token !== 'string' || !session.refresh_token) {
    return fail(zh ? '统一登录未完成，请重新登录。' : 'Sign-in did not complete. Please sign in again.');
  }

  try {
    localStorage.setItem('access_token', session.access_token);
    try {
      localStorage.setItem('refresh_token', session.refresh_token);
    } catch {
      localStorage.removeItem('access_token');
      localStorage.removeItem('refresh_token');
      return fail(storageError);
    }
  } catch {
    return fail(storageError);
  }

  // Only the server knows the destination bound to this transaction. Retain
  // normal document navigation for deep links and non-SPA destinations.
  const destination = loginReturnPath(session.redirect);
  if (destination !== `${basePrefix}/`) {
    location.replace(destination);
    return false;
  }
  history.replaceState(null, '', destination);
  status.textContent = zh ? '登录成功，正在打开致慧平台…' : 'Signed in. Opening the platform…';
  loading.querySelector<HTMLElement>('p[data-phase="slow"]')!.textContent = zh
    ? '登录成功，平台资源加载较慢。你可以继续等待或重新加载。'
    : 'Signed in. The platform is still loading. You can wait or reload the page.';
  loading.dataset.state = 'loading';
  // The document's original timer may have expired during verification.
  window.setTimeout(() => {
    if (loading.isConnected && loading.dataset.state === 'loading') loading.dataset.state = 'slow';
  }, 5000);
  return true;
}
