package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type SSHTransport struct {
	controlDir  string
	mu          sync.Mutex
	deployed    map[string]string // host -> deployed sha256
	activeViews atomic.Int64
}

func NewSSHTransport(controlDir string) *SSHTransport {
	_ = os.MkdirAll(controlDir, 0o700)
	return &SSHTransport{
		controlDir: controlDir,
		deployed:   make(map[string]string),
	}
}

func (s *SSHTransport) baseArgs(host string) []string {
	ctrlPath := filepath.Join(s.controlDir, "cm-%r@%h:%p")
	return []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPersist=10m",
		"-o", "ControlPath=" + ctrlPath,
		"-o", "BatchMode=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		host,
	}
}

// ensureShim deploys the static flow-shim binary over SSH if absent or outdated.
func (s *SSHTransport) ensureShim(host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.deployed[host]; ok {
		return nil
	}

	// Detect remote arch
	archCmd := exec.Command("ssh", append(s.baseArgs(host), "uname -m")...)
	out, err := archCmd.Output()
	if err != nil {
		return fmt.Errorf("ssh detect arch on %s: %w", host, err)
	}
	rawArch := strings.TrimSpace(string(out))
	goArch := "amd64"
	if rawArch == "aarch64" || rawArch == "arm64" {
		goArch = "arm64"
	}

	shimBytes, err := lookupShimBinary(goArch)
	if err != nil {
		return fmt.Errorf("flow-shim binary for linux/%s not found (run `make build` first): %w", goArch, err)
	}

	sum := sha256.Sum256(shimBytes)
	wantHash := hex.EncodeToString(sum[:])

	// Check existing remote hash
	checkCmd := exec.Command("ssh", append(s.baseArgs(host), "sha256sum ~/.cache/flow/flow-shim 2>/dev/null | awk '{print $1}'")...)
	if curHash, err := checkCmd.Output(); err == nil && strings.TrimSpace(string(curHash)) == wantHash {
		s.deployed[host] = wantHash
		return nil
	}

	// Stream binary directly over SSH stdin (works on fully offline intranet hosts)
	pushCmd := exec.Command("ssh", append(s.baseArgs(host), "mkdir -p ~/.cache/flow && cat > ~/.cache/flow/flow-shim.tmp && chmod +x ~/.cache/flow/flow-shim.tmp && mv ~/.cache/flow/flow-shim.tmp ~/.cache/flow/flow-shim")...)
	pushCmd.Stdin = bytes.NewReader(shimBytes)
	if out, err := pushCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("deploy flow-shim to %s: %w (%s)", host, err, strings.TrimSpace(string(out)))
	}

	s.deployed[host] = wantHash
	return nil
}

type shimSpawnPayload struct {
	SessionID string   `json:"session_id"`
	Cmd       []string `json:"cmd"`
	Workdir   string   `json:"workdir"`
	Env       []string `json:"env"`
}

