package orchestrator

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

type goalUserCommand struct {
	SurfaceID string
	ThreadID  string
	Action    string
	// PatchMessageID is the card that issued the command. It stays empty for
	// typed commands, whose source message is plain text and cannot be patched.
	PatchMessageID string
	Note           string
}

const goalUnknownSubcommandNote = "`/goal` 后面的内容不是可识别的子命令，已按查看状态处理。创建目标请用 `/goal new <目标>`，或发送 `/goal new` 打开表单。"

// goalPatchMessageID returns the message a goal result may patch in place: only
// a card callback owns one. A typed command's MessageID is the user's own text.
func goalPatchMessageID(action control.Action) string {
	if !commandCardOwnsInlineResult(action) {
		return ""
	}
	return strings.TrimSpace(action.MessageID)
}

// splitGoalCommandText returns the lower-cased subcommand and the raw remainder
// of a `/goal ...` command, keeping the remainder's inner whitespace intact.
func splitGoalCommandText(text string) (string, string) {
	text = strings.TrimSpace(text)
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return "", ""
	}
	body := strings.TrimSpace(text[len(fields[0]):])
	return strings.ToLower(fields[1]), strings.TrimSpace(body[len(fields[1]):])
}

type pendingGoalFingerprint struct {
	Fingerprint goalFingerprint
	CapturedAt  time.Time
}

type goalFingerprint struct {
	GoalMissing bool
	CreatedAt   int64
	Objective   string
	TokenBudget *int64
}

const goalPendingFingerprintTTL = 10 * time.Minute

func (s *Service) handleGoalCommand(surface *state.SurfaceConsoleRecord, action control.Action) []eventcontract.Event {
	if s.surfaceIsHeadless(surface) && s.surfaceBackend(surface) == agentproto.BackendClaude {
		return s.handleClaudeGoalCommand(surface, action)
	}
	if !s.surfaceIsHeadless(surface) || s.surfaceBackend(surface) != agentproto.BackendCodex {
		return s.inlineCommandCardEvents(surface, action, control.FeishuCatalogConfigView{
			StatusKind: "error",
			StatusText: "Goal 支持 Codex/Claude headless 模式，请先 `/mode codex` 或 `/mode claude`。",
		})
	}
	threadID := strings.TrimSpace(surface.SelectedThreadID)
	if threadID == "" {
		return s.inlineCommandCardEvents(surface, action, control.FeishuCatalogConfigView{
			StatusKind: "error",
			StatusText: "当前没有精确选中的会话，无法操作 Goal。请先 `/list` 或 `/use` 选中一个 Codex 会话。",
		})
	}
	inst := s.root.Instances[surface.AttachedInstanceID]
	if inst == nil || !inst.Online {
		return s.inlineCommandCardEvents(surface, action, control.FeishuCatalogConfigView{
			StatusKind: "error",
			StatusText: "当前实例不可用，暂时无法操作 Goal。",
		})
	}
	if thread := inst.Threads[threadID]; thread != nil && (threadIsReview(thread) || thread.TrafficClass == agentproto.TrafficClassInternalHelper) {
		return s.inlineCommandCardEvents(surface, action, control.FeishuCatalogConfigView{
			StatusKind: "error",
			StatusText: "当前会话是审阅/辅助会话，不支持 Goal。",
		})
	}

	parts := strings.Fields(strings.TrimSpace(action.Text))
	sub := ""
	if len(parts) > 1 {
		sub = strings.ToLower(parts[1])
	}
	patchMessageID := goalPatchMessageID(action)
	switch sub {
	case "new", "edit":
		objective, budget, ok := parseGoalObjectiveAndBudget(parts)
		if !ok {
			return s.inlineCommandCardEvents(surface, action, control.FeishuCatalogConfigView{
				StatusKind: "error",
				StatusText: "无法解析 `--budget`，请输入整数 token 数量。",
			})
		}
		if objective == "" {
			s.captureGoalFingerprint(surface, threadID, sub)
			return []eventcontract.Event{s.pageEvent(surface, s.goalCommandFormPage(surface, sub))}
		}
		if !s.goalFingerprintAllows(surface, threadID, sub) {
			return []eventcontract.Event{s.pageEvent(surface, s.goalStalePage(surface))}
		}
		return s.issueGoalCommand(surface, threadID, "set", goalSetCommand(threadID, objective, budget, "user_control"), patchMessageID, "")
	case "pause":
		return s.issueGoalCommand(surface, threadID, "pause", goalStatusCommand(threadID, "paused", "user_control"), patchMessageID, "")
	case "resume":
		return s.issueGoalCommand(surface, threadID, "resume", goalStatusCommand(threadID, "active", "user_control"), patchMessageID, "")
	case "clear":
		confirm := false
		for _, part := range parts[2:] {
			if strings.TrimSpace(part) == "--confirm" {
				confirm = true
			}
		}
		if !confirm {
			s.captureGoalFingerprint(surface, threadID, "clear")
			return []eventcontract.Event{s.pageEvent(surface, s.goalClearConfirmPage(surface))}
		}
		if !s.goalFingerprintAllows(surface, threadID, "clear") {
			return []eventcontract.Event{s.pageEvent(surface, s.goalStalePage(surface))}
		}
		return s.issueGoalCommand(surface, threadID, "clear", goalClearCommand(threadID, "user_control"), patchMessageID, "")
	case "", "status":
		return s.issueGoalCommand(surface, threadID, "get", goalGetCommand(threadID, "user_control"), patchMessageID, "")
	default:
		return s.issueGoalCommand(surface, threadID, "get", goalGetCommand(threadID, "user_control"), patchMessageID, goalUnknownSubcommandNote)
	}
}

