import React, { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Monitor, Moon, Sun } from 'lucide-react';

const modes = [
  { value: 'light', key: 'light_menu_map.light', Icon: Sun },
  { value: 'dark', key: 'light_menu_map.dark', Icon: Moon },
  { value: 'auto', key: 'system', Icon: Monitor },
] as const;
type Mode = (typeof modes)[number]['value'];
const storageKey = 'nightingale.login.theme';

function initialMode(): Mode {
  try {
    const saved = localStorage.getItem(storageKey);
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // Storage may be disabled.
  }
  return 'auto';
}

export function useLoginTheme() {
  const { t } = useTranslation('DarkModeSelect');
  const [mode, setMode] = useState<Mode>(initialMode);
  const [system] = useState(() => window.matchMedia('(prefers-color-scheme: dark)'));
  const [dark, setDark] = useState(system.matches);
  useEffect(() => {
    const update = () => setDark(system.matches);
    system.addEventListener('change', update);
    return () => system.removeEventListener('change', update);
  }, [system]);

  function choose(next: Mode) {
    setMode(next);
    try {
      localStorage.setItem(storageKey, next);
    } catch {
      // Keep this choice for the current page.
    }
  }

  return {
    theme: mode === 'auto' ? (dark ? 'dark' : 'light') : mode,
    selector: (
      <div className='gva-theme-mode-selector' role='group' aria-label={t('light_menu_map.theme')}>
        {modes.map(({ value, key, Icon }) => (
          <button
            className='gva-theme-mode-item'
            key={value}
            type='button'
            value={value}
            title={t(key)}
            aria-label={t(key)}
            aria-pressed={mode === value}
            onClick={() => choose(value)}
          >
            <Icon aria-hidden='true' strokeWidth={1.75} />
            <span>{t(key)}</span>
          </button>
        ))}
      </div>
    ),
  };
}
