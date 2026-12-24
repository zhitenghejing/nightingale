import React, { useState } from 'react';
import { Button, Modal, Select } from 'antd';
import { ListChecks } from 'lucide-react';
import SeverityLabel from '@/components/SeverityLabel';
import { durationText, Preset, Template } from './ruleTemplates';

interface Props {
  templates: Template[];
  selected?: Template;
  replace: boolean;
  multiple: boolean;
  onApply: (rule: Preset) => void;
}

export default function TemplateRuleButton({ templates, selected, replace, multiple, onApply }: Props) {
  const [open, setOpen] = useState(false);
  const [id, setId] = useState<number>();
  const [index, setIndex] = useState(0);
  const available = templates.filter((t) => t.rules.length);
  const template = available.find((t) => t.component_id === id) || available[0];
  const preset = template?.rules[index];
  return (
    <>
      <Button
        className='rule-presets'
        disabled={!available.length}
        onClick={() => {
          setId(selected?.component_id);
          setIndex(0);
          setOpen(true);
        }}
      >
        <ListChecks size={16} />
        选用模板规则
      </Button>
      {open && (
        <Modal
          visible
          title='选用模板规则'
          onCancel={() => setOpen(false)}
          cancelText='取消'
          okText={replace ? '替换当前查询' : '应用到查询'}
          okButtonProps={{ disabled: !preset }}
          onOk={() => {
            if (preset) onApply(preset);
            setOpen(false);
          }}
        >
          <div className='flex flex-col gap-3'>
            <Select
              aria-label='规则所属模板'
              showSearch
              optionFilterProp='label'
              value={template?.component_id}
              options={available.map((t) => ({ value: t.component_id, label: t.label }))}
              onChange={(value) => {
                setId(value);
                setIndex(0);
              }}
            />
            <Select
              aria-label='模板规则'
              showSearch
              optionFilterProp='label'
              value={index}
              onChange={setIndex}
              options={template?.rules.map((r, i) => ({ value: i, label: r.name }))}
            />
            {preset && (
              <>
                <div>
                  <SeverityLabel severity={preset.severity} />
                  　持续 {durationText(preset.seconds)}
                </div>
                <code className='break-all'>{preset.prom_ql}</code>
              </>
            )}
            <div className='text-secondary'>
              {replace && '替换后，原查询中的设备筛选不会保留。'}
              {multiple && '持续时长将应用于全部查询。'}
              请核对设备范围。仅复制已发布的规则，后续修改不会自动同步。
            </div>
          </div>
        </Modal>
      )}
    </>
  );
}
