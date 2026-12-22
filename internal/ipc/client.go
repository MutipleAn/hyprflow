package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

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
}

func NewClient(sockPath string) *Client {
	if sockPath == "" {
		sockPath = DefaultControlSock()
	}
	return &Client{sockPath: sockPath}
}

func (c *Client) Call(method string, params any, out any) error {
	conn, err := net.Dial("unix", c.sockPath)
	if err != nil {
		return fmt.Errorf("connect flowd (%s): %w (is `flow daemon` running?)", c.sockPath, err)
	}
	defer conn.Close()

	if _, err := fmt.Fprintln(conn, protocol.ModeRPC); err != nil {
		return err
	}

	var rawParams json.RawMessage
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
	if _, err := conn.Write(append(reqBytes, '\n')); err != nil {
		return err
	}

	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("read rpc response: %w", err)
	}
	var resp protocol.RPCResponse
	if err := json.Unmarshal(line, &resp); err != nil {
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
