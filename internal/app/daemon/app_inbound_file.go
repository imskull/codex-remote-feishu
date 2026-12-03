package daemon

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
	"github.com/kxn/codex-remote-feishu/internal/pathcompare"
)

const (
	inboundWorkspaceFileInboxDir = "inbox"
	inboundWorkspaceFileSource   = "feishu-files"
)

func (a *App) applyIngressActionLocked(action control.Action) []eventcontract.Event {
	switch action.Kind {
	case control.ActionFileMessage:
		return a.applyIngressFileActionLocked(action)
	case control.ActionTextMessage:
		prepared, err := a.prepareInboundTextFilesActionLocked(action)
		if err != nil {
			log.Printf("prepare inbound text files failed: surface=%s message=%s err=%v", action.SurfaceSessionID, action.MessageID, err)
			a.ensureSurfaceRouteForNotice(action)
			return []eventcontract.Event{{
				Kind:             eventcontract.KindNotice,
				GatewayID:        action.GatewayID,
				SurfaceSessionID: action.SurfaceSessionID,
				Notice: &control.Notice{
					Code:     "inbound_file_prepare_failed",
					Title:    "文件暂存失败",
					Text:     "文件已经收到，但暂存到当前工作区时失败了，请稍后重试。",
					ThemeKey: "error",
				},
			}}
		}
		return a.service.ApplySurfaceAction(prepared)
	default:
		return a.service.ApplySurfaceAction(action)
	}
}

func (a *App) applyIngressFileActionLocked(action control.Action) []eventcontract.Event {
	prepared, _, err := a.prepareInboundFileActionLocked(action)
	if err != nil {
		log.Printf("prepare inbound file failed: surface=%s message=%s file=%s err=%v", action.SurfaceSessionID, action.MessageID, action.FileName, err)
		a.ensureSurfaceRouteForNotice(action)
		return []eventcontract.Event{{
			Kind:             eventcontract.KindNotice,
			GatewayID:        action.GatewayID,
			SurfaceSessionID: action.SurfaceSessionID,
			Notice: &control.Notice{
				Code:     "inbound_file_prepare_failed",
				Title:    "文件暂存失败",
				Text:     "文件已经收到，但暂存到当前工作区时失败了，请稍后重试。",
				ThemeKey: "error",
			},
		}}
	}

	events := a.service.ApplySurfaceAction(prepared)
	if path := strings.TrimSpace(prepared.LocalPath); path != "" && !a.inboundFileRetainedLocked(prepared.SurfaceSessionID, prepared.MessageID, path) {
		if err := removeInboundWorkspaceFile(path); err != nil {
			a.debugf("cleanup unretained inbound file failed: surface=%s message=%s path=%s err=%v", prepared.SurfaceSessionID, prepared.MessageID, path, err)
		}
	}
	return events
}

// prepareInboundFileActionLocked moves a downloaded file into the attached
// workspace. created reports whether that put a file at a workspace path where
// none existed before; it stays false when an earlier message already had a
// file there (the same message quoted again) or when nothing was moved.
func (a *App) prepareInboundFileActionLocked(action control.Action) (prepared control.Action, created bool, err error) {
	path := strings.TrimSpace(action.LocalPath)
	if action.Kind != control.ActionFileMessage || path == "" {
		return action, false, nil
	}
	surface := a.service.Surface(action.SurfaceSessionID)
	if surface == nil {
		return action, false, nil
	}
	inst := a.service.Instance(strings.TrimSpace(surface.AttachedInstanceID))
	if inst == nil {
		return action, false, nil
	}
	workspaceRoot := state.NormalizeWorkspaceKey(inst.WorkspaceRoot)
	if workspaceRoot == "" {
		return action, false, fmt.Errorf("attached instance %s missing workspace root", strings.TrimSpace(inst.InstanceID))
	}
	finalPath, created, err := materializeInboundWorkspaceFile(workspaceRoot, action.MessageID, action.FileName, path)
	if err != nil {
		_ = removeInboundWorkspaceFile(path)
		return action, false, err
	}
	if err := ensureWorkspaceContextGitExclude(workspaceRoot); err != nil {
		_ = removeInboundWorkspaceFile(finalPath)
		return action, false, err
	}
	action.LocalPath = finalPath
	if strings.TrimSpace(action.FileName) == "" {
		action.FileName = filepath.Base(finalPath)
	}
	return action, created, nil
}

