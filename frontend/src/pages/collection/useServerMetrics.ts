import { useEffect, useState } from 'react';
import request from '@/utils/request';
import { RequestMethod } from '@/store/common';
import type { Device, ProfileMetric } from '@/services/collection';
import { errorText } from './errors';

const temperatures = ['temperature_celsius', 'temperature_health', 'temperature_warning_celsius', 'temperature_critical_celsius'];
export const serverTabs = {
  asset: { title: '资产信息', metrics: ['system_health'] },
  cpu: { title: 'CPU信息', metrics: ['cpu_count', 'cpu_health', ...temperatures] },
  memory: { title: '内存信息', metrics: ['memory_gib', 'memory_health', ...temperatures] },
  network: { title: '网络信息', metrics: ['nic_health', ...temperatures] },
  storage: { title: '存储信息', metrics: ['storage_health', 'array_health', 'disk_health', ...temperatures] },
  power: { title: '电源信息', metrics: ['system_health', 'power_watts', 'supply_health', 'supply_watts'] },
  fan: { title: '风扇信息', metrics: ['fan_health', 'fan_speed', ...temperatures] },
  firmware: { title: '固件版本', metrics: ['system_health'] },
  cmdb: { title: 'CMDB信息', metrics: ['system_health'] },
};
export type ServerTab = keyof typeof serverTabs;
type Labels = Record<string, string>;
interface Series { metric: Labels; values: [number, string][] }
type Metrics = Record<string, Series[]>;
interface Result { checked_at: number; metrics: Metrics }

export function label(value?: string) {
  return value && !['[]', 'null', 'N/A'].includes(value.trim()) ? value.trim() : '';
}

export function useServerMetrics(device: Device, available: ProfileMetric[], tab: ServerTab, refresh: number, active: boolean) {
  const [result, setResult] = useState<Result>();
  const [error, setError] = useState('');
  const params = new URLSearchParams({ step_seconds: '30' });
  const names = new Set(available.map(({ name }) => name));
  // A manually linked asset remains readable even if iLO is unavailable.
  const wanted = tab === 'cmdb' && device.cmdb_id ? [] : serverTabs[tab].metrics;
  for (const suffix of wanted) {
    const name = 'redfish_ilo_' + suffix;
    if (names.has(name)) params.append('profile_metric', name);
  }
  const url = active && params.has('profile_metric') ? `/api/n9e/collection/devices/${device.id}/metrics?${params}` : '';
  useEffect(() => {
    setResult(undefined);
    setError('');
    if (!url) return;
    let current = true;
    async function load() {
      try {
        const { dat } = await request(url, { method: RequestMethod.Get, silence: true });
        if (current) { setResult(dat); setError(''); }
      } catch (e) {
        if (current) { setResult(undefined); setError(errorText(e, '服务器指标查询失败')); }
      }
    }
    load();
    const timer = window.setInterval(load, 30000);
    return () => { current = false; window.clearInterval(timer); };
  }, [url, device.collection.revision, refresh]);

  const cutoff = (result?.checked_at || Date.now() / 1000) - Math.max(120, (device.interval_seconds || 30) * 3);
  const series = (name: string) => result?.metrics['redfish_ilo_' + name] || [];
  function latest(name: string) {
    return series(name).flatMap(({ metric, values }) => {
      const sample = values.at(-1);
      const value = Number(sample?.[1]);
      if (!sample || sample[0] < cutoff || !Number.isFinite(value)) return [];
      return [{ labels: metric, value, time: sample[0] }];
    }).sort((a, b) => b.time - a.time);
  }
  return { latest, series, checked: result?.checked_at, error, loading: !!url && !result && !error };
}

export type ServerMetrics = ReturnType<typeof useServerMetrics>;
