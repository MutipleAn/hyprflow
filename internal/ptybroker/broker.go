package ptybroker

import (
	"errors"
	"io"
	"sync"
	"time"
)

var ErrSessionNotFound = errors.New("pty session not found")

type Broker struct {
	mu       sync.RWMutex
	sessions map[string]*Session
}

func NewBroker() *Broker {
	return &Broker{
		sessions: make(map[string]*Session),
	}
}

func (b *Broker) Spawn(cfg SpawnConfig) (*Session, error) {
	sess, err := StartSession(cfg)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.sessions[cfg.ID] = sess
	b.mu.Unlock()
	return sess, nil
}

func (b *Broker) Get(id string) (*Session, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s, ok := b.sessions[id]
	return s, ok
}

func (b *Broker) Attach(id, clientID string, rw io.ReadWriter, rows, cols uint16) error {
	s, ok := b.Get(id)
	if !ok {
		return ErrSessionNotFound
	}
	return s.Attach(clientID, rw, rows, cols)
}

func (b *Broker) SendInput(id, text string) error {
	s, ok := b.Get(id)
	if !ok {
		return ErrSessionNotFound
	}
	return s.SendInput(text)
}

func (b *Broker) SendLine(id, line string) error {
	s, ok := b.Get(id)
	if !ok {
		return ErrSessionNotFound
	}
	return s.SendLine(line)
}

func (b *Broker) IdleDuration(id string) (time.Duration, bool) {
	s, ok := b.Get(id)
	if !ok {
		return 0, false
	}
	return s.IdleDuration()
}

func (b *Broker) Tail(id string, lines int) (string, error) {
	s, ok := b.Get(id)
	if !ok {
		return "", ErrSessionNotFound
	}
	return s.Tail(lines), nil
}

func (b *Broker) Kill(id string) error {
	s, ok := b.Get(id)
	if !ok {
		return ErrSessionNotFound
	}
	return s.Kill()
}

func (b *Broker) TotalAttachedViews() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	total := 0
	for _, s := range b.sessions {
		total += s.AttachedCount()
	}
	return total
}
