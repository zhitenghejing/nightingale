import React, { useEffect, useRef, useState } from 'react';
import { Alert, Button, Descriptions, Divider, Drawer, Empty, Form, Input, InputNumber, Select, Space, Spin, Tag, Timeline, Typography, message } from 'antd';
import EnvironmentRelations from '@/components/EnvironmentRelations';
import { api, Catalog } from './api';
import { Device } from './model';
import { LifecycleAction, LifecycleDetails, LifecycleState, lifecycleActions, lifecycleColors, lifecycleStates } from './lifecycle';

const evidenceLabels: Partial<Record<LifecycleAction, string>> = {
  commission: '业务验收及监控样本核验结果',
  return: '实际下架、签收和监控安排',
  repair_complete: '维修验收结果',
  confirm_retire: '业务退出和监控退出核验结果',
  request_disposal: '处置凭证或数据交接证明',
};

const required = [{ required: true, whitespace: true, message: '请填写此项' }];

function position(device: Device) {
  if (!device.rack) return device.lifecycleRecord?.location || '—';
  return [device.room, device.rack, device.uStart && device.uEnd ? `${device.uStart}U–${device.uEnd}U` : '未分配 U 位'].filter(Boolean).join(' / ');
}

interface ContentProps {
  device: Device;
  catalog: Catalog;
  onSaved: () => Promise<void>;
}

interface Props extends Omit<ContentProps, 'device'> {
  device?: Device;
  visible: boolean;
  onClose: () => void;
  afterVisibleChange: (visible: boolean) => void;
  onView: () => void;
  onEdit?: () => void;
}

export function LifecycleStateTag({ state }: { state?: LifecycleState }) {
  return <Tag color={state ? lifecycleColors[state] : undefined}>{(state && lifecycleStates[state]) || '待核对'}</Tag>;
}

export default function LifecycleDrawer({ device, catalog, visible, onClose, afterVisibleChange, onView, onEdit, onSaved }: Props) {
  return (
    <Drawer
      title={device && (device.hostname || device.serial)}
      placement='right'
      width='min(560px, 100vw)'
      visible={visible}
      forceRender
      className='cmdb-lifecycle-drawer'
      onClose={onClose}
      afterVisibleChange={afterVisibleChange}
      extra={
        device && (
          <Space>
            <Button type='link' onClick={onView}>
              查看档案
            </Button>
            {onEdit && (
              <Button type='link' onClick={onEdit}>
                编辑档案
              </Button>
            )}
          </Space>
        )
      }
    >
      {device && <LifecycleContent key={device.id} device={device} catalog={catalog} onSaved={onSaved} />}
    </Drawer>
  );
}

