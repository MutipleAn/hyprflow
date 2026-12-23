package transport

import (
	"fmt"
	"io"
	"strings"
	"time"
)

type SpawnSpec struct {
	SessionID    string
	Host         string // "local" or "ssh://user@host"
	Cmd          []string
	Workdir      string
	Env          []string
	CallbackSock string // Local flowd callback.sock path (forwarded via -R for SSH)
	ReportFile   string // Atomic report file fallback path
	OnInput      func()
	OnExit       func(exitCode int)
}

type Transport interface {
	Spawn(spec SpawnSpec) error
	Attach(host, sessionID, clientID string, rw io.ReadWriter, rows, cols uint16) error
	SendInput(host, sessionID, text string) error
	SendLine(host, sessionID, line string) error
	IdleDuration(host, sessionID string) (time.Duration, bool)
	Tail(host, sessionID string, lines int) (string, error)
	Kill(host, sessionID string) error
	SyncInputs(host string, localPaths []string, remoteDir string) error
	FetchOutputs(host, remoteDir, localDir string) error
	AttachedViews() int
}

// Manager dispatches transport calls transparently to local or ssh backends.
type Manager struct {
	local *LocalTransport
	ssh   *SSHTransport
}

func NewManager(local *LocalTransport, ssh *SSHTransport) *Manager {
	return &Manager{local: local, ssh: ssh}
}

func (m *Manager) pick(host string) (Transport, string, error) {
	if host == "" || host == "local" {
		return m.local, "local", nil
	}
	if strings.HasPrefix(host, "ssh://") {
		return m.ssh, strings.TrimPrefix(host, "ssh://"), nil
	}
	return nil, "", fmt.Errorf("unsupported host scheme %q (expected local or ssh://<host>)", host)
}

func (m *Manager) Spawn(spec SpawnSpec) error {
	t, target, err := m.pick(spec.Host)
	if err != nil {
		return err
	}
	spec.Host = target
	return t.Spawn(spec)
}

func (m *Manager) Attach(host, sessionID, clientID string, rw io.ReadWriter, rows, cols uint16) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.Attach(target, sessionID, clientID, rw, rows, cols)
}

func (m *Manager) SendInput(host, sessionID, text string) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.SendInput(target, sessionID, text)
}

func (m *Manager) SendLine(host, sessionID, line string) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.SendLine(target, sessionID, line)
}

func (m *Manager) IdleDuration(host, sessionID string) (time.Duration, bool) {
	t, target, err := m.pick(host)
	if err != nil {
		return 0, false
	}
	return t.IdleDuration(target, sessionID)
}

func (m *Manager) Tail(host, sessionID string, lines int) (string, error) {
	t, target, err := m.pick(host)
	if err != nil {
		return "", err
	}
	return t.Tail(target, sessionID, lines)
}

func (m *Manager) Kill(host, sessionID string) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.Kill(target, sessionID)
}

func (m *Manager) SyncInputs(host string, localPaths []string, remoteDir string) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.SyncInputs(target, localPaths, remoteDir)
}

func (m *Manager) FetchOutputs(host, remoteDir, localDir string) error {
	t, target, err := m.pick(host)
	if err != nil {
		return err
	}
	return t.FetchOutputs(target, remoteDir, localDir)
}

func (m *Manager) AttachedViews() int {
	return m.local.AttachedViews() + m.ssh.AttachedViews()
}
