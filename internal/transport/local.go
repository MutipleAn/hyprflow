package transport

import (
	"io"
	"time"

	"hyprflow/internal/ptybroker"
)

type LocalTransport struct {
	broker *ptybroker.Broker
}

func NewLocalTransport(broker *ptybroker.Broker) *LocalTransport {
	return &LocalTransport{broker: broker}
}

func (l *LocalTransport) Spawn(spec SpawnSpec) error {
	_, err := l.broker.Spawn(ptybroker.SpawnConfig{
		ID:      spec.SessionID,
		Cmd:     spec.Cmd,
		Workdir: spec.Workdir,
		Env:     spec.Env,
		OnInput: spec.OnInput,
		OnExit:  spec.OnExit,
	})
	return err
}

func (l *LocalTransport) Attach(_, sessionID, clientID string, rw io.ReadWriter, rows, cols uint16) error {
	return l.broker.Attach(sessionID, clientID, rw, rows, cols)
}

func (l *LocalTransport) SendInput(_, sessionID, text string) error {
	return l.broker.SendInput(sessionID, text)
}

func (l *LocalTransport) SendLine(_, sessionID, line string) error {
	return l.broker.SendLine(sessionID, line)
}

func (l *LocalTransport) IdleDuration(_, sessionID string) (time.Duration, bool) {
	return l.broker.IdleDuration(sessionID)
}

func (l *LocalTransport) Tail(_, sessionID string, lines int) (string, error) {
	return l.broker.Tail(sessionID, lines)
}

func (l *LocalTransport) Kill(_, sessionID string) error {
	return l.broker.Kill(sessionID)
}

func (l *LocalTransport) SyncInputs(_ string, _ []string, _ string) error {
	return nil // Local filesystem is directly accessible.
}

func (l *LocalTransport) FetchOutputs(_, _, _ string) error {
	return nil
}

func (l *LocalTransport) AttachedViews() int {
	return l.broker.TotalAttachedViews()
}
