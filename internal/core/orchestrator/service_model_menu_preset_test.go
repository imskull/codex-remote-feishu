package orchestrator

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func TestBuiltInModelMenuWithoutCatalog(t *testing.T) {
	for _, tt := range []struct {
		name string
		inst *state.InstanceRecord
	}{
		{"detached", nil},
		{"missing", &state.InstanceRecord{}},
		{"empty", &state.InstanceRecord{ModelCatalog: &agentproto.ModelCatalogSnapshot{}}},
		{"unsupported", &state.InstanceRecord{ModelCatalog: &agentproto.ModelCatalogSnapshot{Unsupported: true}}},
		{"error", &state.InstanceRecord{ModelCatalog: &agentproto.ModelCatalogSnapshot{ErrorMessage: "offline"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			svc := newServiceForTest(&now)
			options, truncated := svc.modelCatalogCommandOptions(nil, tt.inst)
			if truncated || len(options) != 1 || options[0].Value != builtInModelMenuValue || options[0].Label != "GPT-6.3 Astra" {
				t.Fatalf("unexpected built-in menu: %#v truncated=%v", options, truncated)
			}
			_, status := svc.maybeModelCatalogStatusText(nil, tt.inst, agentproto.BackendCodex, false)
			if !strings.Contains(status, "可选择预设模型 GPT-6.3 Astra，也可手动输入模型名") {
				t.Fatalf("missing preset/manual guidance: %q", status)
			}
			if _, found := modelCatalogEntryForModel(tt.inst, builtInModelMenuValue); found {
				t.Fatal("menu preset must not become capability metadata")
			}
		})
	}
}

func TestBuiltInModelMenuPreservesCatalogAndLimit(t *testing.T) {
	for _, position := range []int{-1, 1, 55} {
		t.Run(fmt.Sprint(position), func(t *testing.T) {
			now := time.Now()
			svc := newServiceForTest(&now)
			catalog := &agentproto.ModelCatalogSnapshot{}
			for i := 0; i < 60; i++ {
				entry := agentproto.ModelCatalogEntry{Model: fmt.Sprintf("model-%d", i)}
				if i == position {
					entry.Model, entry.DisplayName = builtInModelMenuValue, "Upstream Astra"
				}
				catalog.Entries = append(catalog.Entries, entry)
			}
			before := agentproto.CloneModelCatalogSnapshot(catalog)
			options, truncated := svc.modelCatalogCommandOptions(nil, &state.InstanceRecord{ModelCatalog: catalog})
			count := 0
			for _, option := range options {
				if option.Value == builtInModelMenuValue {
					count++
					if position >= 0 && option.Label != "Upstream Astra" {
						t.Fatalf("lost upstream label: %#v", option)
					}
				}
			}
			if count != 1 || len(options) != 50 || !truncated || !reflect.DeepEqual(before, catalog) {
				t.Fatalf("invalid capped menu or mutated catalog: count=%d options=%d truncated=%v", count, len(options), truncated)
			}
			if position == 1 && options[1].Value != builtInModelMenuValue {
				t.Fatal("changed visible upstream order")
			}
		})
	}
}

func TestBuiltInModelMenuIsolation(t *testing.T) {
	for _, tt := range []struct {
		name    string
		profile state.CodexProfileSummary
		backend agentproto.Backend
		hidden  bool
		want    string
	}{
		{name: "hidden", backend: agentproto.BackendCodex, hidden: true},
		{name: "claude", backend: agentproto.BackendClaude},
		{name: "opencode", backend: agentproto.BackendOpenCode},
		{name: "fixed", backend: agentproto.BackendCodex, profile: state.CodexProfileSummary{Kind: state.CodexProfileKindAPI, Model: "custom-fixed"}, want: "custom-fixed"},
		{name: "deepseek endpoint", backend: agentproto.BackendCodex, profile: state.CodexProfileSummary{Kind: state.CodexProfileKindAPI, BaseURL: "https://api.deepseek.com", Model: "gpt-5.5"}},
		{name: "mimo prefix", backend: agentproto.BackendCodex, profile: state.CodexProfileSummary{Kind: state.CodexProfileKindAPI, BaseURL: "https://proxy.example", Model: "mimo-v2.5"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			svc := newServiceForTest(&now)
			tt.profile.ID = "test-profile"
			svc.MaterializeCodexProfiles([]state.CodexProfileSummary{tt.profile})
			svc.MaterializeSurfaceResumeWithCodexProfile("surface", "", "chat", "user", state.ProductModeNormal, tt.backend, tt.profile.ID, "", "", "")
			inst := &state.InstanceRecord{Backend: tt.backend}
			if tt.hidden {
				inst.ModelCatalog = &agentproto.ModelCatalogSnapshot{Entries: []agentproto.ModelCatalogEntry{{Model: builtInModelMenuValue, Hidden: true}}}
			}
			options, _ := svc.modelCatalogCommandOptions(svc.root.Surfaces["surface"], inst)
			if tt.want == "" && len(options) != 0 || tt.want != "" && (len(options) != 1 || options[0].Value != tt.want) {
				t.Fatalf("unexpected isolated menu: %#v", options)
			}
		})
	}
}

func TestBuiltInModelMenuDetachedSelection(t *testing.T) {
	now := time.Now()
	svc := newServiceForTest(&now)
	svc.MaterializeSurfaceResumeContract("feishu:app:user:ou_user", "app", "ou_user", "ou_user", state.HeadlessCodexSurfaceBackendContract(state.NativeCodexProfileID), state.SurfaceVerbosityNormal, state.PlanModeSettingOff)
	surface := svc.root.Surfaces["feishu:app:user:ou_user"]
	view := svc.buildConfigCommandView(surface, control.FeishuCommandModel)
	if len(view.Config.FormOptions) != 1 || view.Config.FormOptions[0].Value != builtInModelMenuValue {
		t.Fatalf("missing detached preset: %#v", view.Config)
	}
	svc.ApplySurfaceAction(control.Action{Kind: control.ActionModelCommand, SurfaceSessionID: surface.SurfaceSessionID, GatewayID: "app", ChatID: "ou_user", ActorUserID: "ou_user", Text: "/model " + view.Config.FormOptions[0].Value})
	if got := svc.resolveNextPromptSummary(nil, surface, "", "", state.ModelConfigRecord{}).EffectiveModel; got != builtInModelMenuValue {
		t.Fatalf("preset was not selected: %q", got)
	}
}
