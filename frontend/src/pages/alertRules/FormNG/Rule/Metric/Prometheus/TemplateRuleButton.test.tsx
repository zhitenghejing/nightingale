/** @jest-environment jsdom */
import React from 'react';
import { Form, Input } from 'antd';
import type { FormInstance } from 'antd';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { buildRule } from '@/pages/builtInComponents/metricRule';
import { prepareTemplates, previewTimes, recognize } from './ruleTemplates';
import SimpleQuery from './SimpleQuery';

const metric = { name: 'CPU 使用率', standard_code: 'os_linux_x86arm_ssh_cpu_usage_percent', expression: '100 * linux_ssh_cpu_usage_ratio{cpu="all"}', unit: 'percent', note: '' };
const condition = { code: metric.standard_code, operator: '>' as const, threshold: 90 };
const rule = buildRule(undefined, [metric], '持续高负载', 125, 4, { ...condition, operator: '>=', threshold: 82 });
const templates = prepareTemplates([{ name: 'SSH 采集', category_path: ['Linux'], component_id: 42, version: 2, metrics: [metric], alerts: [rule] }]);
const query = { prom_ql: '(' + metric.expression + ') > 90', severity: 2, ref: 'B', unit: 'percent' };
const changed = jest.fn();
function setup(row = query, multiple = false) {
  const ref = React.createRef<FormInstance>();
  const initial = {
    name: '现有名称',
    cron_pattern: '@every 60s',
    prom_for_duration: 300,
    notify_rule_ids: [123],
    rule_config: { queries: multiple ? [{ prom_ql: 'up == 0', severity: 1 }, row] : [row] },
  };
  render(
    <Form ref={ref} initialValues={initial}>
      <Form.Item name='cron_pattern' hidden>
        <input />
      </Form.Item>
      <Form.Item name='prom_for_duration' hidden>
        <input />
      </Form.Item>
      <Form.List name={['rule_config', 'queries']}>
        {(fields) => {
          const field = fields[fields.length - 1];
          return (
            <SimpleQuery templates={templates} field={field} disabled={false} multiple={multiple} onChanged={changed}>
              <Form.Item name={[field.name, 'prom_ql']}>
                <Input aria-label='PromQL' />
              </Form.Item>
            </SimpleQuery>
          );
        }}
      </Form.List>
    </Form>,
  );
  return () => ref.current!.getFieldsValue(true);
}
test('inline changes update the native query, severity and duration without changing other fields', async () => {
  const values = setup();
  expect(screen.getByText('14:29 触发')).toBeTruthy();
  fireEvent.change(screen.getByLabelText('触发阈值'), { target: { value: '93' } });
  fireEvent.change(screen.getByLabelText('持续时长'), { target: { value: '7' } });
  fireEvent.click(screen.getByText('信息'));
  await waitFor(() => expect(values().rule_config.queries[0]).toEqual({ ...query, prom_ql: '(' + metric.expression + ') > 93', severity: 4 }));
  expect(values()).toMatchObject({ name: '现有名称', cron_pattern: '@every 60s', prom_for_duration: 420, notify_rule_ids: [123] });
  expect(screen.getByText('等待满足时长')).toBeTruthy();
  fireEvent.click(screen.getByText('还原条件'));
  expect(values().rule_config.queries[0]).toEqual(query);
  expect(values().prom_for_duration).toBe(300);
});
test('published preset changes only the intended query and shared duration, cancellation is inert', async () => {
  const values = setup(query, true);
  fireEvent.click(screen.getByText('选用模板规则'));
  fireEvent.click(screen.getByRole('button', { name: /取\s*消/ }));
  expect(values().rule_config.queries[1]).toEqual(query);
  fireEvent.click(screen.getByText('选用模板规则'));
  fireEvent.click(await screen.findByText('替换当前查询'));
  const saved = JSON.parse(JSON.stringify(values().rule_config.queries[1]));
  expect(saved.collection_source).toEqual({ component_id: 42, version: 2, rule_id: rule.id, standard_code: metric.standard_code });
  const duplicate = { ...templates[0], component_id: 41 };
  expect(recognize(saved.prom_ql, [duplicate, ...templates], saved.collection_source).template?.component_id).toBe(42);
  expect(recognize(saved.prom_ql, [duplicate], saved.collection_source).template).toBeUndefined();
  expect(recognize('up == 0', templates, saved.collection_source).comparison).toBeUndefined();
  expect(values()).toMatchObject({
    name: '现有名称',
    notify_rule_ids: [123],
    prom_for_duration: 125,
    rule_config: {
      queries: [
        { prom_ql: 'up == 0', severity: 1 },
        { ...query, prom_ql: '(' + metric.expression + ') >= 82', severity: 4 },
      ],
    },
  });
});
test('a scoped comparison keeps the original selector; custom logic is never treated as a single threshold', () => {
  const left = '(100 * linux_ssh_cpu_usage_ratio{collection_collector_id="c",collection_device_id="d",collection_mode="managed",collection_revision="7",cpu="all"})';
  const values = setup({ ...query, prom_ql: left + ' > 90' });
  fireEvent.change(screen.getByLabelText('触发阈值'), { target: { value: '82.5' } });
  expect(values().rule_config.queries[0].prom_ql).toBe(left + ' > 82.5');
  expect(recognize('up == 0 or ' + left + ' > 90', templates).comparison).toBeUndefined();
});
test('custom expressions stay editable and clearing a threshold cannot retain an old query', () => {
  const values = setup();
  fireEvent.change(screen.getByLabelText('触发阈值'), { target: { value: '' } });
  expect(values().rule_config.queries[0].prom_ql).toBe('');
  fireEvent.click(screen.getByText('高级设置'));
  fireEvent.change(screen.getByLabelText('PromQL'), { target: { value: 'absent_over_time(up[5m])' } });
  expect(screen.getByText('当前查询需要实际数据')).toBeTruthy();
  expect(values().rule_config.queries[0].prom_ql).toBe('absent_over_time(up[5m])');
});
test('trigger time rounds up to the next evaluation and custom schedules do not invent a trigger time', () => {
  const values = Array.from({ length: 31 }, (_, i) => (i >= 24 ? 92 : 88));
  expect(previewTimes(values, condition, 125, 60)).toEqual({ start: 1440, fire: 1620 });
  expect(previewTimes(values, condition, 300, 120)).toEqual({ start: 1440, fire: 1800 });
  expect(previewTimes(values, condition, 0, 0)).toBeUndefined();
});

