package orchestrator

import (
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/frontstagecontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func (s *Service) restorePendingRequestDispatch(surface *state.SurfaceConsoleRecord, commandID, noticeCode string) []eventcontract.Event {
	if surface == nil || strings.TrimSpace(commandID) == "" {
		return nil
	}
	surface, request := s.findPendingRequestByCommandID(commandID)
	if request == nil || surface == nil {
		return nil
	}
	if normalizeRequestType(request.RequestType) == "tool_callback" {
		markRequestAwaitingBackendConsume(request)
		bumpRequestCardRevision(request)
		noticeText := "自动上报 unsupported 结果失败，当前 turn 可能仍在等待 callback。可使用 `/stop` 结束本轮，或等待本地 Codex 恢复后重试。"
		return []eventcontract.Event{
			s.requestPromptInlinePhaseEvent(surface, request, "", frontstagecontract.PhaseWaitingDispatch, noticeText),
			{
				Kind:             eventcontract.KindNotice,
				SurfaceSessionID: surface.SurfaceSessionID,
				SourceMessageID:  strings.TrimSpace(request.SourceMessageID),
				Notice: &control.Notice{
					Code: noticeCode,
					Text: noticeText,
				},
			},
		}
	}
	markRequestVisibleEditing(request)
	bumpRequestCardRevision(request)
	noticeText := "请求提交失败，请在最新卡片上重试。"
	if noticeCode == "command_rejected" {
		noticeText = "本地 Codex 拒绝了这次请求提交，请在最新卡片上重试。"
	}
	if !requestPromptRenderable(request.RequestType) {
		return notice(surface, noticeCode, noticeText)
	}
	return s.requestPromptRefreshWithNotice(surface, request, noticeCode, noticeText)
}
