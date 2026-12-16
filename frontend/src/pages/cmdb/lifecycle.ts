export const lifecycleStates = {
  received: '到货待验',
  in_stock: '在库',
  pending_use: '待投用',
  in_use: '在用',
  repairing: '维修中',
  retiring: '待退役',
  retired: '已退役',
  disposed: '已处置',
} as const;

export type LifecycleState = keyof typeof lifecycleStates;

export const lifecycleColors: Record<LifecycleState, string> = {
  received: 'gold',
  in_stock: 'blue',
  pending_use: 'cyan',
  in_use: 'green',
  repairing: 'purple',
  retiring: 'orange',
  retired: 'geekblue',
  disposed: 'magenta',
};

export const lifecycleActions = {
  intake: '登记到货',
  adopt: '纳入生命周期',
  accept: '验收入库',
  install: '确认安装',
  commission: '投用验收',
  move: '移柜或变更位置',
  return: '确认返库',
  repair: '登记维修',
  repair_complete: '维修验收',
  request_retire: '申请退役',
  approve: '通过审批',
  reject: '退回申请',
  withdraw: '撤回申请',
  unrack: '确认下架',
  confirm_retire: '完成退役',
  cancel_retire: '取消退役',
  request_disposal: '登记处置并提交复核',
} as const;

export type LifecycleAction = keyof typeof lifecycleActions;

interface LifecycleRequest {
  kind: 'request_retire' | 'request_disposal';
  applicant: number;
  actor?: string;
  reason: string;
  evidence?: string;
  recipient?: string;
  method?: string;
}

export interface LifecycleRecord {
  state: LifecycleState;
  owner?: string;
  location?: string;
  previousState?: LifecycleState;
  request?: LifecycleRequest;
}

export interface LifecycleHistoryEntry {
  id: number;
  action: LifecycleAction;
  actor?: string;
  userId: number;
  createdAt: string;
  before?: string;
  after?: string;
  beforePlacement?: string;
  afterPlacement?: string;
  reason?: string;
  evidence?: string;
  request?: LifecycleRequest;
}

export interface LifecycleDetails {
  version: number;
  record: LifecycleRecord | null;
  actions: LifecycleAction[];
  history: LifecycleHistoryEntry[];
  next: number;
}
