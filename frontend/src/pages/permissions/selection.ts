import type { OperationType } from './types';

export const isSiteRole = (name?: string) => name === 'ZT-maintainer' || name === '员工只读';

export function visibleGroups(groups: OperationType[], search: string, level: string) {
  const term = search.trim().toLowerCase();
  return groups.map((group) => ({
    ...group,
    ops: group.ops.filter((op) =>
      (!level || op.level === level) && [group.cname,op.cname,op.name].some((value) => value.toLowerCase().includes(term))),
  })).filter((group) => group.ops.length);
}

// Tree also reports parent keys. Only replace selectable leaves in the
// current filter, preserving selections in the rest of the catalog.
export function mergeSelection(selected: string[], groups: OperationType[], checked: string[], siteRole: boolean) {
  const leaves = new Set(groups.flatMap((group) => group.ops.filter((op) => !siteRole || op.business).map((op) => op.name)));
  return [...selected.filter((key) => !leaves.has(key)), ...checked.filter((key) => leaves.has(key))];
}
