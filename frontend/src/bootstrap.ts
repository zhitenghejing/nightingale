import { basePrefix } from './utils/basePrefix';
import { managedSiteSession } from './utils/managedSite';
import { completeOIDCLogin } from './pages/loginCallback/complete';

// On a cold visit, avoid loading the dashboard just to find out we need to
// sign in. A proxy or a cookie may authenticate a browser with no tokens.
async function needsLogin() {
  try {
    if (localStorage.getItem('access_token') || localStorage.getItem('refresh_token')) return false;
    const profile = await fetch(`${basePrefix}/api/n9e/self/profile`, {
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'manual',
      signal: AbortSignal.timeout(2000),
    });
    return profile.status === 401;
  } catch {
    // Let the app handle unavailable storage, an offline server or a timeout.
    return false;
  }
}

function loadLegacyScript(path: string) {
  return new Promise<void>((resolve) => {
    const script = document.createElement('script');
    script.src = basePrefix + path;
    script.onload = () => resolve();
    script.onerror = () => resolve();
    document.head.append(script);
  });
}

async function boot() {
  const path = window.location.pathname.replace(/\/$/, '');
  const useFullApp = import.meta.env.MODE === 'advanced' || import.meta.env.VITE_IS_PRO === 'true' || import.meta.env.VITE_IS_ENT === 'true';
  if (!useFullApp && !managedSiteSession && path === `${basePrefix}/callback`) {
    if (!(await completeOIDCLogin())) return;
  }
  if (!useFullApp && path === `${basePrefix}/login`) {
    const { mountLogin } = await import('./loginEntry');
    await mountLogin();
    return;
  }

  if (!useFullApp && !managedSiteSession && path === basePrefix && !location.search && !location.hash && (await needsLogin())) {
    location.replace(`${basePrefix}/login`);
    return;
  }

  // These globals are only used by the dashboard, chart and SQL features.
  const [{ mountApp }] = await Promise.all([import('./main'), loadLegacyScript('/js/node-sql-parser@4.10.0_umd_mysql.umd.js'), loadLegacyScript('/js/placement.min.js')]);
  mountApp();

  if (!import.meta.env.VITE_IS_PRO) {
    void loadLegacyScript('/js/widget.js');
  }
}

void boot().catch((error) => {
  const loading = document.getElementById('app-loading');
  if (loading) loading.dataset.state = 'failed';
  console.error('Page startup failed', error);
});
