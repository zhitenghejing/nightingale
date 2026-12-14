import React, { useEffect, useState } from 'react';
import { Alert, Form, Select, Space } from 'antd';
import type { FormInstance } from 'antd';
import type { Device } from '@/services/collection';
import { adapterNames, Catalog, CatalogEntry, categoryPath, DeviceField, entryDefinition, entryStatus } from '@/pages/builtInComponents/catalog';

export const legacyFields: DeviceField[] = [
  { key: 'protocol', label: 'SNMP 版本', type: 'select', required: true, default: 'snmp_v2c', options: ['snmp_v2c'] },
  { key: 'port', label: 'SNMP 端口', type: 'number', required: true, default: 161 },
  { key: 'credential_id', label: 'SNMP 团体字凭据', type: 'credential', required: true },
];
// rc-field-form merges nested setFieldsValue objects. Explicit empty controlled
// values also prevent password inputs retaining their previous DOM value.
export function resetTemplateParameters(form: FormInstance, defaults: Record<string, unknown> = {}) {
  const current = form.getFieldValue('parameters') || {};
  const empty = Object.fromEntries(
    Object.entries(current).map(([key, value]) => [key, Array.isArray(value) ? [] : typeof value === 'number' ? null : typeof value === 'boolean' ? false : '']),
  );
  form.setFields(Object.entries({ ...empty, ...defaults }).map(([key, value]) => ({ name: ['parameters', key], value })));
}
export default function TemplateSelection({
  catalog,
  form,
  device,
  disabled = false,
  onSelection,
}: {
  catalog?: Catalog;
  form: FormInstance;
  device?: Device;
  disabled?: boolean;
  onSelection: (entry?: CatalogEntry) => void;
}) {
  const [selected, setSelected] = useState<string[]>([]);
  const version = Form.useWatch('template_version_id', form);
  const selection = Form.useWatch('template_selection', form);
  const entries = catalog?.entries || [];
  const paths = new Map(entries.map((entry) => [entry.category_id, categoryPath(catalog?.categories || [], entry.category_id)]));
  const eligible = new Set(Array.from(paths.values()).flatMap((path) => path.map((category) => category.id)));
  const related = entries.filter((entry) => selected.every((id, index) => paths.get(entry.category_id)?.[index]?.id === id));
  const savedEntry = catalog?.entries.find((e) => e.component_id === device?.profile?.component_id);
  useEffect(() => {
    if (device && catalog) {
      if (savedEntry) setSelected(categoryPath(catalog.categories, savedEntry.category_id).map((c) => c.id));
      form.setFieldsValue({ template_selection: savedEntry?.published_version_id === device.template_version_id ? `catalog:${savedEntry.component_id}` : `snapshot:${device.template_version_id}` });
    }
  }, [savedEntry?.component_id, device?.id, !!catalog]);
  function clear(next: string[]) {
    setSelected(next);
    resetTemplateParameters(form);
    form.setFieldsValue({
      template_version_id: undefined,
      template_selection: undefined,
      protocol: undefined,
      port: undefined,
      credential_id: undefined,
      custom_config: undefined,
      custom_metrics: undefined,
      reset_resources: false,
      parameters: {},
      notify: undefined,
    });
    onSelection(undefined);
  }
  function choose(entry: CatalogEntry) {
    resetTemplateParameters(form);
    const definition = entryDefinition(entry);
    const defaults = Object.fromEntries((definition.fields || []).filter((f) => f.default !== undefined).map((f) => [f.key, f.default]));
    form.setFieldsValue({
      parameters: Object.fromEntries(Object.entries(defaults).filter(([key]) => !['protocol', 'port', 'credential_id'].includes(key))),
      protocol: definition.adapter,
      port: defaults.port,
      template_selection: `catalog:${entry.component_id}`,
      template_version_id: entry.published_version_id || undefined,
      credential_id: undefined,
      notify: definition.notify || { mode: 'events_only', rule_ids: [], message: '' },
    });
    onSelection(entry);
  }
  const inSavedCategory = device && savedEntry?.category_id === selected[2];
  const currentEntry = entries.find((e) => selection === `catalog:${e.component_id}`);
  return (
    <div className='mb-4'>
      <p>{disabled ? '请先选择采集器，再选择模板。' : `全部 ${entries.length} 个模板可按名称或采集方式搜索，也可按分类筛选。`}</p>
      <Space align='start' wrap>
        {['设备类型', '品牌', '设备型号'].map((label, index) => {
          return (
            <Form.Item label={label} key={label}>
              <Select
                showSearch
                optionFilterProp='label'
                aria-label={label}
                style={{ width: index === 2 ? 220 : 180 }}
                placeholder={`请选择${label}`}
                value={selected[index]}
                allowClear
                disabled={disabled || (index > 0 && !selected[index - 1])}
                options={(catalog?.categories || [])
                  .filter((c) => c.parent_id === (index === 0 ? '' : selected[index - 1]) && eligible.has(c.id))
                  .map((c) => ({ value: c.id, label: `${c.name}${c.disabled ? '（已停用）' : ''}` }))}
                onChange={(value) => {
                  if (!value) return clear(selected.slice(0, index));
                  const next = [...selected.slice(0, index), value];
                  clear(next);
                  if (index === 2) {
                    const matches = entries.filter((e) => e.category_id === value);
                    if (matches.length === 1) choose(matches[0]);
                  }
                }}
              />
            </Form.Item>
          );
        })}
      </Space>
      <Form.Item hidden name='template_version_id'><input /></Form.Item>
      <Form.Item name='template_selection' label='适用模板' rules={[{ required: true, message: '请选择采集模板' }]}>
        <Select
          showSearch
          optionFilterProp='label'
          aria-label='适用模板'
          placeholder='按模板名称或采集方式搜索，如 SNMP、SSH'
          disabled={disabled}
          options={[
            ...related.map((entry) => ({
              value: `catalog:${entry.component_id}`,
              label: [entry.name, adapterNames[entryDefinition(entry).adapter], paths.get(entry.category_id)?.map((c) => c.name).join(' / '), entryStatus(entry)].filter(Boolean).join(' · '),
            })),
            ...(device && (inSavedCategory || !savedEntry) && !related.some((e) => e.published_version_id === device.template_version_id)
              ? [{ value: `snapshot:${device.template_version_id}`, label: `${device.profile?.name || '历史模板'}（设备当前快照）` }]
              : []),
          ]}
          onChange={(value) => {
            const entry = related.find((e) => `catalog:${e.component_id}` === value);
            if (entry) choose(entry);
            else {
              resetTemplateParameters(form, device?.parameters || {});
              form.setFieldsValue({ template_version_id: device?.template_version_id, protocol: device?.protocol, port: device?.port, credential_id: device?.credential_id });
              onSelection(undefined);
            }
          }}
        />
      </Form.Item>
      {(!!version || !!currentEntry) && (
        <Alert
          type={currentEntry && (!currentEntry.published || currentEntry.onboarding?.ready === false) ? 'warning' : 'info'}
          showIcon
          message={currentEntry ? `${currentEntry.name} · ${entryStatus(currentEntry)}` : `${device?.profile?.name || '设备当前快照'} · v${device?.profile?.catalog?.version || 1}`}
          description={currentEntry && !currentEntry.published ? '已选择原有模板，可查看表单草稿和采集说明。完成接入并发布后才能添加受管采集设备。' : '将使用此发布版本的表单、采集方式、仪表盘和告警通知。'}
        />
      )}
    </div>
  );
}