func (a *App) prepareInboundTextFilesActionLocked(action control.Action) (control.Action, error) {
	if action.Kind != control.ActionTextMessage || len(action.Files) == 0 {
		return action, nil
	}
	preparedFiles := make([]control.ActionFileAttachment, 0, len(action.Files))
	// Workspace files this message created; only these may be removed again if
	// a later attachment fails.
	var createdFiles []control.ActionFileAttachment
	for index, file := range action.Files {
		path := strings.TrimSpace(file.LocalPath)
		if path == "" {
			continue
		}
		sourceMessageID := strings.TrimSpace(file.SourceMessageID)
		if sourceMessageID == "" {
			sourceMessageID = action.MessageID
		}
		prepared, created, err := a.prepareInboundFileActionLocked(control.Action{
			Kind:             control.ActionFileMessage,
			GatewayID:        action.GatewayID,
			SurfaceSessionID: action.SurfaceSessionID,
			ChatID:           action.ChatID,
			ActorUserID:      action.ActorUserID,
			MessageID:        sourceMessageID,
			LocalPath:        path,
			FileName:         file.FileName,
			Inbound:          action.Inbound,
		})
		if err != nil {
			a.discardInboundTextFiles(action.SurfaceSessionID, createdFiles)
			a.discardInboundTextFiles(action.SurfaceSessionID, action.Files[index+1:])
			return action, err
		}
		if strings.TrimSpace(prepared.LocalPath) == "" {
			continue
		}
		attachment := control.ActionFileAttachment{
			SourceMessageID: sourceMessageID,
			LocalPath:       prepared.LocalPath,
			FileName:        prepared.FileName,
		}
		preparedFiles = append(preparedFiles, attachment)
		if created {
			createdFiles = append(createdFiles, attachment)
		}
	}
	if prompt := inboundFileAttachmentPrompt(preparedFiles); prompt != "" {
		fileInput := agentproto.Input{Type: agentproto.InputText, Text: prompt}
		action.Inputs = append([]agentproto.Input{fileInput}, action.Inputs...)
	}
	return action, nil
}

// discardInboundTextFiles removes attachments of a text message whose staging
// failed part-way. The message is rejected as a whole, so the workspace files
// it created and the downloads still waiting in the staging dir would otherwise
// be left behind. Callers must not pass a workspace file that existed before
// this message: text attachments are not tracked on the surface, so an earlier
// queued message quoting the same file may still point at it.
func (a *App) discardInboundTextFiles(surfaceID string, files []control.ActionFileAttachment) {
	for _, file := range files {
		path := strings.TrimSpace(file.LocalPath)
		if path == "" {
			continue
		}
		if err := removeInboundWorkspaceFile(path); err != nil {
			a.debugf("cleanup abandoned inbound text file failed: surface=%s message=%s path=%s err=%v", surfaceID, file.SourceMessageID, path, err)
		}
	}
}