func parseGoalObjectiveAndBudget(parts []string) (string, *int64, bool) {
	var budget *int64
	objectiveParts := make([]string, 0, len(parts))
	for index := 2; index < len(parts); index++ {
		part := strings.TrimSpace(parts[index])
		if part == "--budget" && index+1 < len(parts) {
			if value, err := strconv.ParseInt(strings.TrimSpace(parts[index+1]), 10, 64); err == nil {
				budget = &value
			} else {
				return "", nil, false
			}
			index++
			continue
		}
		if strings.HasPrefix(part, "--budget=") {
			if value, err := strconv.ParseInt(strings.TrimPrefix(part, "--budget="), 10, 64); err == nil {
				budget = &value
			} else {
				return "", nil, false
			}
			continue
		}
		objectiveParts = append(objectiveParts, part)
	}
	return strings.Join(objectiveParts, " "), budget, true
}

func goalSetCommand(threadID, objective string, budget *int64, purpose string) *agentproto.Command {
	command := &agentproto.Command{
		Kind:   agentproto.CommandThreadGoalSet,
		Target: agentproto.Target{ThreadID: threadID},
		Goal: agentproto.GoalCommand{
			Objective: objective,
			Purpose:   purpose,
		},
	}
	if budget != nil {
		command.Goal.TokenBudget = budget
	}
	return command
}

func goalStatusCommand(threadID, status, purpose string) *agentproto.Command {
	return &agentproto.Command{
		Kind:   agentproto.CommandThreadGoalSet,
		Target: agentproto.Target{ThreadID: threadID},
		Goal: agentproto.GoalCommand{
			Status:  status,
			Purpose: purpose,
		},
	}
}

func goalClearCommand(threadID, purpose string) *agentproto.Command {
	return &agentproto.Command{
		Kind:   agentproto.CommandThreadGoalClear,
		Target: agentproto.Target{ThreadID: threadID},
		Goal: agentproto.GoalCommand{
			Purpose: purpose,
		},
	}
}

func goalGetCommand(threadID, purpose string) *agentproto.Command {
	return &agentproto.Command{
		Kind:   agentproto.CommandThreadGoalGet,
		Target: agentproto.Target{ThreadID: threadID},
		Goal: agentproto.GoalCommand{
			Purpose: purpose,
		},
	}
}

func (s *Service) issueGoalCommand(surface *state.SurfaceConsoleRecord, threadID, actionName string, command *agentproto.Command, patchMessageID, note string) []eventcontract.Event {
	commandID := s.nextAgentCommandID()
	command.CommandID = commandID
	if s.goalUserCommands == nil {
		s.goalUserCommands = map[string]goalUserCommand{}
	}
	s.goalUserCommands[commandID] = goalUserCommand{
		SurfaceID:      surface.SurfaceSessionID,
		ThreadID:       threadID,
		Action:         actionName,
		PatchMessageID: patchMessageID,
		Note:           note,
	}
	events := []eventcontract.Event{{
		Kind:             eventcontract.KindAgentCommand,
		SurfaceSessionID: surface.SurfaceSessionID,
		Command:          command,
	}}
	if actionName != "get" && patchMessageID != "" {
		loading := goalLoadingPage(surface)
		loading.MessageID = patchMessageID
		loading.Patchable = true
		events = append(events, s.pageEvent(surface, loading))
	}
	return events
}

