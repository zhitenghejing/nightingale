import { buildRule, readRule, sample, simulate } from './metricRule';
const m = { name: 'CPU 使用率', standard_code: 'os_linux_x86arm_ssh_cpu_usage_percent', expression: '100 * linux_ssh_cpu_usage_ratio{cpu="all"}', unit: 'percent', note: '' };
const condition = { code: m.standard_code, operator: '>' as const, threshold: 90 };
test('native rule round trip and linked edits keep resource and notification identities', () => {
  const row = buildRule(undefined, [m], 'CPU', 300, 1, condition);
  const rule = JSON.parse(row.content);
  expect(rule.rule_config.queries[0]).toEqual({ severity: 1, unit: 'percent', prom_ql: '(' + m.expression + ') > 90' });
  rule.notify_rule_ids = [18];
  const original = { ...row, id: 42, metric_condition: undefined, content: JSON.stringify(rule) };
  expect(readRule(original, [m])?.condition).toEqual(condition);
  const updated = buildRule(original, [m], 'updated', 120, 3, { ...condition, threshold: 95.5 });
  expect(updated.id).toBe(42);
  expect(JSON.parse(updated.content)).toMatchObject({
    name: 'updated',
    notify_rule_ids: [18],
    prom_for_duration: 120,
    rule_config: { queries: [{ prom_ql: '(' + m.expression + ') > 95.5', severity: 3 }] },
  });
  expect(() => buildRule(row, [], 'test', 300, 2, condition)).toThrow();
});
test('combined rules never become a single threshold', () => {
  const row = buildRule(undefined, [m], 'combined', 60, 2, condition);
  const rule = JSON.parse(row.content);
  const expr = 'absent_over_time(up[5m]) or (' + m.expression + ') > 90';
  rule.rule_config.queries[0].prom_ql = expr;
  const existing = { ...row, content: JSON.stringify(rule), metric_condition: undefined };
  expect(readRule(existing, [m])?.condition).toBeUndefined();
  expect(readRule(buildRule(existing, [m], existing.name, 120, 1), [m])?.query.prom_ql).toEqual(expr);
});
test('preview requires uninterrupted samples and honors the comparison boundary', () => {
  expect(simulate(sample, '>', 90, 300)).toMatchObject({ start: 24, elapsed: 360, firing: true });
  expect(simulate(sample, '>', 90, 420).firing).toBe(false);
  expect(simulate([91, 90, 91], '>', 90, 60).firing).toBe(false);
  expect(simulate([91, 90, 91], '>=', 90, 120).firing).toBe(true);
  expect(simulate([90], '<', 90, 0).firing).toBe(false);
});

test('S4 stays editable when reopening a threshold rule', () => {
  const row = buildRule(undefined, [m], 'CPU', 300, 4, condition);
  expect(readRule(row, [m])?.query.severity).toBe(4);
  expect(readRule(buildRule(row, [m], 'CPU', 60, 4, condition), [m])?.condition).toEqual(condition);
});