test('cancelling a replacement keeps the original query and permits choosing the same metric again', async () => {
  const custom = { ...query, prom_ql: 'up == 0 or absent_over_time(up[5m])' };
  const values = setup(custom);
  const select = async (label: string, option: RegExp) => {
    const control = screen.getByRole('combobox', { name: label }).closest('.ant-select')!;
    fireEvent.mouseDown(control.querySelector('.ant-select-selector')!);
    fireEvent.click(await screen.findByText(option, { selector: '.ant-select-item-option-content' }));
  };
  for (let i = 0; i < 2; i++) {
    await select('采集模板', /Linux.*SSH/);
    await select('指标项', /^CPU 使用率$/);
    fireEvent.click(await screen.findByRole('button', { name: /^取\s*消$/ }));
    await waitFor(() => expect(screen.queryByRole('button', { name: /^取\s*消$/ })).toBeNull());
    expect(values().rule_config.queries[0]).toEqual(custom);
    expect(screen.getByRole('combobox', { name: '指标项' }).closest('.ant-select')!.textContent).toContain('自定义查询');
  }
});

test('explicit metric selection survives serialization and restoring the original removes its source', async () => {
  const values = setup({ ...query, prom_ql: '' });
  for (const [label, option] of [['采集模板', /Linux.*SSH/], ['指标项', /^CPU 使用率$/]] as const) {
    const control = screen.getByRole('combobox', { name: label }).closest('.ant-select')!;
    fireEvent.mouseDown(control.querySelector('.ant-select-selector')!);
    fireEvent.click(await screen.findByText(option, { selector: '.ant-select-item-option-content' }));
  }
  fireEvent.change(screen.getByLabelText('触发阈值'), { target: { value: '93' } });
  const saved = JSON.parse(JSON.stringify(values().rule_config.queries[0]));
  expect(saved.collection_source).toEqual({ component_id: 42, version: 2, standard_code: metric.standard_code });
  expect(recognize(saved.prom_ql, templates, saved.collection_source).comparison?.condition.threshold).toBe(93);
  fireEvent.click(screen.getByText('还原条件'));
  expect(values().rule_config.queries[0].collection_source).toBeUndefined();
});
