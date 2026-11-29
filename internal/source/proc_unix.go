//go:build unix

package source

import (
	"os/exec"
	"syscall"
)

// killTree makes cancelling cmd's context kill the tool and everything it
// started (yt-dlp runs ffmpeg, for example). Killing only the tool would
// leave its children running and holding the output pipes open, so a
// cancel or shutdown would wait for them to finish on their own.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
