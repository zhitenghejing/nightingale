import React, { useMemo, useRef, useState } from 'react';
import { Button, Form, Input, InputNumber, Modal, Radio, Select } from 'antd';
import type { FormListFieldData } from 'antd/lib/form/FormList';
import { Activity, BellRing, ChevronDown, RotateCcw, Settings2, SlidersHorizontal } from 'lucide-react';
import SeverityLabel from '@/components/SeverityLabel';
import { getAlertSeverityName, severities } from '@/utils/alertSeverity';
import { metricExample, metricLabel, metricUnit, operators } from '@/pages/builtInComponents/metricRule';
import type { ProfileMetric } from '@/services/collection';
import type { MetricCondition } from '@/pages/builtInComponents/catalog';
import { durationText, recognize, Template } from './ruleTemplates';
import TriggerPreview from './TriggerPreview';
import TemplateRuleButton from './TemplateRuleButton';

interface Props {
  field: FormListFieldData;
  templates: Template[];
  multiple: boolean;
  disabled: boolean;
  onChanged: () => void;
  children: React.ReactNode;
}

const scheduleOptions = [15, 30, 45, 60, 120, 150, 180, 300].map((n) => ({ value: '@every ' + n + 's', label: '每 ' + durationText(n) }));

function Schedule({ seconds, cron, change }: { seconds: number; cron: string; change: (patch: object) => void }) {
  const [factor, setFactor] = useState(seconds % 60 ? 1 : 60);
  const [custom, setCustom] = useState(false);
  const unit = seconds % 60 ? 1 : factor;
  const manual = custom || !scheduleOptions.some((option) => option.value === cron);
  return (
    <div className='rule-pair'>
      <div>
        <label>持续时长</label>
        <InputNumber
          aria-label='持续时长'
          min={0}
          max={Math.floor(2147483647 / unit)}
          precision={0}
          value={seconds == null ? null : seconds / unit}
          onChange={(v) => {
            setFactor(unit);
            change({ prom_for_duration: v === null ? null : Number(v) * unit });
          }}
          addonAfter={
            <Select
              aria-label='时长单位'
              value={unit}
              options={[
                { value: 60, label: '分钟' },
                { value: 1, label: '秒' },
              ]}
              onChange={(next) => {
                setFactor(next);
                if (seconds != null) change({ prom_for_duration: (seconds / unit) * next });
              }}
            />
          }
        />
        {seconds == null && <span className='text-red-500'>请输入持续时长</span>}
      </div>
      <div>
        <label>执行频率</label>
        {manual ? (
          <Input
            aria-label='执行频率'
            value={cron}
            onChange={(e) => {
              setCustom(true);
              change({ cron_pattern: e.target.value });
            }}
            suffix={
              <Button
                size='small'
                type='link'
                onClick={() => {
                  setCustom(false);
                  change({ cron_pattern: '@every 60s' });
                }}
              >
                每分钟
              </Button>
            }
          />
        ) : (
          <Select
            aria-label='执行频率'
            value={cron}
            options={[...scheduleOptions, { value: 'custom', label: '自定义' }]}
            onChange={(value) => (value === 'custom' ? setCustom(true) : change({ cron_pattern: value }))}
          />
        )}
        {!cron?.trim() && <span className='text-red-500'>请输入执行频率</span>}
      </div>
    </div>
  );
}

