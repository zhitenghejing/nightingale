// Shared in-memory API double for component tests; production always calls the service.
import { sampleDevices, Device } from './model';
import type { RackAlert } from './api';
export const InventoryAccessDenied = jest.requireActual('./api').InventoryAccessDenied;
let rows: Device[] = [];
let rackAlerts: Record<string, RackAlert[]> = {};
export const catalog = {
  rooms: [{ id: 'room', name: '北院7号楼11F' }],
  racks: [
    { id: 'rack', roomId: 'room', name: '5号柜', units: 42, version: 1 },
    { id: 'rack2', roomId: 'room', name: '6号柜', units: 48, version: 1 },
  ],
};
export function resetMock() {
  rows = sampleDevices().map((d) => ({ ...d, version: 1, rackId: d.rack === '6号柜' ? 'rack2' : 'rack' }));
  rackAlerts = {};
}
export function setMockDevices(devices: Device[]) {
  rows = devices;
}
export function setMockRackAlerts(alerts: Record<string, RackAlert[]>) {
  rackAlerts = alerts;
}
export const saveAsset = jest.fn(async (d: Device, create: boolean) => {
  const saved = { ...d, id: create ? 'created' : d.id, version: (d.version || 0) + 1 };
  rows = create ? [...rows, saved] : rows.map((x) => (x.id === saved.id ? saved : x));
  return saved;
});
export const api = jest.fn(async (path: string) => {
  if (path === 'access') return { admin: true, permissions: { userId: 1, read: true, create: true, edit: true, delete: true, import: true, export: true } };
  if (path === 'catalog') return catalog;
  if (path === 'rack-alerts') return rackAlerts;
  if (path.startsWith('lifecycle/')) {
    const row = rows.find((device) => device.id === path.slice('lifecycle/'.length));
    return { version: row?.version, record: row?.lifecycleRecord || null, actions: ['adopt'], history: [], next: 0 };
  }
  if (path === 'devices' || path === 'export') return rows;
  return [];
});
