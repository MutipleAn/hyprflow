package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hyprflow/internal/ipc"
)

// ConnectionMeta records an active SSH takeover tunnel for header pills & CLI discovery.
type ConnectionMeta struct {
	Host       string `json:"host"`
	LocalSock  string `json:"local_sock"`
	RemoteSock string `json:"remote_sock"`
	PID        int    `json:"pid"`
	LatencyMS  int64  `json:"latency_ms"`
	Connected  bool   `json:"connected"`
	UpdatedAt  int64  `json:"updated_at"`
}

func ConnectionsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "flow", "connections")
}

func SafeHostFilename(host string) string {
	return strings.NewReplacer("@", "_", ":", "_", "/", "_", " ", "_").Replace(host)
}

func DefaultTunnelSock(host string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "flow", SafeHostFilename(host)+".sock")
}

func ConnectionMetaPath(host string) string {
	return filepath.Join(ConnectionsDir(), SafeHostFilename(host)+".json")
}

func SaveConnectionMeta(meta ConnectionMeta) error {
	dir := ConnectionsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	meta.UpdatedAt = time.Now().Unix()
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp := ConnectionMetaPath(meta.Host) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ConnectionMetaPath(meta.Host))
}

func RemoveConnectionMeta(host string) {
	_ = os.Remove(ConnectionMetaPath(host))
}

func ListConnections() ([]ConnectionMeta, error) {
	entries, err := os.ReadDir(ConnectionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []ConnectionMeta
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(ConnectionsDir(), e.Name()))
		if rerr != nil {
			continue
		}
		var m ConnectionMeta
		if json.Unmarshal(raw, &m) == nil {
			// Probe live latency to verify tunnel health
			if rtt, perr := MeasureSockLatency(m.LocalSock); perr == nil {
				m.Connected = true
				m.LatencyMS = rtt
			} else {
				m.Connected = false
			}
			out = append(out, m)
		}
	}
	return out, nil
}

var (
	latencyClientsMu sync.Mutex
	latencyClients   = map[string]*ipc.Client{}
)

func getLatencyClient(sockPath string) *ipc.Client {
	latencyClientsMu.Lock()
	defer latencyClientsMu.Unlock()
	if c, ok := latencyClients[sockPath]; ok {
		return c
	}
	c := ipc.NewClient(sockPath)
	latencyClients[sockPath] = c
	return c
}

func dropLatencyClient(sockPath string) {
	latencyClientsMu.Lock()
	c, ok := latencyClients[sockPath]
	if ok {
		delete(latencyClients, sockPath)
	}
	latencyClientsMu.Unlock()
	if ok {
		_ = c.Close()
	}
}

// PingInfo holds the response from flowd's system.ping along with measured RTT.
type PingInfo struct {
	Host           string `json:"host"`
	DefaultWorkdir string `json:"default_workdir,omitempty"`
	LatencyMS      int64  `json:"latency_ms"`
}

// PingSockWithClient pings flowd using the caller's persistent RPC client and returns host info + RTT.
func PingSockWithClient(client *ipc.Client) (PingInfo, error) {
	start := time.Now()
	var resp struct {
		Host           string `json:"host"`
		DefaultWorkdir string `json:"default_workdir"`
	}
	if err := client.Call("system.ping", nil, &resp); err != nil {
		return PingInfo{}, err
	}
	ms := time.Since(start).Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return PingInfo{
		Host:           resp.Host,
		DefaultWorkdir: resp.DefaultWorkdir,
		LatencyMS:      ms,
	}, nil
}

// MeasureSockLatency pings flowd over control.sock (local or SSH -L) reusing a persistent RPC client.
func MeasureSockLatency(sockPath string) (int64, error) {
	return MeasureSockLatencyWithClient(getLatencyClient(sockPath))
}

// MeasureSockLatencyWithClient pings flowd using the caller's persistent RPC client to avoid extra SSH handshakes.
func MeasureSockLatencyWithClient(client *ipc.Client) (int64, error) {
	info, err := PingSockWithClient(client)
	if err != nil {
		return 0, err
	}
	return info.LatencyMS, nil
}