const queryPath = ['rule_config', 'queries'];
const titleOf = (metric: ProfileMetric) => (metric.name.startsWith('redfish_') ? metric.note?.split(/[，。；（(]/)[0] || metricLabel(metric) : metricLabel(metric));

export default function SimpleQuery({ field, templates, multiple, disabled, onChanged, children }: Props) {
  const form = Form.useFormInstance();
  const queries = Form.useWatch(queryPath, form);
  const query = queries?.[field.name] || form.getFieldValue([...queryPath, field.name]) || {};
  const text = query.prom_ql || '';
  const seconds = Form.useWatch('prom_for_duration', form) ?? form.getFieldValue('prom_for_duration');
  const cron = Form.useWatch('cron_pattern', form) ?? form.getFieldValue('cron_pattern');
  const initial = useRef({ query, seconds, cron });
  const generatedName = useRef<string>();
  const [expanded, setExpanded] = useState(false);
  const [pending, setPending] = useState<number>();
  const [empty, setEmpty] = useState<ReturnType<typeof recognize>>();
  const found = useMemo(() => recognize(text, templates, query.collection_source), [text, templates, query.collection_source]);
  const match = !text && empty ? empty : found;
  const comparison = !query.var_enabled ? match.comparison : undefined;
  const { metric, condition, left } = comparison || {};
  const template = templates.find((t) => t.component_id === pending) || match.template;
  // A null Select value stays controlled when a replacement is cancelled.
  const choosing = template !== match.template;
  const unit = metric ? metricUnit(metric) : '';
  const level = getAlertSeverityName(query.severity);
  const complex = !comparison && !!text;
  const duration = seconds ? '持续 ' + durationText(seconds) + '后' : '立即';
  const missing = !!empty && !text;
  const severity = query.severity;
  const valid = !missing && seconds != null && cron?.trim();
  const isManaged = match.scoped || /collection_device_id/.test(text);

  function change(patch: object) {
    form.setFieldsValue(patch);
    onChanged();
  }
  function write(patch: object, extra: object = {}) {
    const config = form.getFieldValue('rule_config');
    const queries = [...config.queries];
    queries[field.name] = { ...queries[field.name], ...patch };
    change({ ...extra, rule_config: { ...config, queries } });
    setPending(undefined);
  }
  function suggestedName(m: ProfileMetric, op: MetricCondition['operator'], threshold: number) {
    const name = form.getFieldValue('name');
    if (field.name !== 0 || (name && name !== generatedName.current)) return {};
    generatedName.current = titleOf(m) + ' ' + operators[op] + ' ' + threshold + metricUnit(m);
    return { name: generatedName.current };
  }
  function selectMetric(m: ProfileMetric) {
    if (!template) return;
    const source = { component_id: template.component_id, version: template.version, standard_code: m.standard_code };
    const { op, threshold } = metricExample(m);
    const apply = () => {
      setEmpty(undefined);
      write({ collection_source: source, prom_ql: '(' + m.expression + ') ' + op + ' ' + threshold, unit: m.unit || 'none' }, suggestedName(m, op, threshold));
    };
    if (text && (isManaged || complex || expanded)) {
      Modal.confirm({
        title: '替换当前查询？',
        content: '原表达式和其中的设备筛选将被替换。请核对新指标的设备范围。',
        okText: '替换当前查询',
        cancelText: '取消',
        onOk: apply,
        onCancel: () => setPending(undefined),
      });
    } else apply();
  }
  function edit(op: MetricCondition['operator'], value: number | null) {
    if (!comparison) return;
    setEmpty(value === null ? { ...match, comparison: { ...comparison, condition: { ...comparison.condition, operator: op } } } : undefined);
    write({ prom_ql: value === null ? '' : left + ' ' + op + ' ' + value }, value === null ? {} : suggestedName(comparison.metric, op, value));
  }

  return (
    <div className='simple-query'>
      <div className='rule-pickers'>
        <div>
          <label>采集模板</label>
          <Select
            aria-label='采集模板'
            showSearch
            optionFilterProp='label'
            placeholder='选择已发布的采集模板'
            value={template?.component_id ?? null}
            options={templates.map((t) => ({ value: t.component_id, label: t.label }))}
            onChange={(id) => setPending(id ?? undefined)}
          />
        </div>
        <div>
          <label>指标项</label>
          <Select
            aria-label='指标项'
            showSearch
            disabled={disabled || query.var_enabled || !template?.metrics.length}
            placeholder={!choosing && complex ? match.preset?.name || '自定义查询' : '选择指标项'}
            value={choosing ? null : metric?.standard_code ?? null}
            filterOption={(input, opt) => (String(opt?.label) + ' ' + String(opt?.value)).toLowerCase().includes(input.toLowerCase())}
            options={template?.metrics.map((m) => ({ label: titleOf(m), value: m.standard_code, title: m.standard_code }))}
            onChange={(code) => {
              const next = template?.metrics.find((m) => m.standard_code === code);
              if (next) selectMetric(next);
            }}
          />
        </div>
        {!disabled && !query.var_enabled && (
          <TemplateRuleButton
            selected={template}
            templates={templates}
            replace={!!text}
            multiple={multiple}
            onApply={(r) => {
              setEmpty(undefined);
              write({ collection_source: r.source, prom_ql: r.prom_ql, unit: r.unit, severity: r.severity }, { name: form.getFieldValue('name') || r.name, prom_for_duration: r.seconds });
            }}
          />
        )}
      </div>
      {choosing && text && (
        <div className='rule-scope'>
          选定新指标前仍使用原查询。
          <Button size='small' type='link' onClick={() => setPending(undefined)}>
            取消切换
          </Button>
        </div>
      )}
      {query.var_enabled && <div className='rule-scope'>已启用变量，可在高级设置中编辑或关闭变量。</div>}
      {isManaged && <div className='rule-scope'>当前查询已限定设备范围，更换指标或套用模板规则会替换原查询。</div>}
      <div className='rule-columns'>
        <section className='rule-controls'>
          <div className='rule-preview-title'>
            <h3>
              <SlidersHorizontal size={17} />
              触发条件
            </h3>
            {!disabled && (
              <Button
                size='small'
                type='text'
                onClick={() => {
                  setEmpty(undefined);
                  write(
                    { collection_source: initial.current.query.collection_source, prom_ql: initial.current.query.prom_ql || '', severity: initial.current.query.severity, unit: initial.current.query.unit },
                    {
                      ...(!multiple && { prom_for_duration: initial.current.seconds, cron_pattern: initial.current.cron || '@every 60s' }),
                      ...(generatedName.current && form.getFieldValue('name') === generatedName.current && { name: '' }),
                    },
                  );
                }}
              >
                <RotateCcw size={13} /> 还原条件
              </Button>
            )}
          </div>
          {complex ? (
            <div className='rule-explanation'>
              <b>{match.preset?.name || (query.var_enabled ? '变量查询' : '自定义查询')}</b>
              <div>
                {match.preset?.prom_ql === 'redfish_up == 0 or absent_over_time(redfish_ilo_system_health[5m])'
                  ? 'iLO 采集失败，或连续 5 分钟未收到系统健康指标。'
                  : '此条件由 PromQL 定义，可在高级设置中编辑。'}
              </div>
            </div>
          ) : (
            <div className='rule-pair'>
              <div>
                <label>判断条件</label>
                <Select
                  aria-label='判断条件'
                  value={condition?.operator ?? null}
                  placeholder='比较方式'
                  disabled={disabled || !condition}
                  options={Object.entries(operators).map(([value, label]) => ({ value, label: label + '（' + value + '）' }))}
                  onChange={(v) => edit(v as MetricCondition['operator'], missing ? null : condition!.threshold)}
                />
              </div>
              <div>
                <label>触发阈值</label>
                <InputNumber
                  aria-label='触发阈值'
                  value={missing ? null : condition?.threshold ?? null}
                  disabled={disabled || !condition}
                  min={unit === '%' ? 0 : undefined}
                  max={unit === '%' ? 100 : undefined}
                  addonAfter={unit || undefined}
                  onChange={(v) => edit(condition!.operator, v === null ? null : Number(v))}
                />
                {missing && <span className='text-red-500'>请输入触发阈值</span>}
              </div>
            </div>
          )}
          {!multiple && <Schedule seconds={seconds} cron={cron} change={change} />}
          <div>
            <label>告警级别</label>
            <Form.Item name={[field.name, 'severity']} rules={[{ required: true }]} noStyle>
              <Radio.Group className='rule-levels' aria-label='告警级别'>
                {severities.map((n) => {
                  const name = getAlertSeverityName(n);
                  return (
                    <Radio.Button key={n} value={n}>
                      <SeverityLabel severity={n}>{name.match(/（(.+)）$/)?.[1] || name}</SeverityLabel>
                    </Radio.Button>
                  );
                })}
              </Radio.Group>
            </Form.Item>
          </div>
          <div className='rule-sentence'>
            <BellRing size={16} />
            <span>
              {metric && condition && valid ? (
                <>
                  {titleOf(metric)} {operators[condition.operator]}{' '}
                  <b>
                    {condition.threshold}
                    {unit}
                  </b>
                  ，{duration}触发<b>{level}</b>。
                </>
              ) : complex && valid ? (
                <>
                  {seconds ? '条件满足并' + duration : '条件满足后立即'}触发<b>{level}</b>。
                </>
              ) : (
                '选择指标并填写条件，或在高级设置中输入 PromQL。'
              )}
            </span>
          </div>
        </section>
        <section className='rule-preview'>
          {condition && metric && valid ? (
            <TriggerPreview metric={metric} condition={condition} severity={severity} seconds={seconds} cron={cron} />
          ) : (
            <>
              <h3>
                <Activity size={17} />
                触发预览
              </h3>
              <div className='rule-hint'>
                <Activity size={36} />
                <b>{complex ? '当前查询需要实际数据' : '设置条件后查看模拟趋势'}</b>
                <span>{complex ? (query.var_enabled ? '带变量的查询不支持模拟预览。' : '展开高级设置，点击「数据预览」查看查询结果。') : '预览使用模拟数据，不会发送告警。'}</span>
                {complex && <Button onClick={() => setExpanded(true)}>查看高级设置</Button>}
              </div>
            </>
          )}
        </section>
      </div>
      <Button type='text' className='rule-toggle' aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        <Settings2 size={16} />
        高级设置<span>指标编码、PromQL、变量</span>
        <ChevronDown size={16} />
      </Button>
      {expanded ? (
        <div>
          {metric && (
            <div className='rule-code'>
              标准指标编码　<code>{metric.standard_code}</code>
            </div>
          )}
          {children}
        </div>
      ) : (
        <Form.Item name={[field.name, 'prom_ql']} className='mb-0' rules={[{ required: true, whitespace: true, message: '请选择指标项或输入 PromQL' }]}>
          <input type='hidden' />
        </Form.Item>
      )}
    </div>
  );
}
