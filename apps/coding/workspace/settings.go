package workspace

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"

	"goru/apps/coding/config"
)

func (r *Workspace) GetSettings(ctx context.Context) (SettingsSnapshot, error) {
	cfg, revision := r.config.CurrentWithGeneration()
	return r.settingsSnapshot(cfg, revision), nil
}

func (r *Workspace) settingsSnapshot(cfg config.Config, revision uint64) SettingsSnapshot {
	providerNames := slices.Sorted(maps.Keys(cfg.Providers))
	modelAliases := slices.Sorted(maps.Keys(cfg.Models))

	aliasCounts, providerCounts := r.sessionCounts(cfg)
	aliasesByProvider := make(map[string][]string, len(providerNames))
	for _, alias := range modelAliases {
		prov := cfg.Models[alias].Provider
		aliasesByProvider[prov] = append(aliasesByProvider[prov], alias)
	}

	providers := make([]ProviderSettings, 0, len(providerNames))
	for _, name := range providerNames {
		p := cfg.Providers[name]
		aliases := aliasesByProvider[name]
		if aliases == nil {
			aliases = []string{}
		}
		authMethod := p.AuthMethod
		var oauth *OAuthSettings
		if authMethod == config.ProviderAuthMethodOAuth {
			oauth = &OAuthSettings{}
			if p.OAuth != nil && strings.TrimSpace(p.OAuth.AccessToken) != "" {
				oauth.SignedIn = true
				oauth.OrgID = p.OAuth.OrgID
				oauth.OrgName = p.OAuth.OrgName
			}
		}
		providers = append(providers, ProviderSettings{
			Name:                name,
			Type:                p.Type,
			BaseURL:             p.BaseURL,
			AuthMethod:          authMethod,
			OAuth:               oauth,
			AutoDiscover:        p.AutoDiscover,
			HeaderTimeoutSec:    p.HeaderTimeoutSec,
			ChunkIdleTimeoutSec: p.ChunkIdleTimeoutSec,
			APIKey:              apiKeyView(p.APIKey),
			ModelAliases:        aliases,
			ReferencedBy:        providerReferencedBy(cfg, name),
			SessionCount:        providerCounts[name],
		})
	}

	models := make([]ModelAliasSettings, 0, len(modelAliases))
	for _, alias := range modelAliases {
		mc := cfg.Models[alias]
		effective, _ := r.catalog.contextWindow(cfg, alias)
		models = append(models, ModelAliasSettings{
			Alias:                  alias,
			Provider:               mc.Provider,
			Model:                  mc.Model,
			Name:                   mc.Name,
			ContextWindow:          mc.ContextWindow,
			EffectiveContextWindow: effective,
			ReferencedBy:           aliasReferencedBy(cfg, alias),
			SessionCount:           aliasCounts[alias],
		})
	}

	activeAddr := r.config.InitialServerAddr()
	return SettingsSnapshot{
		Revision: revision,
		Server: ServerSettings{
			Addr:            cfg.Server.Addr,
			ActiveAddr:      activeAddr,
			RestartRequired: cfg.Server.Addr != activeAddr,
		},
		Providers: providers,
		Models:    models,
		Agent: AgentSettings{
			DefaultModel:       cfg.Agent.DefaultModel,
			MaxSteps:           cfg.Agent.MaxSteps,
			SystemPrompt:       cfg.Agent.SystemPrompt,
			AppendSystemPrompt: cfg.Agent.AppendSystemPrompt,
			Compaction: CompactionSettings{
				Enabled:          cfg.Agent.Compaction.IsEnabled(),
				ReserveTokens:    cfg.Agent.Compaction.ReserveTokens,
				KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
				Model:            cfg.Agent.Compaction.Model,
			},
			Subagents: SubagentsSettings{
				MaxDepth: cfg.Agent.Subagents.MaxDepth,
			},
		},
		Tools: ToolsSettings{
			Shell: ShellSettings{
				DefaultTimeoutSec:  cfg.Tools.Shell.DefaultTimeoutSec,
				MaxTimeoutSec:      cfg.Tools.Shell.MaxTimeoutSec,
				SpillRetentionDays: cfg.Tools.Shell.SpillRetentionDays,
			},
		},
	}
}

func (r *Workspace) sessionModels() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	models := make([]string, 0, len(r.sessions))
	for _, sess := range r.sessions {
		models = append(models, sess.meta.Model)
	}
	return models
}

func (r *Workspace) sessionCounts(cfg config.Config) (map[string]int, map[string]int) {
	aliasCounts := make(map[string]int)
	providerCounts := make(map[string]int)
	for _, model := range r.sessionModels() {
		if model == "" {
			continue
		}
		if mc, ok := cfg.Models[model]; ok {
			aliasCounts[model]++
			providerCounts[mc.Provider]++
			continue
		}
		prov, _, hasSlash := strings.Cut(model, "/")
		if !hasSlash {
			continue
		}
		if _, ok := cfg.Providers[prov]; ok {
			providerCounts[prov]++
		}
	}
	return aliasCounts, providerCounts
}

func apiKeyView(raw string) ApiKeyView {
	if strings.TrimSpace(raw) == "" {
		return ApiKeyView{}
	}
	if name, ok := config.APIKeyEnvVar(raw); ok {
		present := false
		if value, exists := os.LookupEnv(name); exists && value != "" {
			present = true
		}
		return ApiKeyView{Configured: true, Source: "env", EnvVar: name, EnvPresent: &present}
	}
	return ApiKeyView{Configured: true, Source: "inline"}
}

type configModelReference struct {
	path       string
	raw        string
	resolved   config.ModelRef
	definition bool
}

func configModelReferences(cfg config.Config) []configModelReference {
	refs := make([]configModelReference, 0, len(cfg.Models)+len(cfg.Agent.Subagents.Agents)+2)
	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
		mc := cfg.Models[alias]
		refs = append(refs, configModelReference{
			path:       "models." + alias,
			raw:        alias,
			resolved:   config.ModelRef{Provider: mc.Provider, Model: mc.Model, Alias: true},
			definition: true,
		})
	}
	add := func(path, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		resolved, err := config.ResolveModelRef(cfg, raw)
		if err != nil {
			return
		}
		refs = append(refs, configModelReference{path: path, raw: raw, resolved: resolved})
	}
	add("agent.default_model", cfg.Agent.DefaultModel)
	add("agent.compaction.model", cfg.Agent.Compaction.Model)
	for _, name := range slices.Sorted(maps.Keys(cfg.Agent.Subagents.Agents)) {
		add("agent.subagents.agents."+name+".model", cfg.Agent.Subagents.Agents[name].Model)
	}
	return refs
}

func providerReferencedBy(cfg config.Config, name string) []string {
	refs := make([]string, 0)
	for _, ref := range configModelReferences(cfg) {
		if ref.resolved.Provider == name {
			refs = append(refs, ref.path)
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}

func aliasReferencedBy(cfg config.Config, alias string) []string {
	refs := make([]string, 0, 2)
	for _, ref := range configModelReferences(cfg) {
		if !ref.definition && ref.resolved.Alias && ref.raw == alias {
			refs = append(refs, ref.path)
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}
