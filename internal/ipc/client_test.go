package ipc

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"hyprflow/internal/protocol"
)

func TestClientReusesPersistentRPCConnection(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "control.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var accepts atomic.Int32
	var calls atomic.Int32
	dropNext := atomic.Bool{}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				first, err := r.ReadString('\n')
				if err != nil || strings.TrimSpace(first) != protocol.ModeRPC {
					return
				}
				enc := json.NewEncoder(c)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var req protocol.RPCRequest
					if err := json.Unmarshal(line, &req); err != nil {
						return
					}
					calls.Add(1)
					if dropNext.Swap(false) {
						return
					}
					if req.Method == "biz.fail" {
						_ = enc.Encode(protocol.RPCResponse{OK: false, Error: "business error"})
						continue
					}
					raw, _ := json.Marshal(map[string]int32{"count": calls.Load()})
					_ = enc.Encode(protocol.RPCResponse{OK: true, Result: raw})
				}
			}(conn)
		}
	}()

	client := NewClient(sock)
	defer client.Close()

	for i := 0; i < 3; i++ {
		var out map[string]int32
		if err := client.Call("system.ping", nil, &out); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}
	if got := accepts.Load(); got != 1 {
		t.Fatalf("expected 1 accepted connection for 3 calls, got %d", got)
	}

	// Business error must not drop or reconnect the persistent connection.
	if err := client.Call("biz.fail", nil, nil); err == nil || err.Error() != "business error" {
		t.Fatalf("expected business error, got %v", err)
	}
	if got := accepts.Load(); got != 1 {
		t.Fatalf("expected business error to keep single connection, got %d accepts", got)
	}

	// Server dropping the reused connection should transparently reconnect once.
	dropNext.Store(true)
	var out map[string]int32
	if err := client.Call("system.ping", nil, &out); err != nil {
		t.Fatalf("call after drop failed: %v", err)
	}
	if got := accepts.Load(); got != 2 {
		t.Fatalf("expected reconnect to accept 2nd connection, got %d", got)
	}
}