func (s *SSHTransport) Spawn(spec SpawnSpec) error {
	if err := s.ensureShim(spec.Host); err != nil {
		return err
	}

	// Best-effort reverse callback socket forwarding (-R) over a lightweight background tunnel.
	remoteCbSock := fmt.Sprintf("/tmp/flow-cb-%s.sock", spec.SessionID)
	env := append([]string{}, spec.Env...)
	if spec.CallbackSock != "" {
		env = append(env, "FLOW_CALLBACK_SOCK="+remoteCbSock)
		go s.runReverseCallbackTunnel(spec.Host, remoteCbSock, spec.CallbackSock)
	}

	payload := shimSpawnPayload{
		SessionID: spec.SessionID,
		Cmd:       spec.Cmd,
		Workdir:   spec.Workdir,
		Env:       env,
	}
	raw, _ := json.Marshal(payload)
	b64 := base64.StdEncoding.EncodeToString(raw)

	// Start flow-shim detached on remote host so SSH drop never kills the PTY process.
	remoteCmd := fmt.Sprintf("nohup ~/.cache/flow/flow-shim serve --spec-b64 %s >/dev/null 2>&1 < /dev/null &", shellQuote(b64))
	cmd := exec.Command("ssh", append(s.baseArgs(spec.Host), remoteCmd)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ssh spawn %s on %s: %w (%s)", spec.SessionID, spec.Host, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SSHTransport) runReverseCallbackTunnel(host, remoteSock, localSock string) {
	// Clean stale remote socket then forward reverse Unix stream socket.
	args := []string{
		"-N",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "StreamLocalBindUnlink=yes",
		"-R", fmt.Sprintf("%s:%s", remoteSock, localSock),
	}
	args = append(args, s.baseArgs(host)...)
	cmd := exec.Command("ssh", args...)
	_ = cmd.Run()
}

// Attach connects a local binary ptyframe ReadWriter directly to the remote flow-shim stdio tunnel.
func (s *SSHTransport) Attach(host, sessionID, clientID string, rw io.ReadWriter, rows, cols uint16) error {
	if err := s.ensureShim(host); err != nil {
		return err
	}
	remoteCmd := fmt.Sprintf("~/.cache/flow/flow-shim attach --id %s --client %s --rows %d --cols %d",
		shellQuote(sessionID), shellQuote(clientID), rows, cols)
	cmd := exec.Command("ssh", append(s.baseArgs(host), remoteCmd)...)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ssh attach start: %w", err)
	}

	s.activeViews.Add(1)
	defer s.activeViews.Add(-1)

	errCh := make(chan error, 2)
	go func() {
		_, e := io.Copy(stdinPipe, rw)
		_ = stdinPipe.Close()
		errCh <- e
	}()
	go func() {
		_, e := io.Copy(rw, stdoutPipe)
		errCh <- e
	}()

	err = <-errCh
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return err
}

func (s *SSHTransport) SendInput(host, sessionID, text string) error {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	remoteCmd := fmt.Sprintf("~/.cache/flow/flow-shim send --id %s --b64 %s", shellQuote(sessionID), shellQuote(b64))
	cmd := exec.Command("ssh", append(s.baseArgs(host), remoteCmd)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ssh send: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SSHTransport) SendLine(host, sessionID, line string) error {
	clean := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(line))
	if clean == "" {
		return nil
	}
	return s.SendInput(host, sessionID, clean+"\r")
}

func (s *SSHTransport) IdleDuration(_, _ string) (time.Duration, bool) {
	return 0, false
}

func (s *SSHTransport) Tail(host, sessionID string, lines int) (string, error) {
	remoteCmd := fmt.Sprintf("~/.cache/flow/flow-shim tail --id %s --lines %s", shellQuote(sessionID), strconv.Itoa(lines))
	cmd := exec.Command("ssh", append(s.baseArgs(host), remoteCmd)...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ssh tail: %w", err)
	}
	return string(out), nil
}

func (s *SSHTransport) Kill(host, sessionID string) error {
	remoteCmd := fmt.Sprintf("~/.cache/flow/flow-shim kill --id %s", shellQuote(sessionID))
	cmd := exec.Command("ssh", append(s.baseArgs(host), remoteCmd)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ssh kill: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SSHTransport) SyncInputs(host string, localPaths []string, remoteDir string) error {
	if len(localPaths) == 0 {
		return nil
	}
	mkCmd := exec.Command("ssh", append(s.baseArgs(host), "mkdir -p "+shellQuote(remoteDir))...)
	if out, err := mkCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ssh mkdir: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	for _, p := range localPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		dest := filepath.Join(remoteDir, filepath.Base(p))
		cpCmd := exec.Command("ssh", append(s.baseArgs(host), "cat > "+shellQuote(dest))...)
		cpCmd.Stdin = bytes.NewReader(data)
		if out, err := cpCmd.CombinedOutput(); err != nil {
			return fmt.Errorf("ssh sync %s: %w (%s)", p, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func (s *SSHTransport) FetchOutputs(host, remoteDir, localDir string) error {
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return err
	}
	cmd := exec.Command("ssh", append(s.baseArgs(host), fmt.Sprintf("tar -C %s -cf - . 2>/dev/null || true", shellQuote(remoteDir)))...)
	tarOut, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	untar := exec.Command("tar", "-C", localDir, "-xf", "-")
	untar.Stdin = tarOut
	_ = untar.Run()
	_ = cmd.Wait()
	return nil
}

func (s *SSHTransport) AttachedViews() int {
	return int(s.activeViews.Load())
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
