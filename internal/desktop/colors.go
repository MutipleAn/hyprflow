package desktop

import "strings"

// Catppuccin Mocha semantic border palette matching the hyprflow prototype.
const (
	ColorLavender = "b4befe" // Orchestrator radar window
	ColorGold     = "f9e2af" // Master Agent (MCP)
	ColorCyan     = "89dceb" // Local Worker RUNNING
	ColorViolet   = "cba6f7" // SSH Worker RUNNING
	ColorGreen    = "a6e3a1" // DONE
	ColorAmber    = "fab387" // GATE / WAITING_INPUT / APPROVAL NEEDED
	ColorRed      = "f38ba8" // FAILED / BLOCKED
	ColorGray     = "6c7086" // PENDING / PAUSED / QUEUED_LOCK / READ_ONLY
)

// StatusBorderColor returns the active and inactive hex colors (without #) for a task window.
func StatusBorderColor(kind, host, status string) (activeHex, inactiveHex string) {
	if kind == "master" {
		switch status {
		case "failed":
			return ColorRed, ColorGray
		default:
			return ColorGold, "7f745c"
		}
	}

	switch status {
	case "running":
		if strings.HasPrefix(host, "ssh://") {
			return ColorViolet, "6d5a87"
		}
		return ColorCyan, "4b7882"
	case "done":
		return ColorGreen, "597a57"
	case "gate_pending", "waiting_input", "need_human":
		return ColorAmber, "8f674e"
	case "failed", "blocked":
		return ColorRed, "874e5e"
	default:
		return ColorGray, "45475a"
	}
}

// FormatWindowTitle produces the canonical Kitty xdg-toplevel title for Hyprland & user readability.
func FormatWindowTitle(wfName, taskName, kind, host string) string {
	if kind == "master" {
		return "★ [MASTER · MCP] " + wfName
	}
	hostTag := "LOCAL"
	if strings.HasPrefix(host, "ssh://") {
		hostTag = "SSH: " + strings.TrimPrefix(host, "ssh://")
	}
	return "[" + wfName + "] [" + hostTag + "] " + taskName
}

// WindowClass returns the deterministic Wayland app_id / Hyprland class for windowrules.
func WindowClass(kind string) string {
	if kind == "master" {
		return "flow-master"
	}
	return "flow-agent"
}
