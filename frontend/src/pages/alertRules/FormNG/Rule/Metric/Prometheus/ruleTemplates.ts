import type { AlertTemplate, MetricCondition } from '@/pages/builtInComponents/catalog';
import { readComparison, readRule, simulate } from '@/pages/builtInComponents/metricRule';

// Provenance for the editor only. The stored PromQL remains authoritative.
export interface CollectionSource {
  component_id: number;
  version: number;
  standard_code?: string;
  rule_id?: number;
}

export function prepareTemplates(rows: AlertTemplate[]) {
  if (!Array.isArray(rows)) throw new Error('无法读取已发布的采集模板');
  return rows
    .map((row) => ({
      ...row,
      label: [...(row.category_path || []), row.name].join(' / ') + ' · v' + row.version,
      rules: (row.alerts || []).flatMap((alert) => {
        const parsed = readRule(alert, row.metrics);
        if (!parsed?.query.prom_ql.trim() || parsed.query.var_enabled) return [];
        const { prom_ql, unit, severity } = parsed.query;
        const source: CollectionSource = { component_id: row.component_id, version: row.version, rule_id: alert.id, standard_code: parsed.condition?.code };
        return [{ source, name: alert.name, prom_ql: prom_ql as string, unit: unit || 'none', severity: severity as number, seconds: parsed.rule.prom_for_duration ?? 0 }];
      }),
    }))
    .filter((row) => row.metrics.length || row.rules.length);
}

export type Template = ReturnType<typeof prepareTemplates>[number];
export type Preset = Template['rules'][number];

// Match managed selectors only for display. Never write the stripped expression back.
function withoutScope(expr: string) {
  return expr.replace(/\{([^{}]*)\}/g, (source, labels: string) => {
    const parts = labels.split(',');
    if (!parts.every((p) => /^\w+="[^"\\]*"$/.test(p))) return source;
    const kept = parts.filter((p) => !/^collection_(collector_id|device_id|revision|mode)=/.test(p));
    return kept.length ? '{' + kept.join(',') + '}' : '';
  });
}

export function recognize(query: string, templates: Template[], source?: CollectionSource): {
  template?: Template;
  preset?: Preset;
  comparison?: ReturnType<typeof readComparison>;
  scoped: boolean;
} {
  const scoped = /collection_(device_id|collector_id|revision)\s*=/.test(query);
  const display = scoped ? withoutScope(query) : query;
  const selected = source && templates.find((t) => t.component_id === source.component_id);
  // Never switch to another template merely because it shares the expression.
  const candidates = source ? (selected ? [selected] : []) : templates;
  for (const template of candidates) {
    const metrics = source?.standard_code ? template.metrics.filter((m) => m.standard_code === source.standard_code) : template.metrics;
    const comparison = readComparison(query, metrics);
    if (comparison) return { template, comparison, scoped };
    if (scoped) {
      const scopedMatch = readComparison(
        display,
        metrics.map((m) => ({ ...m, expression: withoutScope(m.expression) })),
      );
      if (scopedMatch) {
        const left = query.trim().replace(/\s*(>=|<=|==|!=|>|<)\s*-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?$/, '');
        return { template, comparison: { ...scopedMatch, left }, scoped };
      }
    }
  }
  for (const template of candidates) {
    const preset = template.rules.find((r) => (source?.rule_id == null || r.source.rule_id === source.rule_id) && (scoped ? withoutScope(r.prom_ql) : r.prom_ql) === display);
    if (preset) return { template, preset, scoped };
  }
  return { scoped };
}

export const durationText = (s: number) => (s && s % 60 === 0 ? s / 60 + ' 分钟' : s + ' 秒');

export function intervalSeconds(cron: string) {
  const m = /^@every (\d+)(s|m|h)$/.exec(cron);
  return m ? Number(m[1]) * ({ s: 1, m: 60, h: 3600 }[m[2]] || 1) : 0;
}

// The plotted samples are one minute apart. Interpolate at each evaluation time,
// aligned to the end of the 30-minute example. Do not assume a cadence for cron.
export function previewTimes(values: number[], condition: MetricCondition, seconds: number, step: number) {
  if (!step || step > 1800) return;
  const timeline: number[] = [];
  for (let t = 1800 % step; t <= 1800; t += step) timeline.push(t);
  const samples = timeline.map((t) => {
    const i = Math.floor(t / 60);
    return values[i] + ((t % 60) / 60) * ((values[i + 1] ?? values[i]) - values[i]);
  });
  const { start } = simulate(samples, condition.operator, condition.threshold, seconds);
  return { start: timeline[start], fire: timeline[start + Math.ceil(seconds / step)] };
}
