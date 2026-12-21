import React from 'react';
import { getAlertSeverityName, severityStyle, severities } from '@/utils/alertSeverity';

export default function SeverityLabel({ severity, filled, children }: { severity: number; filled?: boolean; children?: React.ReactNode }) {
  const name = getAlertSeverityName(severity);
  const { backgroundColor, color } = severityStyle(severity);
  if (!name) return <span>—</span>;
  return (
    <span
      data-alert-severity={severity}
      title={name}
      style={{
        whiteSpace: 'nowrap',
        ...(filled ? { backgroundColor, color, display: 'inline-block', padding: '0 7px', borderRadius: 4, lineHeight: '22px', fontSize: 12 } : {}),
      }}
    >
      {!filled && (
        <span
          aria-hidden='true'
          style={{ display: 'inline-block', width: 10, height: 10, borderRadius: '50%', marginRight: 6, backgroundColor, boxShadow: '0 0 0 1px #8886' }}
        />
      )}
      {children || name}
    </span>
  );
}

export function severityChoices() {
  return severities.map((value) => ({ value, label: <SeverityLabel severity={value} />, title: getAlertSeverityName(value) }));
}
