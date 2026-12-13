package orchestrator

import (
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/codexcatalog"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

const builtInModelMenuValue = "gpt-6.3-astra"

// This is a menu choice, not model capability or reasoning metadata.
func (s *Service) builtInModelMenuAvailable(surface *state.SurfaceConsoleRecord, inst *state.InstanceRecord) bool {
	if s.promptConfigBackend(inst, surface) != agentproto.BackendCodex {
		return false
	}
	if profile, ok := s.surfaceCodexProfileSummary(surface); ok {
		if _, fixed := fixedCodexAPIProfileModel(profile); fixed {
			return false
		}
		if _, embedded := codexcatalog.IdentifyEmbeddedCatalog(profile.BaseURL, profile.Model); embedded {
			return false
		}
	}
	if inst != nil && inst.ModelCatalog != nil {
		for _, entry := range inst.ModelCatalog.Entries {
			if strings.EqualFold(strings.TrimSpace(entry.Model), builtInModelMenuValue) && entry.Hidden {
				return false
			}
		}
	}
	return true
}

func (s *Service) withBuiltInModelMenuOption(surface *state.SurfaceConsoleRecord, inst *state.InstanceRecord, entries []agentproto.ModelCatalogEntry) []agentproto.ModelCatalogEntry {
	if !s.builtInModelMenuAvailable(surface, inst) {
		return entries
	}
	preset := agentproto.ModelCatalogEntry{Model: builtInModelMenuValue, DisplayName: "GPT-6.3 Astra"}
	for i, entry := range entries {
		if !strings.EqualFold(entry.Model, builtInModelMenuValue) {
			continue
		}
		if i < modelCatalogMenuOptionLimit {
			return entries
		}
		// Keep upstream metadata when bringing an otherwise truncated choice into view.
		preset = entry
		entries = append(entries[:i], entries[i+1:]...)
		return append([]agentproto.ModelCatalogEntry{preset}, entries...)
	}
	if len(entries) >= modelCatalogMenuOptionLimit {
		return append([]agentproto.ModelCatalogEntry{preset}, entries...)
	}
	return append(entries, preset)
}