function LifecycleContent({ device, catalog, onSaved }: ContentProps) {
  const [detail, setDetail] = useState<LifecycleDetails>();
  const [action, setAction] = useState<LifecycleAction>();
  const [saving, setSaving] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [form] = Form.useForm();
  const actionVersion = useRef<number>();
  const rackId = Form.useWatch('rackId', form);
  const detailPath = `lifecycle/${device.id}`;

  useEffect(() => {
    let active = true;
    setLoading(true);
    setError('');
    void api<LifecycleDetails>(detailPath)
      .then((result) => {
        if (active) {
          setDetail(result);
          setAction((current) => (current && result.actions.includes(current) ? current : undefined));
        }
      })
      .catch((failure: Error) => {
        if (active) setError(failure.message);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [detailPath, device.version, revision]);

  const record = detail ? detail.record : device.lifecycleRecord;
  const state = record?.state;
  const place = action === 'install' || action === 'move' || (action === 'repair_complete' && record?.previousState !== 'in_stock' && !device.uStart);
  const owner = place || action === 'adopt' || action === 'accept' || action === 'return';
  const location =
    (place && !rackId) ||
    (action === 'adopt' && !device.rackId) ||
    action === 'accept' ||
    action === 'return' ||
    action === 'unrack' ||
    action === 'repair' ||
    (action === 'repair_complete' && record?.previousState === 'in_stock');
  const evidenceLabel = action ? evidenceLabels[action] : undefined;

  const start = (next: LifecycleAction) => {
    actionVersion.current = detail?.version;
    setAction(next);
    setError('');
  };

  const loadMore = async () => {
    if (!detail?.next) return;
    setLoadingMore(true);
    setError('');
    try {
      const page = await api<LifecycleDetails>(`${detailPath}?before=${detail.next}`);
      setDetail((current) => (current?.next === detail.next ? { ...current, next: page.next, history: [...current.history, ...page.history] } : current));
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      setLoadingMore(false);
    }
  };

  const save = async (values: Record<string, unknown>) => {
    if (!detail || !action || !actionVersion.current || saving || loading) return;
    setSaving(true);
    setError('');
    try {
      await api(detailPath, 'POST', { ...values, action, version: actionVersion.current });
      setAction(undefined);
      setRevision((n) => n + 1);
      message.success('生命周期记录已保存');
      void onSaved().catch(() => {});
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className='cmdb-lifecycle-content'>
      <Descriptions size='small' column={1}>
        <Descriptions.Item label='生命周期状态'>
          <LifecycleStateTag state={state} />
          {!state && device.lifecycle && <Typography.Text type='secondary'>原状态 {device.lifecycle}</Typography.Text>}
        </Descriptions.Item>
        <Descriptions.Item label='序列号'>{device.serial}</Descriptions.Item>
        <Descriptions.Item label='实际位置'>{position({ ...device, lifecycleRecord: record ?? undefined })}</Descriptions.Item>
        <Descriptions.Item label='责任人'>{record?.owner || '—'}</Descriptions.Item>
        <Descriptions.Item label='所属业务'>{device.business || '—'}</Descriptions.Item>
      </Descriptions>
      <EnvironmentRelations objectRef={`asset:${device.id}`} />

      <Divider orientation='left'>生命周期操作</Divider>
      {error && (
        <Alert
          className='mb-3'
          type='error'
          showIcon
          message={error}
          action={
            <Button
              size='small'
              onClick={() => {
                setAction(undefined);
                setRevision((n) => n + 1);
              }}
            >
              刷新
            </Button>
          }
        />
      )}
      {record?.request && (
        <Alert
          className='mb-3'
          type='info'
          showIcon
          message={record.request.kind === 'request_retire' ? '退役待审批' : '处置待复核'}
          description={
            <Space direction='vertical' size={2}>
              <span>
                {record.request.actor || `用户 #${record.request.applicant}`} · {record.request.reason}
              </span>
              {record.request.method && (
                <span>
                  {record.request.method} · {record.request.recipient}
                </span>
              )}
              {record.request.evidence && <span>{record.request.evidence}</span>}
              <span>由申请人以外的管理员审批</span>
            </Space>
          }
        />
      )}
      {loading ? (
        <Spin />
      ) : (
        <Space wrap>
          {detail?.actions.map((item) => (
            <Button key={item} type={item === action ? 'primary' : 'default'} disabled={saving} onClick={() => start(item)}>
              {lifecycleActions[item]}
            </Button>
          ))}
        </Space>
      )}
      {!loading && !detail?.actions.length && !record?.request && <Typography.Text type='secondary'>暂无可执行操作</Typography.Text>}
      {action && detail?.actions.includes(action) && (
        <Form
          className='mt-4'
          key={action}
          form={form}
          layout='vertical'
          preserve={false}
          onFinish={save}
          initialValues={{ owner: record?.owner, rackId: device.rackId || undefined, uStart: device.uStart, uEnd: device.uEnd }}
        >
          {action === 'adopt' && (
            <Form.Item name='state' label='核对后的实际状态' rules={[{ required: true, message: '请选择实际状态' }]}>
              <Select
                options={Object.entries(lifecycleStates)
                  .slice(0, 4)
                  .filter(([key]) => key !== 'pending_use')
                  .map(([value, label]) => ({ value, label }))}
              />
            </Form.Item>
          )}
          {owner && (
            <Form.Item name='owner' label={action === 'return' || action === 'accept' ? '库房接收人' : '责任人'} rules={required}>
              <Input maxLength={120} />
            </Form.Item>
          )}
          {place && (
            <Form.Item name='rackId' label='实际机柜'>
              <Select
                allowClear
                placeholder='非上架设备可留空'
                options={catalog.racks.map((rack) => ({
                  value: rack.id,
                  label: `${catalog.rooms.find((room) => room.id === rack.roomId)?.name || ''} / ${rack.name} · ${rack.units}U`,
                }))}
              />
            </Form.Item>
          )}
          {place && rackId && (
            <Space wrap>
              <Form.Item name='uStart' label='起始 U 位' rules={[{ required: true, message: '请填写起始 U 位' }]}>
                <InputNumber min={1} max={60} precision={0} />
              </Form.Item>
              <Form.Item name='uEnd' label='结束 U 位' rules={[{ required: true, message: '请填写结束 U 位' }]}>
                <InputNumber min={1} max={60} precision={0} />
              </Form.Item>
            </Space>
          )}
          {location && (
            <Form.Item name='location' label={action === 'repair' ? '送修位置（在架维修可留空）' : '实际位置'} rules={action === 'repair' ? undefined : required}>
              <Input maxLength={160} />
            </Form.Item>
          )}
          {action === 'request_disposal' && (
            <>
              <Form.Item name='method' label='处置方式' rules={required}>
                <Input maxLength={120} />
              </Form.Item>
              <Form.Item name='recipient' label='接收人' rules={required}>
                <Input maxLength={120} />
              </Form.Item>
            </>
          )}
          <Form.Item name='reason' label={action === 'request_retire' ? '退役原因、影响业务及执行窗口' : '操作说明'} rules={required}>
            <Input.TextArea rows={2} maxLength={400} />
          </Form.Item>
          <Form.Item name='evidence' label={evidenceLabel || '相关凭证或单号（选填）'} rules={evidenceLabel ? required : undefined}>
            <Input.TextArea rows={2} maxLength={400} />
          </Form.Item>
          <Space>
            <Button type='primary' htmlType='submit' loading={saving} disabled={loading}>
              确认提交
            </Button>
            <Button disabled={saving} onClick={() => setAction(undefined)}>
              取消
            </Button>
          </Space>
        </Form>
      )}

      <Divider orientation='left'>生命周期时间线</Divider>
      {detail?.history.length ? (
        <Timeline>
          {detail.history.map((entry) => (
            <Timeline.Item key={entry.id}>
              <strong>{lifecycleActions[entry.action]}</strong>
              <Typography.Text className='ml-2' type='secondary'>
                {new Date(entry.createdAt).toLocaleString('zh-CN')} · {entry.actor || `用户 #${entry.userId}`}
              </Typography.Text>
              {entry.before !== entry.after && (
                <div>
                  {entry.before || '初始登记'} → {entry.after}
                </div>
              )}
              {entry.beforePlacement !== entry.afterPlacement && (
                <div>
                  {entry.beforePlacement || '—'} → {entry.afterPlacement || '—'}
                </div>
              )}
              {entry.reason && <div>{entry.reason}</div>}
              {entry.evidence && <div>凭证 · {entry.evidence}</div>}
              {entry.request?.method && (
                <div>
                  处置 · {entry.request.method} / {entry.request.recipient}
                </div>
              )}
            </Timeline.Item>
          ))}
        </Timeline>
      ) : (
        !loading && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description='还没有生命周期记录' />
      )}
      {!!detail?.next && (
        <Button onClick={() => void loadMore()} loading={loadingMore}>
          加载更早记录
        </Button>
      )}
    </div>
  );
}