func (s *Service) failGoalUserCommand(surfaceID, commandID string, err error) []eventcontract.Event {
	if s.goalUserCommands == nil {
		return nil
	}
	userCommand, ok := s.goalUserCommands[commandID]
	if !ok {
		return nil
	}
	delete(s.goalUserCommands, commandID)
	surface := s.root.Surfaces[userCommand.SurfaceID]
	if surface == nil {
		return nil
	}
	text := "消息未成功发送到本地 Codex，Goal 操作未执行。"
	if err != nil {
		if problem := agentproto.ErrorInfoFromError(err, agentproto.ErrorInfo{}); strings.TrimSpace(problem.Message) != "" {
			text = strings.TrimSpace(problem.Message)
		}
	}
	page := s.goalErrorPage(surface, "Goal 操作失败", text)
	if userCommand.PatchMessageID != "" {
		page.MessageID = userCommand.PatchMessageID
		page.Patchable = true
	}
	return []eventcontract.Event{s.pageEvent(surface, page)}
}

func (s *Service) applyGoalUserCommandResult(instanceID string, event agentproto.Event) []eventcontract.Event {
	if s.goalUserCommands == nil {
		return nil
	}
	userCommand, ok := s.goalUserCommands[event.CommandID]
	if !ok {
		return nil
	}
	delete(s.goalUserCommands, event.CommandID)
	surface := s.root.Surfaces[userCommand.SurfaceID]
	if surface == nil {
		return nil
	}
	var page control.FeishuPageView
	if event.ErrorMessage != "" {
		page = s.goalErrorPage(surface, "Goal 操作失败", event.ErrorMessage)
	} else if userCommand.Action == "clear" {
		page = s.goalClearedPage(surface)
	} else if event.ThreadGoal == nil {
		page = s.goalSyncPendingPage(surface)
	} else {
		page = goalStatusPage(surface, event.ThreadGoal)
	}
	if userCommand.Note != "" {
		page.NoticeSections = append(page.NoticeSections, control.FeishuCardTextSection{Lines: []string{userCommand.Note}})
	}
	if userCommand.PatchMessageID != "" {
		page.MessageID = userCommand.PatchMessageID
		page.Patchable = true
	}
	return []eventcontract.Event{s.pageEvent(surface, page)}
}

func goalLoadingPage(surface *state.SurfaceConsoleRecord) control.FeishuPageView {
	return control.FeishuPageView{
		PageID:      control.FeishuCommandGoal,
		CommandID:   control.FeishuCommandGoal,
		Title:       "Goal",
		StatusText:  "正在处理…",
		Interactive: true,
	}
}

func (s *Service) goalCommandFormPage(surface *state.SurfaceConsoleRecord, sub string) control.FeishuPageView {
	title := "创建 Goal"
	submitLabel := "创建"
	commandText := "/goal new"
	if sub == "edit" {
		title = "编辑 Goal"
		submitLabel = "更新"
		commandText = "/goal edit"
	}
	defaultText := ""
	if sub == "edit" {
		if goal := s.surfaceGoalForPage(surface); goal != nil && !goal.Cleared {
			defaultText = strings.TrimSpace(goal.Objective)
			if goal.TokenBudget != nil {
				defaultText += fmt.Sprintf(" --budget %d", *goal.TokenBudget)
			}
		}
	}
	statusText := "输入目标描述，可选 `--budget <tokens>` 限制预算。"
	fieldLabel := "目标描述"
	placeholder := "例如：完成登录流程重构"
	var catalogBackend agentproto.Backend
	if s.surfaceBackend(surface) == agentproto.BackendClaude {
		// Claude keeps no structured goal to prefill, and has no token budget.
		statusText = "输入完成条件，提交后交给 Claude 原生 Goal；已有 Goal 会被替换。"
		fieldLabel = "完成条件"
		placeholder = "例如：all tests pass and lint is clean"
		catalogBackend = agentproto.BackendClaude
	}
	return control.NormalizeFeishuPageView(control.FeishuPageView{
		PageID:         control.FeishuCommandGoal,
		CommandID:      control.FeishuCommandGoal,
		CatalogBackend: catalogBackend,
		Title:          title,
		StatusText:     statusText,
		Interactive:    true,
		ThemeKey:       "primary",
		Sections: []control.CommandCatalogSection{{
			Title: "目标",
			Entries: []control.CommandCatalogEntry{{
				Form: &control.CommandCatalogForm{
					CommandID:   control.FeishuCommandGoal,
					CommandText: commandText,
					SubmitLabel: submitLabel,
					Field: control.CommandCatalogFormField{
						Name:         "command_args",
						Kind:         control.CommandCatalogFormFieldText,
						Label:        fieldLabel,
						Placeholder:  placeholder,
						DefaultValue: defaultText,
					},
				},
			}},
		}},
		RelatedButtons: []control.CommandCatalogButton{
			goalCommandButton("取消", "/goal"),
		},
	})
}

