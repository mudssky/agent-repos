//go:build windows

package gitx

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

// ConfigureProcessGroup configures child process-tree termination on Windows when the command
// context is cancelled or times out.
func ConfigureProcessGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		killCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = exec.CommandContext(killCtx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
		return cmd.Process.Kill()
	}
}
