package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var ErrNoHyprland = errors.New("HYPRLAND_INSTANCE_SIGNATURE is not set")

type WorkspaceRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type HyprClient struct {
	Address        string       `json:"address"`
	Mapped         bool         `json:"mapped"`
	Hidden         bool         `json:"hidden"`
	At             [2]int       `json:"at"`
	Size           [2]int       `json:"size"`
	Workspace      WorkspaceRef `json:"workspace"`
	Floating       bool         `json:"floating"`
	Pinned         bool         `json:"pinned"`
	Monitor        int          `json:"monitor"`
	Class          string       `json:"class"`
	Title          string       `json:"title"`
	InitialClass   string       `json:"initialClass"`
	InitialTitle   string       `json:"initialTitle"`
	PID            int          `json:"pid"`
	FocusHistoryID int          `json:"focusHistoryID"`
}

type ActiveWorkspace struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Monitor string `json:"monitor"`
}

type HyprEvent struct {
	Name string
	Data string
}

// Hyprland talks directly to Hyprland's native .socket.sock (commands) and .socket2.sock (events).
type Hyprland struct {
	CmdSock   string
	EventSock string
	Timeout   time.Duration
}

// DiscoverHyprland resolves the live Hyprland IPC sockets from environment variables.
func DiscoverHyprland() (*Hyprland, error) {
	sig := os.Getenv("HYPRLAND_INSTANCE_SIGNATURE")
	if sig == "" {
		return nil, ErrNoHyprland
	}
	var baseDir string
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		cand := filepath.Join(xdg, "hypr", sig)
		if _, err := os.Stat(filepath.Join(cand, ".socket.sock")); err == nil {
			baseDir = cand
		}
	}
	if baseDir == "" {
		baseDir = filepath.Join("/tmp", "hypr", sig)
	}
	return &Hyprland{
		CmdSock:   filepath.Join(baseDir, ".socket.sock"),
		EventSock: filepath.Join(baseDir, ".socket2.sock"),
		Timeout:   2 * time.Second,
	}, nil
}

// NewHyprland creates a Hyprland IPC client pointing at explicit socket paths (useful for tests).
func NewHyprland(cmdSock, eventSock string) *Hyprland {
	return &Hyprland{
		CmdSock:   cmdSock,
		EventSock: eventSock,
		Timeout:   2 * time.Second,
	}
}

