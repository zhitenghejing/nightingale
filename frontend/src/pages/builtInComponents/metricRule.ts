import { severities } from '@/utils/alertSeverity';
import type { ProfileMetric } from '@/services/collection';
import type { MetricCondition, PackResource } from './catalog';

export const operators = { '>': '大于', '>=': '大于等于', '<': '小于', '<=': '小于等于', '==': '等于', '!=': '不等于' };
export const metricLabel = (m: ProfileMetric) => (m.translation as { lang: string; name: string }[] | undefined)?.find((t) => t.lang === 'zh_CN')?.name || m.name;
export const metricUnit = (m: ProfileMetric) => (m.unit === 'percent' ? '%' : m.unit === 'none' ? '' : m.unit || '');

export function readRule(row: PackResource, metrics: ProfileMetric[]) {
  try {
    const rule = JSON.parse(row.content);
    const cfg = rule.rule_config;
    if (rule.cate !== 'prometheus' || cfg?.version !== 'v1' || cfg.queries?.length !== 1 || cfg.triggers?.length) return;
    const query = cfg.queries[0];
    if (typeof query.prom_ql !== 'string' || !severities.includes(query.severity)) return;
    const condition = row.metric_condition || readComparison(query.prom_ql, metrics)?.condition;
    return { rule, query, condition };
  } catch {
    return undefined;
  }
}

export function buildRule(row: PackResource | undefined, metrics: ProfileMetric[], name: string, seconds: number, severity: number, condition?: MetricCondition): PackResource {
  const original = row && readRule(row, metrics);
  if (row && !original) throw Error('请使用原生 JSON 编辑此规则');
  const rule = original?.rule || {
    cate: 'prometheus',
    prod: 'metric',
    disabled: 0,
    prom_eval_interval: 15,
    rule_config: { version: 'v1', queries: [{}] },
    notify_version: 1,
    notify_rule_ids: [],
    notify_recovered: 1,
    notify_repeat_step: 60,
    annotations: { action: '检查设备状态和采集样本，确认是否超过配置的阈值。' },
    enable_stimes: ['00:00'],
    enable_etimes: ['23:59'],
    enable_days_of_weeks: [['0', '1', '2', '3', '4', '5', '6']],
  };
  const q = rule.rule_config.queries[0];
  if (condition) {
    const m = metrics.find((m) => m.standard_code === condition.code);
    if (!m?.expression.trim() || !Number.isFinite(condition.threshold)) throw Error('请选择有效指标并填写阈值');
    q.prom_ql = '(' + m.expression + ') ' + condition.operator + ' ' + condition.threshold;
    q.unit = m.unit || 'none';
  } else if (!original || original.condition) throw Error('请选择标准指标');
  q.severity = severity;
  rule.name = name;
  rule.prom_for_duration = seconds;
  if ('severity' in rule) rule.severity = severity;
  return { id: row?.id || -Date.now(), ...row, name, content: JSON.stringify(rule), metric_condition: condition };
}

export const sample = [42, 49, 47, 54, 61, 55, 57, 52, 38, 45, 55, 67, 62, 66, 74, 71, 63, 57, 61, 68, 79, 75, 83, 87, 91, 93, 94, 92, 96, 95, 93.6];
export function simulate(values: number[], op: MetricCondition['operator'], threshold: number, seconds: number) {
  let start = values.length;
  while (start > 0) {
    const v = values[start - 1];
    if (!{ '>': v > threshold, '>=': v >= threshold, '<': v < threshold, '<=': v <= threshold, '==': v === threshold, '!=': v !== threshold }[op]) break;
    start--;
  }
  const elapsed = (values.length - 1 - start) * 60;
  return { start, elapsed, firing: elapsed >= seconds };
}

export function metricExample(m?: ProfileMetric) {
  if (m?.standard_code?.endsWith('_health')) return { values: sample.map((_, i) => (i < 24 ? 1 : 2)), threshold: 2, op: '>=' as const };
  if (m?.standard_code?.endsWith('_up')) return { values: sample.map((_, i) => (i < 24 ? 1 : 0)), threshold: 0, op: '==' as const };
  if (m?.standard_code?.endsWith('_cpu_count')) return { values: sample.map((_, i) => (i < 24 ? 2 : 1)), threshold: 2, op: '<' as const };
  return { values: sample, threshold: 90, op: '>' as const };
}

// Recognise only an entire metric expression followed by a numeric comparison.
export function readComparison(expression: string, metrics: ProfileMetric[]) {
  const match = expression.trim().match(/^([\s\S]+?)\s*(>=|<=|==|!=|>|<)\s*(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)$/);
  if (!match || !Number.isFinite(Number(match[3]))) return;
  const metric = metrics.find((m) => m.standard_code && (match[1] === m.expression || match[1] === '(' + m.expression + ')'));
  if (!metric?.standard_code) return;
  const condition: MetricCondition = { code: metric.standard_code, operator: match[2] as MetricCondition['operator'], threshold: Number(match[3]) };
  return { metric, condition, left: match[1] };
}