// ResolveRemoteSock expands a leading "~/" on the remote SSH host into an absolute path.
func ResolveRemoteSock(host, remoteSock string) (string, error) {
	if !strings.HasPrefix(remoteSock, "~/") {
		return remoteSock, nil
	}
	out, err := exec.Command("ssh", "-o", "BatchMode=yes", host, "printf %s \"$HOME\"").Output()
	if err != nil {
		return "", fmt.Errorf("resolve remote $HOME on %s: %w", host, err)
	}
	home := strings.TrimSpace(string(out))
	if home == "" {
		return "", fmt.Errorf("remote $HOME on %s is empty", host)
	}
	return home + strings.TrimPrefix(remoteSock, "~"), nil
}

type TunnelConfig struct {
	Host       string
	RemoteSock string
	LocalSock  string
	Reconnect  bool
	OnReady    func(meta ConnectionMeta)
}

// RunTakeoverTunnel maintains a single OpenSSH Unix Socket forwarding tunnel (-L) for cross-device takeover.
func RunTakeoverTunnel(ctx context.Context, cfg TunnelConfig) error {
	if cfg.LocalSock == "" {
		cfg.LocalSock = DefaultTunnelSock(cfg.Host)
	}
	if cfg.RemoteSock == "" {
		cfg.RemoteSock = "~/.local/run/flowd/control.sock"
	}
	resolvedRemote, err := ResolveRemoteSock(cfg.Host, cfg.RemoteSock)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(cfg.LocalSock), 0o700); err != nil {
		return err
	}
	defer func() {
		dropLatencyClient(cfg.LocalSock)
		RemoveConnectionMeta(cfg.Host)
		_ = os.Remove(cfg.LocalSock)
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		dropLatencyClient(cfg.LocalSock)
		_ = os.Remove(cfg.LocalSock)

		cmd := exec.CommandContext(ctx, "ssh", "-N",
			"-o", "ExitOnForwardFailure=yes",
			"-o", "ServerAliveInterval=15",
			"-o", "ServerAliveCountMax=3",
			"-L", fmt.Sprintf("%s:%s", cfg.LocalSock, resolvedRemote),
			cfg.Host,
		)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			if !cfg.Reconnect {
				return fmt.Errorf("start ssh tunnel: %w", err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				continue
			}
		}

		// Wait briefly for socket creation and measure initial RTT
		ready := false
		for i := 0; i < 30; i++ {
			if ctx.Err() != nil {
				_ = cmd.Process.Kill()
				return ctx.Err()
			}
			if rtt, perr := MeasureSockLatency(cfg.LocalSock); perr == nil {
				meta := ConnectionMeta{
					Host:       cfg.Host,
					LocalSock:  cfg.LocalSock,
					RemoteSock: resolvedRemote,
					PID:        cmd.Process.Pid,
					LatencyMS:  rtt,
					Connected:  true,
				}
				_ = SaveConnectionMeta(meta)
				if cfg.OnReady != nil {
					cfg.OnReady(meta)
				}
				ready = true
				break
			}
			time.Sleep(150 * time.Millisecond)
		}

		// Periodic RTT probe while tunnel stays up
		probeDone := make(chan struct{})
		if ready {
			go func(pid int) {
				ticker := time.NewTicker(10 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-probeDone:
						return
					case <-ctx.Done():
						return
					case <-ticker.C:
						rtt, perr := MeasureSockLatency(cfg.LocalSock)
						_ = SaveConnectionMeta(ConnectionMeta{
							Host:       cfg.Host,
							LocalSock:  cfg.LocalSock,
							RemoteSock: resolvedRemote,
							PID:        pid,
							LatencyMS:  rtt,
							Connected:  perr == nil,
						})
					}
				}
			}(cmd.Process.Pid)
		}

		waitErr := cmd.Wait()
		close(probeDone)

		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !cfg.Reconnect {
			return waitErr
		}
		fmt.Fprintf(os.Stderr, "[flow connect] tunnel to %s dropped (%v); reconnecting in 2s...\n", cfg.Host, waitErr)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
