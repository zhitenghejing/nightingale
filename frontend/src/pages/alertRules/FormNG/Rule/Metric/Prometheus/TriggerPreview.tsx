import React from 'react';
import { Tag } from 'antd';
import { Activity, ArrowRight } from 'lucide-react';
import SeverityLabel from '@/components/SeverityLabel';
import { getAlertSeverityName, severityStyle } from '@/utils/alertSeverity';
import type { ProfileMetric } from '@/services/collection';
import type { MetricCondition } from '@/pages/builtInComponents/catalog';
import { metricExample, metricUnit, sample } from '@/pages/builtInComponents/metricRule';
import { durationText, intervalSeconds, previewTimes } from './ruleTemplates';

interface Props {
  metric: ProfileMetric;
  condition: MetricCondition;
  severity: number;
  seconds: number;
  cron: string;
}
const clock = (t: number) => '14:' + String(Math.floor(t / 60)).padStart(2, '0') + (t % 60 ? ':' + String(t % 60).padStart(2, '0') : '');
const x = (seconds: number) => 45 + (seconds / 1800) * 440;

export default function TriggerPreview({ metric, condition, severity, seconds, cron }: Props) {
  const values = metricExample(metric).values;
  const unit = metricUnit(metric);
  const times = previewTimes(values, condition, seconds, intervalSeconds(cron));
  const start = times?.start;
  const fire = times?.fire;
  const { threshold } = condition;
  const low = Math.min(threshold, 0);
  const high = Math.max(threshold, values === sample ? 100 : 4);
  const y = (value: number) => 173 - ((value - low) / (high - low)) * 145;
  const at = (sec: number) => {
    const i = Math.floor(sec / 60);
    return values[i] + ((sec % 60) / 60) * ((values[i + 1] ?? values[i]) - values[i]);
  };
  const line = values.map((v, i) => x(i * 60) + ',' + y(v));
  const violet = 'var(--fc-violet-9)';
  const color = fire === undefined ? '#d88320' : severityStyle(severity).backgroundColor;
  return (
    <>
      <div className='rule-preview-title'>
        <h3>
          <Activity size={18} />
          触发预览
        </h3>
        <span>模拟数据 · 近 30 分钟</span>
      </div>
      <div className='rule-now'>
        <strong>
          {values[30]}
          {unit}
        </strong>
        {times &&
          (fire !== undefined ? (
            <SeverityLabel filled severity={severity}>
              已触发{getAlertSeverityName(severity)}
            </SeverityLabel>
          ) : (
            <Tag color={start === undefined ? 'green' : 'orange'}>{start === undefined ? '当前正常' : '等待满足时长'}</Tag>
          ))}
      </div>
      <svg className='rule-chart' viewBox='0 0 510 205' role='img' aria-label={'模拟趋势，阈值 ' + threshold + unit}>
        {[0, 1, 2, 3, 4].map((i) => {
          const v = low + ((high - low) * i) / 4;
          return (
            <g key={i}>
              <text x={37} y={y(v) + 4} textAnchor='end'>
                {Number(v.toPrecision(3))}
                {unit === '%' && '%'}
              </text>
              <path d={'M45 ' + y(v) + 'H485'} stroke='var(--fc-border-color)' strokeDasharray='3 3' />
            </g>
          );
        })}
        {[0, 300, 600, 900, 1200, 1500, 1800].map((t) => (
          <text key={t} x={x(t)} y={197} textAnchor='middle'>
            {clock(t)}
          </text>
        ))}
        <polygon points={'45,173 ' + line.join(' ') + ' 485,173'} fill={violet} opacity={0.09} />
        <polyline points={line.join(' ')} stroke={violet} strokeLinejoin='round' strokeWidth={2.6} fill='none' />
        {start !== undefined && (
          <>
            <rect x={x(start)} y={28} height={145} width={485 - x(start)} fill={color} opacity={0.07} />
            <polyline
              points={[x(start) + ',' + y(at(start)), ...line.slice(Math.floor(start / 60) + 1)].join(' ')}
              fill='none'
              stroke={color}
              strokeWidth={2.8}
              strokeLinejoin='round'
            />
          </>
        )}
        <path d={'M45 ' + y(threshold) + 'H485'} stroke='#d88320' strokeDasharray='6 4' />
        <text x={52} y={y(threshold) - 6} style={{ fill: 'var(--fc-text-2)' }}>
          阈值 {threshold}
          {unit}
        </text>
        {fire !== undefined && (
          <>
            <path d={'M' + x(fire) + ' 28V173'} stroke={color} strokeDasharray='4 4' />
            <circle cx={x(fire)} cy={y(at(fire))} r={5} stroke='white' strokeWidth={2} fill={color} />
            <text x={x(fire)} y={16} textAnchor={fire > 900 ? 'end' : 'start'}>
              {clock(fire)} 触发
            </text>
          </>
        )}
        <circle cx={485} cy={y(values[30])} r={4} fill={start === undefined ? violet : color} />
      </svg>
      <div className='rule-events'>
        {!times ? (
          '当前执行频率不支持模拟触发时间。'
        ) : start === undefined ? (
          '当前模拟值未满足告警条件。'
        ) : (
          <>
            <b>{clock(start)}</b> 开始满足条件 <ArrowRight size={15} />
            {fire !== undefined ? (
              <>
                <b>{clock(fire)}</b> 触发告警
              </>
            ) : (
              '已持续 ' + durationText(1800 - start)
            )}
          </>
        )}
      </div>
    </>
  );
}