func inboundFileAttachmentPrompt(files []control.ActionFileAttachment) string {
	if len(files) == 0 {
		return ""
	}
	lines := []string{"附带参考文件（内容未直接注入上下文，可按需读取以下本地路径）："}
	for _, file := range files {
		path := strings.TrimSpace(file.LocalPath)
		if path == "" {
			continue
		}
		name := strings.TrimSpace(file.FileName)
		if name == "" {
			name = filepath.Base(path)
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", name, path))
	}
	if len(lines) == 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}

func (a *App) inboundFileRetainedLocked(surfaceID, sourceMessageID, path string) bool {
	surface := a.service.Surface(surfaceID)
	if surface == nil {
		return false
	}
	for _, file := range surface.StagedFiles {
		if file == nil {
			continue
		}
		if strings.TrimSpace(file.SourceMessageID) == strings.TrimSpace(sourceMessageID) || sameCleanPath(file.LocalPath, path) {
			switch file.State {
			case state.FileStaged, state.FileBound:
				return true
			}
		}
	}
	return false
}

// materializeInboundWorkspaceFile moves srcPath to its workspace inbox path and
// returns that path. created reports whether no file existed there before.
func materializeInboundWorkspaceFile(workspaceRoot, messageID, fileName, srcPath string) (targetPath string, created bool, err error) {
	workspaceRoot = state.NormalizeWorkspaceKey(workspaceRoot)
	srcPath = strings.TrimSpace(srcPath)
	if workspaceRoot == "" || srcPath == "" {
		return "", false, fmt.Errorf("invalid inbound file materialization input")
	}
	messageSegment := sanitizeInboundWorkspacePathSegment(messageID)
	if messageSegment == "" {
		messageSegment = "unknown-message"
	}
	fileSegment := sanitizeInboundWorkspaceFileName(fileName)
	targetDir := filepath.Join(workspaceRoot, workspaceSurfaceContextDir, inboundWorkspaceFileInboxDir, inboundWorkspaceFileSource, messageSegment)
	targetPath = filepath.Join(targetDir, fileSegment)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", false, err
	}
	if sameCleanPath(srcPath, targetPath) {
		return targetPath, false, nil
	}
	_, statErr := os.Lstat(targetPath)
	created = os.IsNotExist(statErr)
	if err := moveFileWithFallback(srcPath, targetPath); err != nil {
		return "", false, err
	}
	return targetPath, created, nil
}

func sanitizeInboundWorkspacePathSegment(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.NewReplacer("\n", "-", "\r", "-", "\\", "-", "/", "-", ":", "-", "\t", "-").Replace(value)
	value = strings.Trim(value, ". ")
	if value == "" {
		return ""
	}
	return value
}

func sanitizeInboundWorkspaceFileName(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.TrimSpace(name)))
	if name == "" || name == "." || name == ".." {
		return "attachment.bin"
	}
	// Besides separators and control whitespace, replace what Windows rejects in
	// a file name, so a name that is legal for the sender still materializes.
	name = strings.NewReplacer(
		"\n", "-", "\r", "-", "\t", "-",
		"\\", "-", "/", "-",
		":", "-", "*", "-", "?", "-", "\"", "-", "<", "-", ">", "-", "|", "-",
	).Replace(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "attachment.bin"
	}
	if isWindowsReservedDeviceName(name) {
		return "_" + name
	}
	return name
}

// isWindowsReservedDeviceName reports whether Windows would resolve name to a
// device (NUL, CON, COM1, ...) instead of a file. Writing an inbound file to
// such a path "succeeds" while discarding its content.
func isWindowsReservedDeviceName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	return false
}

func moveFileWithFallback(srcPath, dstPath string) error {
	if err := os.Rename(srcPath, dstPath); err == nil {
		return nil
	}
	return copyFileThenRemoveSource(srcPath, dstPath)
}

// copyFileThenRemoveSource is the cross-volume fallback for os.Rename. Both
// handles must be closed before the source is removed: Windows refuses to
// delete a file that is still open.
func copyFileThenRemoveSource(srcPath, dstPath string) error {
	if err := copyFileContents(srcPath, dstPath); err != nil {
		return err
	}
	// The destination now holds the file. A source that cannot be removed is a
	// staging leak, not a reason to throw the delivered copy away.
	if err := os.Remove(srcPath); err != nil {
		log.Printf("remove staged inbound file after copy failed: path=%s err=%v", srcPath, err)
	}
	return nil
}

// copyFileContents copies srcPath to dstPath. On failure it removes the
// destination only if this call opened it, so a failure before that point
// leaves any file already at dstPath untouched.
func copyFileContents(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}

func removeInboundWorkspaceFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(path)
	for i := 0; i < 4; i++ {
		if parent == "" || parent == "." || parent == string(filepath.Separator) {
			break
		}
		if err := os.Remove(parent); err != nil {
			break
		}
		parent = filepath.Dir(parent)
	}
	return nil
}

func sameCleanPath(left, right string) bool {
	return pathcompare.SameCleanPlatformPath(left, right)
}