// Request sends a raw Hyprland IPC command over .socket.sock and returns the full response.
func (h *Hyprland) Request(cmd string) ([]byte, error) {
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.DialTimeout("unix", h.CmdSock, timeout)
	if err != nil {
		return nil, fmt.Errorf("dial hyprland cmd sock (%s): %w", h.CmdSock, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if _, err := io.WriteString(conn, cmd); err != nil {
		return nil, err
	}
	return io.ReadAll(conn)
}

func (h *Hyprland) Dispatch(args string) error {
	out, err := h.Request("dispatch " + args)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed != "" && trimmed != "ok" {
		return fmt.Errorf("hyprland dispatch %q: %s", args, trimmed)
	}
	return nil
}

func (h *Hyprland) Clients() ([]HyprClient, error) {
	raw, err := h.Request("j/clients")
	if err != nil {
		return nil, err
	}
	var out []HyprClient
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("parse hyprland clients: %w", err)
	}
	return out, nil
}

func (h *Hyprland) ActiveWindow() (HyprClient, error) {
	raw, err := h.Request("j/activewindow")
	if err != nil {
		return HyprClient{}, err
	}
	var out HyprClient
	if err := json.Unmarshal(raw, &out); err != nil {
		return HyprClient{}, fmt.Errorf("parse activewindow: %w", err)
	}
	return out, nil
}

func (h *Hyprland) ActiveWorkspace() (ActiveWorkspace, error) {
	raw, err := h.Request("j/activeworkspace")
	if err != nil {
		return ActiveWorkspace{}, err
	}
	var out ActiveWorkspace
	if err := json.Unmarshal(raw, &out); err != nil {
		return ActiveWorkspace{}, fmt.Errorf("parse activeworkspace: %w", err)
	}
	return out, nil
}

func (h *Hyprland) FocusWindow(addr string) error {
	return h.Dispatch("focuswindow address:" + NormalizeAddr(addr))
}

func (h *Hyprland) CloseWindow(addr string) error {
	return h.Dispatch("closewindow address:" + NormalizeAddr(addr))
}

func (h *Hyprland) MoveToWorkspace(addr, workspace string) error {
	return h.Dispatch(fmt.Sprintf("movetoworkspace %s,address:%s", workspace, NormalizeAddr(addr)))
}

func (h *Hyprland) MoveToWorkspaceSilent(addr, workspace string) error {
	return h.Dispatch(fmt.Sprintf("movetoworkspacesilent %s,address:%s", workspace, NormalizeAddr(addr)))
}

func (h *Hyprland) ToggleSpecialWorkspace(name string) error {
	return h.Dispatch("togglespecialworkspace " + name)
}

// SetBorderColor updates Hyprland's per-window active & inactive border colors without reloading config.
func (h *Hyprland) SetBorderColor(addr, activeHex, inactiveHex string) error {
	norm := NormalizeAddr(addr)
	activeHex = strings.TrimPrefix(activeHex, "#")
	inactiveHex = strings.TrimPrefix(inactiveHex, "#")

	if activeHex != "" {
		if err := h.Dispatch(fmt.Sprintf("setprop address:%s activebordercolor rgb(%s)", norm, activeHex)); err != nil {
			return err
		}
	}
	if inactiveHex != "" {
		_ = h.Dispatch(fmt.Sprintf("setprop address:%s inactivebordercolor rgb(%s)", norm, inactiveHex))
	}
	return nil
}

// Notify displays a native Hyprland top notification banner (icon: 0=warn, 1=info, 2=hint, 3=err, 5=ok).
func (h *Hyprland) Notify(icon, durationMs int, hexColor, message string) error {
	hexColor = strings.TrimPrefix(hexColor, "#")
	if hexColor == "" {
		hexColor = ColorAmber
	}
	cmd := fmt.Sprintf("notify %d %d rgb(%s) %s", icon, durationMs, hexColor, strings.ReplaceAll(message, "\n", " "))
	_, err := h.Request(cmd)
	return err
}

// WatchEvents streams Hyprland .socket2.sock events until ctx is canceled.
func (h *Hyprland) WatchEvents(ctx context.Context, onEvent func(HyprEvent)) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := h.watchOnce(ctx, onEvent)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(1 * time.Second):
			}
		}
	}
}

func (h *Hyprland) watchOnce(ctx context.Context, onEvent func(HyprEvent)) error {
	conn, err := net.DialTimeout("unix", h.EventSock, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 16*1024), 256*1024)
	for sc.Scan() {
		line := sc.Text()
		idx := strings.Index(line, ">>")
		if idx <= 0 {
			continue
		}
		onEvent(HyprEvent{
			Name: line[:idx],
			Data: line[idx+2:],
		})
	}
	return sc.Err()
}

// ParseOpenWindow parses Hyprland's "openwindow>>ADDR,WORKSPACE,CLASS,TITLE" payload.
func ParseOpenWindow(data string) (addr, workspace, class, title string, ok bool) {
	parts := strings.SplitN(data, ",", 4)
	if len(parts) < 4 {
		return "", "", "", "", false
	}
	return NormalizeAddr(parts[0]), parts[1], parts[2], parts[3], true
}

// NormalizeAddr guarantees the canonical "0x..." hex address format used by Hyprland.
func NormalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if strings.HasPrefix(addr, "0x") || strings.HasPrefix(addr, "0X") {
		return "0x" + strings.ToLower(addr[2:])
	}
	return "0x" + strings.ToLower(addr)
}

func FormatWorkspaceID(id int) string {
	return strconv.Itoa(id)
}
