package ptybroker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"hyprflow/internal/protocol"
)

type SpawnConfig struct {
	ID         string
	Cmd        []string
	Workdir    string
	Env        []string
	Rows       uint16
	Cols       uint16
	OnInput    func()
	OnExit     func(exitCode int)
	OnActivity func(lastOutput time.Time)
}

type clientConn struct {
	id      string
	sendCh  chan protocol.Frame
	closeCh chan struct{}
	once    sync.Once
}

func (c *clientConn) close() {
	c.once.Do(func() { close(c.closeCh) })
}

// Session manages a headless Raw PTY process with zero terminal emulation overhead.
type Session struct {
	ID         string
	ptmx       *os.File
	cmd        *exec.Cmd
	ring       *RingBuffer
	onInput    func()
	onExit     func(int)
	onActivity func(time.Time)

	mu         sync.Mutex
	clients    map[string]*clientConn
	controller string // client ID holding Last-Focus Wins control
	lastRows   uint16
	lastCols   uint16
	lastOutput time.Time
	lastInput  time.Time
	exited     bool
	exitCode   int
	doneCh     chan struct{}
}

func StartSession(cfg SpawnConfig) (*Session, error) {
	if len(cfg.Cmd) == 0 {
		return nil, errors.New("ptybroker: empty command")
	}
	rows, cols := cfg.Rows, cfg.Cols
	if rows == 0 {
		rows = 36
	}
	if cols == 0 {
		cols = 120
	}

	cmd := exec.Command(cfg.Cmd[0], cfg.Cmd[1:]...)
	if cfg.Workdir != "" {
		cmd.Dir = cfg.Workdir
	}
	env := os.Environ()
	env = append(env, "TERM=xterm-kitty", "COLORTERM=truecolor")
	env = append(env, cfg.Env...)
	cmd.Env = env

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, fmt.Errorf("pty start %q: %w", cfg.Cmd[0], err)
	}

	now := time.Now()
	s := &Session{
		ID:         cfg.ID,
		ptmx:       ptmx,
		cmd:        cmd,
		ring:       NewRingBuffer(DefaultRingCapacity),
		onInput:    cfg.OnInput,
		onExit:     cfg.OnExit,
		onActivity: cfg.OnActivity,
		clients:    make(map[string]*clientConn),
		lastRows:   rows,
		lastCols:   cols,
		lastOutput: now,
		lastInput:  now,
		doneCh:     make(chan struct{}),
	}

	go s.readLoop()
	go s.waitLoop()
	return s, nil
}

func (s *Session) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			_, _ = s.ring.Write(chunk)

			now := time.Now()
			s.mu.Lock()
			s.lastOutput = now
			targets := make([]*clientConn, 0, len(s.clients))
			for _, c := range s.clients {
				targets = append(targets, c)
			}
			s.mu.Unlock()

			if s.onActivity != nil {
				s.onActivity(now)
			}

			frame := protocol.Frame{Type: protocol.FrameStdout, Payload: chunk}
			for _, c := range targets {
				select {
				case c.sendCh <- frame:
				default:
					// Slow client dropped to avoid backpressure stalling the PTY hot path.
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) waitLoop() {
	err := s.cmd.Wait()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}

	s.mu.Lock()
	s.exited = true
	s.exitCode = code
	targets := make([]*clientConn, 0, len(s.clients))
	for _, c := range s.clients {
		targets = append(targets, c)
	}
	s.mu.Unlock()

	_ = s.ptmx.Close()
	exitFrame := protocol.Frame{Type: protocol.FrameExit, Payload: protocol.EncodeExit(code)}
	for _, c := range targets {
		select {
		case c.sendCh <- exitFrame:
		default:
		}
		c.close()
	}
	close(s.doneCh)

	if s.onExit != nil {
		s.onExit(code)
	}
}

