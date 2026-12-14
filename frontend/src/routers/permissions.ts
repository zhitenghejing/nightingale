// Match the most specific page first. A parent checkbox such as /targets
// never grants CMDB, racks, topology or a neighboring route by substring.
const at = (path: string, route: string) => path === route || path.startsWith(route + '/');
const always = ['/', '/landing', '/403', '/404', '/out-of-service', '/login', '/oauth-consent', '/account/profile/info', '/account/profile/pwd', '/account/profile/token'];
const administration = [
  '/users',
  '/user-groups',
  '/busi-groups',
  '/roles',
  '/system',
  '/ai-config',
  '/settings',
  '/help/notification-settings',
  '/contacts',
  '/account/profile/pwd',
  '/account/profile/token',
  '/oauth-consent',
];
const aliases = {
  '/event-pipeline-executions': '/event-pipelines-executions',
  '/dashboard': '/dashboards',
  '/chart': '/dashboards',
  '/embedded-product': '/embedded-products',
  '/embedded-dashboards': '/dashboards',
  '/alert-aggr-events': '/alert-cur-events',
  '/log/explorer-ng': '/log/explorer',
  '/log/explorer-legacy': '/log/explorer',
  '/settings/datasource/edit': '/datasources/manage',
  '/settings/infrastructure/add': '/targets/put',
  '/settings/source': '/datasources',
};

export function canVisit(pathname: string, permissions: string[], managed = false, search = '') {
  const path = pathname.toLowerCase().replace(/\/+$/, '') || '/';
  const has = (operation: string) => permissions.includes(operation);
  if (at(path, '/notification-channels/external-tasks')) return false;
  if (managed && administration.some((prefix) => at(path, prefix))) return false;
  if (always.includes(path) || at(path, '/callback')) return true;
  for (const [prefix, operation] of Object.entries(aliases)) {
    if (at(path, prefix)) return has(operation);
  }
  for (const prefix of ['/targets/topology', '/targets/cmdb', '/targets/racks', '/archives', '/ops/knowledge', '/ops/cases', '/event-pipelines-executions', '/nightingale-ai']) {
    if (at(path, prefix)) return has(prefix);
  }
  if (path.startsWith('/datasources/')) return has('/datasources') && has('/datasources/manage');
  if (at(path, '/job-task')) return has('/job-tasks') && (!managed || has('/job-tasks/add'));
  if (path === '/job-tpls/add/task') return has('/job-tasks/add');
  if (/^\/job-tpls\/[^/]+\/(clone|modify)$/.test(path)) return has('/job-tpls') && has(path.endsWith('/clone') ? '/job-tpls/add' : '/job-tpls/put');
  const form = path.match(
    /^\/(alert-rules|alert-mutes|alert-subscribes|recording-rules|job-tpls|job-tasks|notification-rules|notification-channels|event-pipelines)\/(edit|add)(?:\/|$)/,
  );
  if (form) {
    const base = '/' + form[1];
    const cloning =
      new URLSearchParams(search).get('mode') === 'clone' && ['alert-rules', 'alert-mutes', 'alert-subscribes', 'notification-rules', 'notification-channels'].includes(form[1]);
    return has(base) && has(base + (form[2] === 'add' || cloning ? '/add' : '/put'));
  }
  return permissions.some((key) => key.startsWith('/') && at(path, key));
}