func (s *Service) goalErrorPage(surface *state.SurfaceConsoleRecord, title, text string) control.FeishuPageView {
	page := control.FeishuPageView{
		PageID:      control.FeishuCommandGoal,
		CommandID:   control.FeishuCommandGoal,
		Title:       title,
		StatusKind:  "error",
		StatusText:  strings.TrimSpace(text),
		Interactive: true,
		ThemeKey:    "primary",
	}
	buttons := []control.CommandCatalogButton{
		goalCommandButton("刷新", "/goal"),
	}
	if goal := s.surfaceGoalForPage(surface); goal != nil && !goal.Cleared {
		page.BodySections = []control.FeishuCardTextSection{{
			Label: "目标",
			Lines: []string{goal.Objective},
		}}
	} else {
		buttons = append(buttons, goalCommandButton("创建 Goal", "/goal new"))
	}
	page.RelatedButtons = buttons
	return page
}

func (s *Service) goalClearedPage(surface *state.SurfaceConsoleRecord) control.FeishuPageView {
	page := goalStatusPage(surface, nil)
	page.Title = "Goal 已清除"
	page.StatusKind = "info"
	page.StatusText = "当前会话的 Goal 已清除，进度与 usage 已清空。"
	return page
}

func (s *Service) goalSyncPendingPage(surface *state.SurfaceConsoleRecord) control.FeishuPageView {
	page := control.FeishuPageView{
		PageID:      control.FeishuCommandGoal,
		CommandID:   control.FeishuCommandGoal,
		Title:       "Goal",
		StatusKind:  "info",
		StatusText:  "操作已提交，Goal 状态正在同步。点击刷新查看最新状态。",
		Interactive: true,
		ThemeKey:    "primary",
		RelatedButtons: []control.CommandCatalogButton{
			goalCommandButton("刷新", "/goal"),
		},
	}
	if goal := s.surfaceGoalForPage(surface); goal != nil && !goal.Cleared {
		page.BodySections = []control.FeishuCardTextSection{{
			Label: "目标",
			Lines: []string{goal.Objective},
		}}
	}
	return page
}

func (s *Service) goalStalePage(surface *state.SurfaceConsoleRecord) control.FeishuPageView {
	return s.goalErrorPage(surface, "Goal 已变化", "当前 Goal 与操作时所见不一致，已取消操作。请刷新后重试。")
}

func (s *Service) captureGoalFingerprint(surface *state.SurfaceConsoleRecord, threadID, sub string) {
	if surface == nil {
		return
	}
	goal := s.surfaceGoalForPage(surface)
	fingerprint := goalFingerprint{GoalMissing: goal == nil || goal.Cleared}
	if goal != nil && !goal.Cleared {
		fingerprint.CreatedAt = goal.CreatedAt
		fingerprint.Objective = strings.TrimSpace(goal.Objective)
		if goal.TokenBudget != nil {
			value := *goal.TokenBudget
			fingerprint.TokenBudget = &value
		}
	}
	if s.pendingGoalFingerprints == nil {
		s.pendingGoalFingerprints = map[string]pendingGoalFingerprint{}
	}
	s.pendingGoalFingerprints[goalPendingFingerprintKey(surface.SurfaceSessionID, threadID, sub)] = pendingGoalFingerprint{
		Fingerprint: fingerprint,
		CapturedAt:  s.now(),
	}
}

func (s *Service) goalFingerprintAllows(surface *state.SurfaceConsoleRecord, threadID, sub string) bool {
	if surface == nil || s.pendingGoalFingerprints == nil {
		return true
	}
	key := goalPendingFingerprintKey(surface.SurfaceSessionID, threadID, sub)
	pending, ok := s.pendingGoalFingerprints[key]
	if !ok {
		return true
	}
	delete(s.pendingGoalFingerprints, key)
	if s.now().Sub(pending.CapturedAt) > goalPendingFingerprintTTL {
		return false
	}
	return goalUserFingerprintMatches(pending.Fingerprint, s.surfaceGoalForPage(surface))
}

func goalPendingFingerprintKey(surfaceID, threadID, sub string) string {
	return strings.TrimSpace(surfaceID) + "|" + strings.TrimSpace(threadID) + "|" + strings.TrimSpace(sub)
}