// Attach bridges a bidirectional binary frame stream directly to this Raw PTY.
func (s *Session) Attach(clientID string, rw io.ReadWriter, initRows, initCols uint16) error {
	c := &clientConn{
		id:      clientID,
		sendCh:  make(chan protocol.Frame, 256),
		closeCh: make(chan struct{}),
	}

	replay := s.ring.Bytes()

	s.mu.Lock()
	exited := s.exited
	exitCode := s.exitCode
	prevController := s.controller
	s.clients[clientID] = c
	s.controller = clientID // Last-Focus Wins: newest attach takes active control
	prevClient := s.clients[prevController]
	s.mu.Unlock()

	if prevClient != nil && prevController != clientID {
		select {
		case prevClient.sendCh <- protocol.Frame{Type: protocol.FrameRole, Payload: []byte("READ_ONLY")}:
		default:
		}
	}

	// Send initial replay + CONTROL role
	if len(replay) > 0 {
		if err := protocol.WriteFrame(rw, protocol.FrameReplay, replay); err != nil {
			s.detach(clientID)
			return err
		}
	}
	if err := protocol.WriteFrame(rw, protocol.FrameRole, []byte("CONTROL")); err != nil {
		s.detach(clientID)
		return err
	}
	if exited {
		_ = protocol.WriteFrame(rw, protocol.FrameExit, protocol.EncodeExit(exitCode))
		s.detach(clientID)
		return nil
	}

	// Apply initial size and bounce SIGWINCH so TUI apps redraw cleanly on attach.
	if initRows > 0 && initCols > 0 {
		s.applyResizeBounce(initRows, initCols)
	}

	errCh := make(chan error, 2)

	// Writer goroutine (PTY -> Kitty)
	go func() {
		for {
			select {
			case f := <-c.sendCh:
				if err := protocol.WriteFrame(rw, f.Type, f.Payload); err != nil {
					errCh <- err
					return
				}
			case <-c.closeCh:
				errCh <- nil
				return
			}
		}
	}()

	// Reader goroutine (Kitty -> PTY)
	go func() {
		for {
			f, err := protocol.ReadFrame(rw)
			if err != nil {
				errCh <- err
				return
			}
			switch f.Type {
			case protocol.FrameStdin:
				if s.promoteOrCheckControl(clientID, f.Payload) {
					s.mu.Lock()
					s.lastInput = time.Now()
					s.mu.Unlock()
					if _, werr := s.ptmx.Write(f.Payload); werr != nil {
						errCh <- werr
						return
					}
					if s.onInput != nil {
						s.onInput()
					}
				}
			case protocol.FrameResize:
				rows, cols, derr := protocol.DecodeResize(f.Payload)
				if derr == nil && rows > 0 && cols > 0 {
					s.mu.Lock()
					isCtrl := s.controller == clientID
					s.mu.Unlock()
					if isCtrl {
						s.applyResize(rows, cols)
					}
				}
			}
		}
	}()

	err := <-errCh
	c.close()
	s.detach(clientID)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (s *Session) promoteOrCheckControl(clientID string, payload []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.controller == clientID {
		return true
	}
	// Pressing Enter in a READ_ONLY mirror seamlessly reclaims active control.
	for _, b := range payload {
		if b == '\r' || b == '\n' {
			if prev, ok := s.clients[s.controller]; ok {
				select {
				case prev.sendCh <- protocol.Frame{Type: protocol.FrameRole, Payload: []byte("READ_ONLY")}:
				default:
				}
			}
			s.controller = clientID
			if cur, ok := s.clients[clientID]; ok {
				select {
				case cur.sendCh <- protocol.Frame{Type: protocol.FrameRole, Payload: []byte("CONTROL")}:
				default:
				}
			}
			return true
		}
	}
	return false
}

func (s *Session) detach(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, clientID)
	if s.controller == clientID {
		s.controller = ""
		for id, c := range s.clients {
			s.controller = id
			select {
			case c.sendCh <- protocol.Frame{Type: protocol.FrameRole, Payload: []byte("CONTROL")}:
			default:
			}
			break
		}
	}
}

func (s *Session) applyResize(rows, cols uint16) {
	s.mu.Lock()
	s.lastRows, s.lastCols = rows, cols
	s.mu.Unlock()
	_ = pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols})
}

func (s *Session) applyResizeBounce(rows, cols uint16) {
	// Temporarily nudge cols by 1 then restore so TUI programs always receive a real SIGWINCH redraw.
	if cols > 20 {
		_ = pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols - 1})
	}
	s.applyResize(rows, cols)
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGWINCH)
	}
}

func (s *Session) SendInput(text string) error {
	s.mu.Lock()
	exited := s.exited
	if !exited {
		s.lastInput = time.Now()
	}
	s.mu.Unlock()
	if exited {
		return errors.New("ptybroker: session already exited")
	}
	_, err := s.ptmx.Write([]byte(text))
	return err
}

// SendLine writes a single-line prompt followed by a short pause and CR so both
// standard shells and raw-mode TUI CLIs (agy/claude/qoder) reliably submit it.
func (s *Session) SendLine(line string) error {
	clean := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(line))
	if clean == "" {
		return nil
	}
	s.mu.Lock()
	exited := s.exited
	if !exited {
		s.lastInput = time.Now()
	}
	s.mu.Unlock()
	if exited {
		return errors.New("ptybroker: session already exited")
	}
	if _, err := s.ptmx.Write([]byte(clean)); err != nil {
		return err
	}
	select {
	case <-s.doneCh:
		return errors.New("ptybroker: session exited during submit")
	case <-time.After(120 * time.Millisecond):
	}
	s.mu.Lock()
	exited = s.exited
	if !exited {
		s.lastInput = time.Now()
	}
	s.mu.Unlock()
	if exited {
		return errors.New("ptybroker: session already exited")
	}
	_, err := s.ptmx.Write([]byte("\r"))
	return err
}

func (s *Session) Tail(lines int) string {
	return s.ring.TailCleanLines(lines)
}

func (s *Session) AttachedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

func (s *Session) LastOutputTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOutput
}

func (s *Session) IdleDuration() (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return 0, false
	}
	last := s.lastOutput
	if s.lastInput.After(last) {
		last = s.lastInput
	}
	return time.Since(last), true
}

func (s *Session) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.exited
}

func (s *Session) Kill() error {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.doneCh:
			return nil
		case <-time.After(2 * time.Second):
			return s.cmd.Process.Kill()
		}
	}
	return nil
}
