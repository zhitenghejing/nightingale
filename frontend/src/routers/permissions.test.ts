import { canVisit } from './permissions';

describe('business page permissions', () => {
  it.each(['/archives', '/ops/knowledge', '/nightingale-ai', '/targets/cmdb', '/roles', '/users', '/event-pipelines-executions', '/system/sso-settings'])(
    'requires a grant for %s, including empty roles',
    (path) => {
      expect(canVisit(path, [])).toBe(false);
      expect(canVisit(path, [path])).toBe(true);
    },
  );
  it('matches pages on route boundaries and keeps write and read actions separate', () => {
    expect(canVisit('/targets/cmdb', ['/targets'])).toBe(false);
    expect(canVisit('/targets/racks', ['/targets'])).toBe(false);
    expect(canVisit('/event-pipelines-executions', ['/event-pipelines'])).toBe(false);
    expect(canVisit('/archives/42/documents/7', ['/archives'])).toBe(true);
    expect(canVisit('/archives/42', ['/archives/add'])).toBe(false);
    expect(canVisit('/alert-rules/edit/42', ['/alert-rules'])).toBe(false);
    expect(canVisit('/alert-rules/edit/42', ['/alert-rules', '/alert-rules/put'])).toBe(true);
    expect(canVisit('/dashboard/12', ['/dashboards'])).toBe(true);
    expect(canVisit('/landing', [])).toBe(true);
    expect(canVisit('/login', [])).toBe(true);
  });
  it('uses the same operation for LAN links and remote gateway links', () => {
    for (const [path, operation] of [
      ['/event-pipeline-executions/detail/12', '/event-pipelines-executions'],
      ['/embedded-products/4', '/embedded-products'],
      ['/embedded-product/4', '/embedded-products'],
      ['/job-task/1/output/9/stdout', '/job-tasks/add'],
    ]) {
      expect(canVisit(path, ['/event-pipelines'], true)).toBe(false);
      expect(canVisit(path, [operation, '/job-tasks'], true)).toBe(true);
    }
    expect(canVisit('/job-task/1/output/9/stdout', ['/job-tasks'], true)).toBe(false);
    expect(canVisit('/help/notification-settings', ['/help/notification-settings'], true)).toBe(false);
  });
  it('requires create for clones and keeps external task controls private', () => {
    expect(canVisit('/alert-rules/edit/2', ['/alert-rules', '/alert-rules/add'], true, '?mode=clone')).toBe(true);
    expect(canVisit('/alert-rules/edit/2', ['/alert-rules', '/alert-rules/put'], true, '?mode=clone')).toBe(false);
    expect(canVisit('/notification-channels/external-tasks', ['/notification-channels'], true)).toBe(false);
  });
  it('keeps administration private even when a mapped custom role has administration grants', () => {
    for (const path of ['/roles', '/users', '/busi-groups', '/user-groups', '/system/site-settings', '/ai-config/skills', '/account/profile/token']) {
      expect(canVisit(path, [path], true)).toBe(false);
    }
    expect(canVisit('/users', ['/users'], false)).toBe(true);
  });
});
