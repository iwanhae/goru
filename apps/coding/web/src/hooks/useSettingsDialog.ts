import { useCallback, useState } from 'react';
import type { SettingsChangeKind, SettingsSection } from '../state/settingsTypes';
import { useSettings } from './useSettings';

interface UseSettingsDialogOptions {
  onChanged: (kind: SettingsChangeKind) => void;
}

export function useSettingsDialog({ onChanged }: UseSettingsDialogOptions) {
  const settings = useSettings({ onChanged });
  const [open, setOpen] = useState(false);
  const [section, setSection] = useState<SettingsSection>('providers');
  const load = settings.load;

  const openSettings = useCallback(
    (initial: SettingsSection = 'providers') => {
      setSection(initial);
      setOpen(true);
      void load();
    },
    [load],
  );

  const closeSettings = useCallback(() => {
    setOpen(false);
  }, []);

  return { open, section, settings, openSettings, closeSettings };
}
