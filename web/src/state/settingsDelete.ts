import type {
  ApiKeyView,
  ModelAliasSettings,
  ProviderSettings,
  SettingsSection,
} from './settingsTypes.ts';
import type { DeleteBlocker, DeleteBlockerAction } from './settingsDrafts.ts';

export function deleteBlockerAction(action: DeleteBlockerAction): {
  label: string;
  section: SettingsSection;
} {
  return action === 'models'
    ? { label: 'Open Models', section: 'models' }
    : { label: 'Open Agent settings', section: 'agent' };
}

export function modelDeleteBlocker(model: ModelAliasSettings): DeleteBlocker | null {
  if (model.referenced_by.length === 0) return null;
  return {
    title: 'Can\'t delete model alias "' + model.alias + '"',
    message: 'Used by ' + model.referenced_by.join(', ') + '. Change it in Agent settings first.',
    actions: ['agent'],
  };
}

export function providerDeleteBlocker(
  provider: ProviderSettings,
  providers: ProviderSettings[],
): DeleteBlocker | null {
  const refAliases = provider.referenced_by
    .filter((ref) => ref.startsWith('models.'))
    .map((ref) => ref.slice('models.'.length));
  const aliases = Array.from(new Set([...provider.model_aliases, ...refAliases])).sort();
  const agentRefs = provider.referenced_by.filter((ref) => !ref.startsWith('models.'));
  if (aliases.length > 0 || agentRefs.length > 0) {
    const messages: string[] = [];
    const actions: DeleteBlocker['actions'] = [];
    if (aliases.length > 0) {
      messages.push(
        'Used by model aliases: ' + aliases.join(', ') + '. Delete those aliases first.',
      );
      actions.push('models');
    }
    if (agentRefs.length > 0) {
      messages.push('Used by ' + agentRefs.join(', ') + '. Change it in Agent settings first.');
      actions.push('agent');
    }
    return {
      title: 'Can\'t delete provider "' + provider.name + '"',
      message: messages.join('\n'),
      actions,
    };
  }
  if (providers.length <= 1) {
    return {
      title: 'Can\'t delete provider "' + provider.name + '"',
      message: 'At least one provider is required.',
      actions: [],
    };
  }
  return null;
}

export function deleteSessionWarning(
  count: number,
  subject: 'model' | 'provider',
): string | null {
  if (count <= 0) return null;
  if (count === 1) {
    return `1 saved session still uses this ${subject}. Its next message will fail until you choose another ${subject} in that session.`;
  }
  return `${count} saved sessions still use this ${subject}. Their next message will fail until you choose another ${subject} in those sessions.`;
}

export function apiKeySummary(view: ApiKeyView | null): { text: string; warning: string | null } {
  if (!view || !view.configured) return { text: 'Key: not set', warning: null };
  if (view.source === 'inline') return { text: 'Key: stored in config', warning: null };
  return {
    text: 'Key: ${' + view.env_var + '}',
    warning: view.env_present ? null : 'Environment variable is not set',
  };
}
