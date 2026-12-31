import type { ApiKeyView, ModelAliasSettings, ProviderSettings } from './types.ts';
import type { DeleteBlocker } from './settingsDrafts.ts';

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

export function modelDeleteSessionWarning(model: ModelAliasSettings): string | null {
  if (model.session_count <= 0) return null;
  const count = model.session_count;
  return count === 1
    ? '1 saved session still uses this model. Its next message will fail until you choose another model in that session.'
    : `${count} saved sessions still use this model. Their next message will fail until you choose another model in those sessions.`;
}

export function providerDeleteSessionWarning(provider: ProviderSettings): string | null {
  if (provider.session_count <= 0) return null;
  const count = provider.session_count;
  return count === 1
    ? '1 saved session still uses this provider. Its next message will fail until you choose another provider in that session.'
    : `${count} saved sessions still use this provider. Their next message will fail until you choose another provider in those sessions.`;
}

export function apiKeySummary(view: ApiKeyView | null): { text: string; warning: string | null } {
  if (!view || !view.configured) return { text: 'Key: not set', warning: null };
  if (view.source === 'inline') return { text: 'Key: stored in config', warning: null };
  return {
    text: 'Key: ${' + view.env_var + '}',
    warning: view.env_present ? null : 'Environment variable is not set',
  };
}
