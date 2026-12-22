package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// KittyController spawns isolated Kitty windows with per-window socket remote control.
type KittyController interface {
	Spawn(spec KittySpawnSpec) (pid int, err error)
	SetWindowTitle(kittySock, title string) error
}

type KittySpawnSpec struct {
	KittyBin    string
	FlowBin     string
	ControlSock string
	KittySock   string
	Class       string
	Title       string
	TaskID      string
	MasterWfID  string
	Adapter     string
}

type ExecKitty struct {
	KittyBin string
}

func NewExecKitty(kittyBin string) *ExecKitty {
	if kittyBin == "" {
		kittyBin = "kitty"
	}
	return &ExecKitty{KittyBin: kittyBin}
}

func KittySockPath(runtimeDir, taskID string) string {
	return filepath.Join(runtimeDir, fmt.Sprintf("kitty-%s.sock", taskID))
}

// Spawn launches a native Kitty window attached directly to flowd's Raw PTY stream (zero tmux).
func (k *ExecKitty) Spawn(spec KittySpawnSpec) (int, error) {
	bin := spec.KittyBin
	if bin == "" {
		bin = k.KittyBin
	}
	if spec.KittySock != "" {
		_ = os.MkdirAll(filepath.Dir(spec.KittySock), 0o700)
		_ = os.Remove(spec.KittySock)
	}

	args := []string{
		"--class", spec.Class,
		"--title", spec.Title,
		"-o", "allow_remote_control=socket-only",
		"-o", "confirm_os_window_close=0",
	}
	if spec.KittySock != "" {
		args = append(args, "--listen-on", "unix:"+spec.KittySock)
	}

	// Execute `flow attach` directly inside Kitty
	args = append(args, "-e", spec.FlowBin, "attach", "--sock", spec.ControlSock)
	if spec.MasterWfID != "" {
		args = append(args, "--master", spec.MasterWfID)
		if spec.Adapter != "" {
			args = append(args, "--adapter", spec.Adapter)
		}
	} else {
		args = append(args, spec.TaskID)
	}

	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(),
		"FLOW_SOCK="+spec.ControlSock,
		"FLOW_WINDOW_TASK_ID="+spec.TaskID,
		"FLOW_ATTACH_HOLD=1",
	)
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("spawn kitty (%s): %w", bin, err)
	}
	pid := cmd.Process.Pid
	// Reap child in background so detached Kitty windows never become zombies.
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

// SetWindowTitle hot-updates the running Kitty OS window and tab title without touching the PTY.
func (k *ExecKitty) SetWindowTitle(kittySock, title string) error {
	if kittySock == "" {
		return nil
	}
	if _, err := os.Stat(kittySock); err != nil {
		return err
	}
	// Update OS window title via Kitty remote control socket
	cmd := exec.Command(k.KittyBin, "@", "--to", "unix:"+kittySock, "set-window-title", title)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("kitty set-window-title: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	// Also sync tab title so single-tab Kitty updates xdg-toplevel consistently
	_ = exec.Command(k.KittyBin, "@", "--to", "unix:"+kittySock, "set-tab-title", title).Run()
	return nil
}