func goalUserFingerprintMatches(fingerprint goalFingerprint, goal *agentproto.ThreadGoalUpdate) bool {
	if fingerprint.GoalMissing {
		return goal == nil || goal.Cleared
	}
	if goal == nil || goal.Cleared {
		return false
	}
	if fingerprint.CreatedAt != 0 && goal.CreatedAt != 0 && fingerprint.CreatedAt != goal.CreatedAt {
		return false
	}
	if fingerprint.Objective != "" && fingerprint.Objective != strings.TrimSpace(goal.Objective) {
		return false
	}
	if fingerprint.TokenBudget != nil {
		if goal.TokenBudget == nil || *fingerprint.TokenBudget != *goal.TokenBudget {
			return false
		}
	}
	return true
}

func goalStatusPage(surface *state.SurfaceConsoleRecord, goal *agentproto.ThreadGoalUpdate) control.FeishuPageView {
	page := control.FeishuPageView{
		PageID:      control.FeishuCommandGoal,
		CommandID:   control.FeishuCommandGoal,
		Title:       "Goal",
		Interactive: true,
		ThemeKey:    "primary",
	}
	if goal == nil || goal.Cleared {
		page.BodySections = []control.FeishuCardTextSection{{
			Lines: []string{"当前会话没有 Goal。发送 `/goal new <目标>` 创建，例如：`/goal new 完成登录流程重构`。"},
		}}
		page.RelatedButtons = []control.CommandCatalogButton{
			goalCommandButton("创建 Goal", "/goal new"),
		}
		return page
	}
	status := strings.TrimSpace(goal.Status)
	if status == "" {
		status = "unknown"
	}
	page.StatusText = fmt.Sprintf("状态：%s", status)
	page.BodySections = []control.FeishuCardTextSection{
		{Label: "目标", Lines: []string{goal.Objective}},
	}
	if goal.TokenBudget != nil {
		page.BodySections = append(page.BodySections, control.FeishuCardTextSection{
			Label: "用量",
			Lines: []string{fmt.Sprintf("预算 %d tokens / 已用 %d tokens，耗时 %d 秒", *goal.TokenBudget, goal.TokensUsed, goal.TimeUsedSeconds)},
		})
	} else {
		page.BodySections = append(page.BodySections, control.FeishuCardTextSection{
			Label: "用量",
			Lines: []string{fmt.Sprintf("已用 %d tokens，耗时 %d 秒", goal.TokensUsed, goal.TimeUsedSeconds)},
		})
	}
	buttons := []control.CommandCatalogButton{
		goalCommandButton("刷新", "/goal"),
		goalCommandButton("编辑", "/goal edit"),
	}
	switch status {
	case "active":
		buttons = append(buttons, goalCommandButton("暂停", "/goal pause"))
	case "paused":
		buttons = append(buttons, goalCommandButton("恢复", "/goal resume"))
	case "complete":
		buttons = append(buttons, goalCommandButton("新建", "/goal new"))
	}
	buttons = append(buttons, goalCommandButton("清除", "/goal clear"))
	page.RelatedButtons = buttons
	return page
}

func (s *Service) goalClearConfirmPage(surface *state.SurfaceConsoleRecord) control.FeishuPageView {
	page := goalStatusPage(surface, s.surfaceGoalForPage(surface))
	page.Title = "清除 Goal"
	page.StatusText = "确定要清除当前会话的 Goal 吗？清除后进度与 usage 会一并清空。"
	page.RelatedButtons = []control.CommandCatalogButton{
		goalCommandButton("确认清除", "/goal clear --confirm"),
		goalCommandButton("取消", "/goal"),
	}
	return page
}

func (s *Service) surfaceGoalForPage(surface *state.SurfaceConsoleRecord) *agentproto.ThreadGoalUpdate {
	if surface == nil {
		return nil
	}
	inst := s.root.Instances[surface.AttachedInstanceID]
	if inst == nil || strings.TrimSpace(surface.SelectedThreadID) == "" {
		return nil
	}
	thread := inst.Threads[strings.TrimSpace(surface.SelectedThreadID)]
	if thread == nil {
		return nil
	}
	return agentproto.CloneThreadGoalUpdate(thread.ThreadGoal)
}

// goalCommandButton replays a `/goal ...` command when pressed. It must be a
// command-text button: the renderer drops callback-kind buttons that carry no
// explicit callback value, and stamps catalog provenance only on this kind.
func goalCommandButton(label, commandText string) control.CommandCatalogButton {
	return control.CommandCatalogButton{
		Label:       label,
		Kind:        control.CommandCatalogButtonAction,
		CommandText: commandText,
		CommandID:   control.FeishuCommandGoal,
	}
}
