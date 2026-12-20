import { useEffect, useRef, useState } from 'react';
import { Form, FormInstance } from 'antd';
import { collectionRequest } from '@/services/collection';
import type { Device } from './model';
import type { Editor } from './DeviceEditor';

const fields = ['cpuModel', 'cpuCount', 'memory', 'memoryNote', 'powerCount', 'os'] as const;
type Hardware = Partial<Pick<Device, typeof fields[number]>>;
type Match = { status: 'matched' | 'missing' | 'ambiguous'; name?: string; model?: string; hardware?: Hardware };
type Notice = { type: 'success' | 'info' | 'warning'; text: string };

export default function useHardwareLookup(form: FormInstance, editor?: Editor) {
  const serial = (Form.useWatch('serial', form) || '').trim().toUpperCase();
  const [notice, setNotice] = useState<Notice>();
  const pending = useRef<Promise<void>>();
  const automatic = useRef(new Map<string, unknown>());
  const manual = useRef(new Set<string>());

  // Only undo our own changes when the serial changes. A user's corrections belong to the form.
  function onChange(changed: Partial<Device>) {
    if ('serial' in changed && changed.serial?.trim().toUpperCase() !== serial) {
      form.setFieldsValue(Object.fromEntries(automatic.current));
      automatic.current.clear();
      manual.current.clear();
    }
    for (const field of Object.keys(changed)) {
      automatic.current.delete(field);
      manual.current.add(field);
    }
  }

  useEffect(() => {
    automatic.current.clear();
    manual.current.clear();
  }, [editor]);

  useEffect(() => {
    setNotice(undefined);
    if (!editor || editor.mode === 'view' || !serial) return;
    let active = true;
    let finish: () => void;
    pending.current = new Promise<void>((resolve) => { finish = resolve; });
    const timer = window.setTimeout(async () => {
      setNotice({ type: 'info', text: '正在按序列号查找监控设备…' });
      try {
        const match: Match = await collectionRequest('hardware-by-serial?serial=' + encodeURIComponent(serial));
        if (!active) return;
        if (match.status === 'ambiguous') {
          setNotice({ type: 'warning', text: '多台监控设备使用此序列号，请核对后手动填写。' });
          return;
        }
        if (match.status !== 'matched') {
          setNotice({ type: 'info', text: '未匹配到可见的监控设备，可手动填写硬件配置。' });
          return;
        }
        const updates: Record<string, unknown> = {};
        for (const key of [...fields, 'monitored'] as const) {
          const value = key === 'monitored' ? true : match.hardware?.[key];
          const previous = form.getFieldValue(key);
          if (manual.current.has(key) || value == null || value === '' || previous === value) continue;
          if (key !== 'monitored' && previous != null && String(previous).trim()) continue;
          automatic.current.set(key, previous);
          updates[key] = value;
        }
        form.setFieldsValue(updates);
        const device = [match.name, match.model].filter(Boolean).join(' · ');
        setNotice({ type: 'success', text: `已匹配监控设备 ${device}。已保留手动填写的内容，未采集的配置可手动补充。` });
      } catch {
        if (active) setNotice({ type: 'warning', text: '暂时无法查询监控设备，可手动填写或检查采集读取权限。' });
      } finally {
        finish();
      }
    }, 350);
    return () => {
      active = false;
      window.clearTimeout(timer);
      finish();
      pending.current = undefined;
    };
  }, [editor, serial, form]);

  async function ready() {
    const request = pending.current;
    await request;
    return request === pending.current;
  }
  return { notice, onChange, ready };
}
