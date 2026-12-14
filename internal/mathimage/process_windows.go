//go:build windows

package mathimage

import (
	"github.com/kxn/codex-remote-feishu/internal/execlaunch"
	"os/exec"
	"strconv"
)

func prepareProcess(_ *exec.Cmd) {}
func killProcessTree(cmd *exec.Cmd) {
	// /T also terminates Chromium's utility and renderer descendants.
	_ = execlaunch.Command("taskkill.exe", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
	_ = cmd.Process.Kill()
}
