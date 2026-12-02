package orchestrator

import (
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

// Claude owns goal evaluation and continuation and exposes no structured goal
// state. The surface therefore offers the same `/goal` grammar and cards as
// Codex, and maps each control onto Claude's native slash command sent through
// the normal prompt queue, keeping the entire loop under one binding.
func (s *Service) handleClaudeGoalCommand(surface *state.SurfaceConsoleRecord, action control.Action) []eventcontract.Event {
	if inst := s.root.Instances[surface.AttachedInstanceID]; inst != nil {
		if thread := inst.Threads[surface.SelectedThreadID]; thread != nil && (threadIsReview(thread) || thread.TrafficClass == agentproto.TrafficClassInternalHelper) {
			return notice(surface, "goal_thread_unsupported", "当前会话是审阅/辅助会话，不支持 Goal。")
		}
	}
	sub, rest := splitGoalCommandText(action.Text)
	switch sub {
	case "":
		return []eventcontract.Event{s.pageEvent(surface, claudeGoalHomePage("", "", ""))}
	case "status":
		return s.dispatchClaudeNativeGoal(surface, action, "/goal", "已向 Claude 查询 Goal 状态，结果会出现在会话消息中。", "")
	case "new", "edit":
		if rest == "" {
			return []eventcontract.Event{s.pageEvent(surface, s.goalCommandFormPage(surface, sub))}
		}
		if problem := claudeGoalObjectiveProblem(rest); problem != "" {
			return []eventcontract.Event{s.pageEvent(surface, claudeGoalHomePage("error", problem, ""))}
		}
		return s.dispatchClaudeNativeGoal(surface, action, "/goal "+rest, "已把目标交给 Claude。它的确认和执行结果会出现在会话消息中。", rest)
	case "clear":
		confirmed := false
		for _, part := range strings.Fields(rest) {
			if part == "--confirm" {
				confirmed = true
			}
		}
		if !confirmed {
			return []eventcontract.Event{s.pageEvent(surface, claudeGoalClearConfirmPage())}
		}
		return s.dispatchClaudeNativeGoal(surface, action, "/goal clear", "已请 Claude 清除 Goal，结果会出现在会话消息中。", "")
	case "pause", "resume":
		return []eventcontract.Event{s.pageEvent(surface, claudeGoalHomePage("error", "Claude 的 Goal 不支持暂停/恢复。需要立即中断请先 `/stop`，不再需要时用 `/goal clear` 清除。", ""))}
	default:
		return []eventcontract.Event{s.pageEvent(surface, claudeGoalHomePage("info", "`/goal` 后面的内容不是可识别的子命令，未作为目标发送。创建目标请用 `/goal new <完成条件>`，或点「创建 Goal」。", ""))}
	}
}

// claudeGoalObjectiveProblem rejects text that Claude would not treat as a
// completion condition once it follows the native `/goal`.
func claudeGoalObjectiveProblem(objective string) string {
	for _, part := range strings.Fields(objective) {
		if part == "--budget" || strings.HasPrefix(part, "--budget=") {
			return "Claude 的 Goal 不支持 `--budget`，请去掉后重试。"
		}
	}
	switch strings.ToLower(strings.TrimSpace(objective)) {
	// A bare keyword is a native control word (clear and its aliases), not a condition.
	case "clear", "stop", "off", "reset", "none", "cancel":
		return "这个词会被 Claude 当作清除 Goal 的指令，不能作为完成条件。清除请用 `/goal clear`。"
	}
	return ""
}

// claudeGoalDispatchBlocker reports why a native goal command must not be sent
// right now. A command must never become feedback for an outstanding
// permission/input request, or absorb staged attachments and cease to be a
// native slash command.
func claudeGoalDispatchBlocker(surface *state.SurfaceConsoleRecord, actorUserID string) (code, text string) {
	if surface.ActiveRequestCapture != nil || activePendingRequest(surface) != nil {
		return "goal_request_pending", "请先处理当前请求，或先 /stop，再发送 /goal。"
	}
	for _, image := range surface.StagedImages {
		if image != nil && image.State == state.ImageStaged && image.ActorUserID == actorUserID {
			return "goal_staged_inputs", "请先发送或撤回暂存的图片/文件，再发送 /goal。"
		}
	}
	for _, file := range surface.StagedFiles {
		if file != nil && file.State == state.FileStaged && file.ActorUserID == actorUserID {
			return "goal_staged_inputs", "请先发送或撤回暂存的图片/文件，再发送 /goal。"
		}
	}
	return "", ""
}

// dispatchClaudeNativeGoal queues one native slash command. A typed command
// gets the ordinary queue feedback only. A card that issued the command is
// always replaced by the control card, so its buttons survive: it carries the
// acknowledgement only when the command really entered the queue, and says
// that nothing was sent otherwise.
func (s *Service) dispatchClaudeNativeGoal(surface *state.SurfaceConsoleRecord, action control.Action, nativeText, ackText, submitted string) []eventcontract.Event {
	cardOwned := commandCardOwnsInlineResult(action)
	if code, text := claudeGoalDispatchBlocker(surface, action.ActorUserID); code != "" {
		if cardOwned {
			return []eventcontract.Event{s.pageEvent(surface, claudeGoalHomePage("error", text, ""))}
		}
		return notice(surface, code, text)
	}
	queuedBefore := len(surface.QueueItems)
	action.Kind = control.ActionTextMessage
	action.Text = nativeText
	action.Inputs = nil
	events := s.handleText(surface, action)
	if !cardOwned {
		return events
	}
	page := claudeGoalHomePage("info", ackText, submitted)
	if len(surface.QueueItems) <= queuedBefore {
		// The prompt path refused or deferred the command; its own feedback follows.
		page = claudeGoalHomePage("error", "这条 Goal 指令还没有发送给 Claude，请看随后的提示。", "")
	}
	return append([]eventcontract.Event{s.pageEvent(surface, page)}, events...)
}

// Claude goal cards name their backend so the renderer stamps their buttons and
// form with Claude catalog provenance; unstamped pages default to Codex and the
// callbacks would be rejected as stale entries.
func claudeGoalHomePage(statusKind, statusText, submitted string) control.FeishuPageView {
	page := control.FeishuPageView{
		PageID:         control.FeishuCommandGoal,
		CommandID:      control.FeishuCommandGoal,
		CatalogBackend: agentproto.BackendClaude,
		Title:          "Goal",
		StatusKind:     statusKind,
		StatusText:     statusText,
		Interactive:    true,
		ThemeKey:       "primary",
		BodySections: []control.FeishuCardTextSection{{
			Lines: []string{
				"Claude 自己评估并续跑 Goal，这里不保存目标状态。",
				"「查看状态」会向 Claude 查询，结果出现在会话消息中；有任务在执行时指令会排队，需要立即中断请先 `/stop`。",
			},
		}},
		RelatedButtons: []control.CommandCatalogButton{
			goalCommandButton("创建 Goal", "/goal new"),
			goalCommandButton("查看状态", "/goal status"),
			goalCommandButton("清除", "/goal clear"),
		},
	}
	if submitted = strings.TrimSpace(submitted); submitted != "" {
		page.BodySections = append(page.BodySections, control.FeishuCardTextSection{
			Label: "已提交的完成条件",
			Lines: []string{submitted},
		})
	}
	return page
}

func claudeGoalClearConfirmPage() control.FeishuPageView {
	return control.FeishuPageView{
		PageID:         control.FeishuCommandGoal,
		CommandID:      control.FeishuCommandGoal,
		CatalogBackend: agentproto.BackendClaude,
		Title:          "清除 Goal",
		StatusText:     "确定要让 Claude 清除当前会话的 Goal 吗？有任务在执行时清除会排队，需要立即中断请先 `/stop`。",
		Interactive:    true,
		ThemeKey:       "primary",
		RelatedButtons: []control.CommandCatalogButton{
			goalCommandButton("确认清除", "/goal clear --confirm"),
			goalCommandButton("取消", "/goal"),
		},
	}
}
