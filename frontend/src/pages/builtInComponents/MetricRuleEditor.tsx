import React, { useState } from 'react';
import { Alert, Button, Input, InputNumber, Modal, Select, Tag, Typography, message } from 'antd';
import type { ProfileMetric } from '@/services/collection';
import SeverityLabel, { severityChoices } from '@/components/SeverityLabel';
import { getAlertSeverityName, severityStyle } from '@/utils/alertSeverity';
import type { MetricCondition, PackResource } from './catalog';
import { buildRule, metricLabel, metricUnit, operators, readRule, sample, simulate } from './metricRule';
import './MetricRuleEditor.less';

interface Props {
  metrics: ProfileMetric[];
  row?: PackResource;
  initialCode?: string;
  onCancel: () => void;
  onApply: (value: PackResource) => void;
}
const segmentLabels: Record<string, string> = {
  os: '主机系统',
  server: '机架式服务器',
  linux: 'Linux',
  windows: 'Windows',
  hpe: '惠普',
  x86arm: 'x86/ARM',
  x86: 'x86',
  proliant: 'ProLiant',
  ssh: 'SSH',
  snmp: 'SNMP',
  ilo: 'iLO',
};
const time = (minute: number) => '14:' + String(minute).padStart(2, '0');
const x = (i: number) => 42 + i * 16;
function example(m: ProfileMetric) {
  if (m.standard_code?.endsWith('_health')) return { values: sample.map((_, i) => (i < 24 ? 1 : 2)), threshold: 2, op: '>=' as const };
  if (m.standard_code?.endsWith('_up')) return { values: sample.map((_, i) => (i < 24 ? 1 : 0)), threshold: 0, op: '==' as const };
  if (m.standard_code?.endsWith('_cpu_count')) return { values: sample.map((_, i) => (i < 24 ? 2 : 1)), threshold: 2, op: '<' as const };
  return { values: sample, threshold: 90, op: '>' as const };
}
function Preview({ metric, condition, seconds, severity }: { metric: ProfileMetric; condition: MetricCondition; seconds: number; severity: number }) {
  const values = example(metric).values;
  const unit = metricUnit(metric);
  const { operator, threshold } = condition;
  const { start, elapsed, firing } = simulate(values, operator, threshold, seconds);
  const lo = Math.min(0, threshold),
    hi = Math.max(...values, threshold, values === sample ? 100 : 3);
  const y = (v: number) => 131 - ((v - lo) / (hi - lo)) * 110;
  const line = values.map((v, i) => x(i) + ',' + y(v)).join(' ');
  const { backgroundColor } = severityStyle(severity);
  const trigger = start + Math.floor(seconds / 60);
  return (
    <>
      <div className='metric-rule-heading'>
        <h3>触发预览</h3>
        <span>模拟数据 · 每分钟一个样本</span>
      </div>
      <div className='metric-rule-status'>
        <strong>
          {values[values.length - 1]}
          {unit}
        </strong>
        {firing ? (
          <SeverityLabel severity={severity} filled>已触发{getAlertSeverityName(severity)}</SeverityLabel>
        ) : (
          <Tag color={elapsed >= 0 ? 'orange' : 'green'}>{elapsed >= 0 ? '等待满足时长' : '当前正常'}</Tag>
        )}
      </div>
      <svg viewBox='0 0 550 166' role='img' aria-label={'模拟趋势，阈值 ' + threshold + unit}>
        {[0, 1, 2, 3, 4].map((i) => {
          const v = lo + ((hi - lo) * i) / 4;
          return (
            <g key={i}>
              <text x={36} y={y(v) + 4} textAnchor='end'>
                {Number(v.toPrecision(3))}
              </text>
              <path d={'M42 ' + y(v) + 'h480'} stroke='var(--fc-border-color)' />
            </g>
          );
        })}
        {[0, 5, 10, 15, 20, 25, 30].map((i) => (
          <text key={i} x={x(i)} y={155} textAnchor='middle'>
            {time(i)}
          </text>
        ))}
        {elapsed >= 0 && <rect x={x(start)} y={13} width={x(30) - x(start)} height={118} fill={backgroundColor} opacity={0.12} />}
        <polygon points={'42,131 ' + line + ' 522,131'} fill='#366ef5' opacity={0.12} />
        <polyline points={line} stroke='#366ef5' strokeWidth={2.6} strokeLinejoin='round' fill='none' />
        <path d={'M42 ' + y(threshold) + 'H522'} stroke={backgroundColor} strokeWidth={1.6} strokeDasharray='5 4' />
        <text x={52} y={y(threshold) - 6} className='threshold' style={{ fill: backgroundColor }}>
          阈值 {threshold}
          {unit}
        </text>
        <circle cx={522} cy={y(values[30])} r={4} fill={firing ? backgroundColor : '#366ef5'} />
      </svg>
      <div>
        {elapsed < 0
          ? '当前模拟值未满足告警条件。'
          : time(start) +
            ' 起满足条件，' +
            (firing ? time(trigger) + (seconds % 60 ? ':' + String(seconds % 60).padStart(2, '0') : '') + ' 触发告警。' : '已持续 ' + elapsed / 60 + ' 分钟。')}
      </div>
    </>
  );
}
export default function MetricRuleEditor({ metrics, row, initialCode, onCancel, onApply }: Props) {
  const choices = metrics.filter((m) => m.standard_code);
  const old = row && readRule(row, metrics);
  const complex = !!row && !old?.condition;
  const first =
    choices.find((m) => m.standard_code === initialCode) ||
    choices.find((m) => m.standard_code?.endsWith('_cpu_usage_percent')) ||
    choices.find((m) => m.standard_code?.endsWith('_system_health')) ||
    choices[0];
  const [code, setCode] = useState(old?.condition?.code || first?.standard_code);
  const metric = choices.find((m) => m.standard_code === code);
  const [op, setOp] = useState<MetricCondition['operator']>(old?.condition?.operator || example(first).op);
  const [threshold, setThreshold] = useState<number | null>(old?.condition?.threshold ?? example(first).threshold);
  const initialSeconds = old?.rule.prom_for_duration ?? 300;
  const [duration, setDuration] = useState<number | null>(initialSeconds % 60 ? initialSeconds : initialSeconds / 60);
  const [factor, setFactor] = useState(initialSeconds % 60 ? 1 : 60);
  const [severity, setSeverity] = useState<number>(old?.query.severity || 1);
  const [name, setName] = useState<string | undefined>(row?.name);
  const seconds = (duration ?? 0) * factor;
  const unit = metric ? metricUnit(metric) : '';
  const validTime = duration !== null && Number.isInteger(seconds) && seconds >= 0 && seconds <= 2147483647;
  const validValue = threshold !== null && Number.isFinite(threshold) && (!code?.endsWith('_cpu_usage_percent') || (threshold >= 0 && threshold <= 100));
  const condition = metric && code && validValue && !complex ? { code, operator: op, threshold: threshold! } : undefined;
  const generated = metric ? metricLabel(metric) + ' ' + operators[op] + ' ' + (threshold ?? '') + unit : '';
  const currentName = name ?? generated;
  const ready = currentName.trim() && validTime && (complex || condition);
  const parts = code?.split('_') || [];
  const save = () => {
    if (!ready) return;
    try {
      onApply(buildRule(row, metrics, currentName.trim(), seconds, severity, condition));
    } catch (e) {
      message.error((e as Error).message);
    }
  };
  return (
    <Modal
      width={1110}
      visible
      centered
      maskClosable={false}
      title={row ? '编辑告警规则模板' : '添加告警规则'}
      className='metric-rule-modal'
      onCancel={onCancel}
      footer={
        <div className='metric-rule-footer'>
          <span>模拟数据仅用于预览。应用后请保存草稿或发布新版本。</span>
          <Button onClick={onCancel}>取消</Button>
          <Button type='primary' disabled={!ready} onClick={save}>
            应用到草稿
          </Button>
        </div>
      }
    >
      <div className='metric-rule-definition'>
        <div className='metric-rule-heading'>
          <h3>{complex ? '组合规则' : '指标定义'}</h3>
          {!complex && <span>目录编码固定，不随显示名称改变</span>}
        </div>
        {!complex && (
          <div className='metric-rule-path'>
            {['一级目录 · 类型', '二级目录 · 品牌', '三级目录 · 系列', '采集方式'].map((title, i) => (
              <div key={title}>
                <span>{title}</span>
                <div>
                  {segmentLabels[parts[i]] || parts[i]}
                  <code>{parts[i]}</code>
                </div>
              </div>
            ))}
          </div>
        )}
        <div className='metric-rule-fields'>
          {!complex && (
            <label>
              指标项
              <Select
                aria-label='指标项'
                showSearch
                optionFilterProp='label'
                value={metric?.standard_code}
                options={choices.map((m) => ({ value: m.standard_code, label: metricLabel(m) + ' · ' + m.standard_code }))}
                onChange={(value) => {
                  const next = choices.find((m) => m.standard_code === value)!;
                  setCode(value);
                  setOp(example(next).op);
                  setThreshold(example(next).threshold);
                  if (name === row?.name) setName(undefined);
                }}
              />
            </label>
          )}
          <label>
            规则名称
            <Input aria-label='规则名称' value={currentName} maxLength={191} onChange={(e) => setName(e.target.value)} />
          </label>
        </div>
        {!complex && metric && (
          <div className='metric-rule-code'>
            <span>标准指标编码</span>
            <Typography.Text copyable={{ text: code }}>
              <b>{code}</b>
            </Typography.Text>
            <span>查询表达式</span>
            <code>{metric.expression}</code>
            {code === 'os_linux_x86arm_ssh_cpu_usage_percent' && (
              <>
                <span>单位换算</span>
                <span>整机 CPU 使用率，原始比例 0.936 × 100 = 93.6%</span>
              </>
            )}
          </div>
        )}
      </div>
      <div className='metric-rule-split'>
        <section>
          <h3>告警规则</h3>
          <div className='metric-rule-fields'>
            {!complex && (
              <>
                <label>
                  判断条件
                  <Select
                    aria-label='判断条件'
                    value={op}
                    options={Object.entries(operators).map(([value, label]) => ({ value, label: label + ' ' + value }))}
                    onChange={(v) => {
                      setOp(v);
                      if (name === row?.name) setName(undefined);
                    }}
                  />
                </label>
                <label>
                  触发阈值
                  <InputNumber
                    aria-label='触发阈值'
                    value={threshold}
                    addonAfter={unit || undefined}
                    onChange={(v) => {
                      setThreshold(v);
                      if (name === row?.name) setName(undefined);
                    }}
                  />
                </label>
              </>
            )}
            <label>
              持续时间
              <InputNumber
                aria-label='持续时间'
                min={0}
                value={duration}
                onChange={(v) => setDuration(v === null ? null : Number(v))}
                addonAfter={
                  <Select
                    aria-label='时间单位'
                    value={factor}
                    options={[
                      { label: '分钟', value: 60 },
                      { label: '秒', value: 1 },
                    ]}
                    onChange={(v) => {
                      setFactor(v);
                      setDuration(seconds / v);
                    }}
                  />
                }
              />
            </label>
            <label>
              告警级别
              <Select aria-label='告警级别' value={severity} options={severityChoices()} onChange={setSeverity} />
            </label>
          </div>
          {!validTime || (!complex && !condition) ? (
            <Alert type='warning' message='请选择指标，填写有效阈值和非负整秒时长。整机 CPU 阈值范围为 0–100%。' />
          ) : (
            <div className='metric-rule-summary'>
              {complex ? '原查询满足条件' : generated}，{seconds ? '持续 ' + duration + (factor === 60 ? ' 分钟' : ' 秒') + ' 后' : '立即'}触发 <SeverityLabel severity={severity} filled />。
            </div>
          )}
        </section>
        <section>
          {complex ? (
            <>
              <h3>原始查询</h3>
              <code>{old?.query.prom_ql}</code>
              <p>此条件涉及缺样、复合运算或自定义查询。保留原查询，仅调整名称、时长和级别。修改表达式请用原生 JSON。</p>
            </>
          ) : (
            metric && condition && validTime && <Preview metric={metric} condition={condition} seconds={seconds} severity={severity} />
          )}
        </section>
      </div>
    </Modal>
  );
}
