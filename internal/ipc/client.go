package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"hyprflow/internal/protocol"
)

func DefaultControlSock() string {
	if v := os.Getenv("FLOW_SOCK"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "run", "flowd", "control.sock")
}

func DefaultCallbackSock() string {
	if v := os.Getenv("FLOW_CALLBACK_SOCK"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "run", "flowd", "callback.sock")
}

func DefaultStateDir() string {
	if v := os.Getenv("FLOW_STATE_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "flow")
}

type Client struct {
	sockPath string
	mu       sync.Mutex
	conn     net.Conn
	reader   *bufio.Reader
}

func NewClient(sockPath string) *Client {
	if sockPath == "" {
		sockPath = DefaultControlSock()
	}
	return &Client{sockPath: sockPath}
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resetLocked()
}

func (c *Client) resetLocked() error {
	var err error
	if c.conn != nil {
		err = c.conn.Close()
		c.conn = nil
	}
	c.reader = nil
	return err
}

func (c *Client) ensureRPCLocked() (reused bool, err error) {
	if c.conn != nil && c.reader != nil {
		return true, nil
	}
	conn, err := net.Dial("unix", c.sockPath)
	if err != nil {
		return false, fmt.Errorf("connect flowd (%s): %w (is `flow daemon` running?)", c.sockPath, err)
	}
	if _, err := fmt.Fprintln(conn, protocol.ModeRPC); err != nil {
		_ = conn.Close()
		return false, err
	}
	c.conn = conn
	c.reader = bufio.NewReader(conn)
	return false, nil
}

func (c *Client) Call(method string, params any, out any) error {
	var rawParams json.RawMessage
	var err error
	if params != nil {
		rawParams, err = json.Marshal(params)
		if err != nil {
			return err
		}
	}
	reqBytes, err := json.Marshal(protocol.RPCRequest{Method: method, Params: rawParams})
	if err != nil {
		return err
	}
	reqBytes = append(reqBytes, '\n')

	c.mu.Lock()
	defer c.mu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		reused, err := c.ensureRPCLocked()
		if err != nil {
			return err
		}
		if _, err := c.conn.Write(reqBytes); err != nil {
			_ = c.resetLocked()
			if reused && attempt == 0 {
				continue
			}
			return err
		}
		line, err := c.reader.ReadBytes('\n')
		if err != nil {
			_ = c.resetLocked()
			if reused && attempt == 0 {
				continue
			}
			return fmt.Errorf("read rpc response: %w", err)
		}
		var resp protocol.RPCResponse
		if err := json.Unmarshal(line, &resp); err != nil {
			_ = c.resetLocked()
			return fmt.Errorf("decode rpc response: %w", err)
		}
		if !resp.OK {
			return errors.New(resp.Error)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("unmarshal rpc result: %w", err)
			}
		}
		return nil
	}
	return fmt.Errorf("rpc call failed after reconnect")
}

// OpenAttach dials control.sock and switches the connection into raw binary ptyframe mode.
func (c *Client) OpenAttach(taskID, clientID string, rows, cols uint16) (net.Conn, error) {
	conn, err := net.Dial("unix", c.sockPath)
	if err != nil {
		return nil, fmt.Errorf("connect flowd (%s): %w", c.sockPath, err)
	}
	if _, err := fmt.Fprintf(conn, "%s %s %s %d %d\n", protocol.ModeAttach, taskID, clientID, rows, cols); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// OpenSubscribe dials control.sock and returns a live NDJSON event stream.
func (c *Client) OpenSubscribe(wfFilter string, afterSeq int64) (net.Conn, error) {
	conn, err := net.Dial("unix", c.sockPath)
	if err != nil {
		return nil, fmt.Errorf("connect flowd (%s): %w", c.sockPath, err)
	}
	if wfFilter == "" {
		wfFilter = "*"
	}
	if _, err := fmt.Fprintf(conn, "%s %s %d\n", protocol.ModeSubscribe, wfFilter, afterSeq); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// SubmitCallbackReport sends a Level 1 JSON report directly to callback.sock (local or SSH -R).
func SubmitCallbackReport(callbackSock string, rep protocol.ReportPayload) error {
	if callbackSock == "" {
		callbackSock = DefaultCallbackSock()
	}
	conn, err := net.Dial("unix", callbackSock)
	if err != nil {
		return fmt.Errorf("dial callback sock %s: %w", callbackSock, err)
	}
	defer conn.Close()

	raw, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	if _, err := conn.Write(raw); err != nil {
		return err
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err == nil && !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}
