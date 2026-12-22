package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hyprflow/internal/protocol"
	"hyprflow/internal/ptybroker"
)

type spawnSpec struct {
	SessionID string   `json:"session_id"`
	Cmd       []string `json:"cmd"`
	Workdir   string   `json:"workdir"`
	Env       []string `json:"env"`
}

func shimSockPath(id string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "flow", "shim-"+id+".sock")
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: flow-shim <serve|attach|send|tail|kill> [flags]")
		os.Exit(1)
	}
	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "attach":
		runAttach(os.Args[2:])
	case "send":
		runSend(os.Args[2:])
	case "tail":
		runTail(os.Args[2:])
	case "kill":
		runKill(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		os.Exit(1)
	}
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	specB64 := fs.String("spec-b64", "", "base64-encoded spawn spec JSON")
	_ = fs.Parse(args)

	raw, err := base64.StdEncoding.DecodeString(*specB64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "decode spec: %v\n", err)
		os.Exit(1)
	}
	var spec spawnSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		fmt.Fprintf(os.Stderr, "unmarshal spec: %v\n", err)
		os.Exit(1)
	}

	sockPath := shimSockPath(spec.SessionID)
	_ = os.MkdirAll(filepath.Dir(sockPath), 0o700)
	_ = os.Remove(sockPath)

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", sockPath, err)
		os.Exit(1)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}()

	doneCh := make(chan struct{})
	sess, err := ptybroker.StartSession(ptybroker.SpawnConfig{
		ID:      spec.SessionID,
		Cmd:     spec.Cmd,
		Workdir: spec.Workdir,
		Env:     spec.Env,
		OnExit: func(_ int) {
			close(doneCh)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "start pty: %v\n", err)
		os.Exit(1)
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleShimConn(sess, conn)
		}
	}()

	<-doneCh
}

func handleShimConn(sess *ptybroker.Session, conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil {
		return
	}
	parts := strings.Fields(strings.TrimSpace(line))
	if len(parts) == 0 {
		return
	}
	switch parts[0] {
	case "ATTACH":
		if len(parts) < 4 {
			return
		}
		clientID := parts[1]
		rows, _ := strconv.Atoi(parts[2])
		cols, _ := strconv.Atoi(parts[3])
		rw := struct {
			io.Reader
			io.Writer
		}{Reader: r, Writer: conn}
		_ = sess.Attach(clientID, rw, uint16(rows), uint16(cols))
	case "SEND":
		if len(parts) >= 2 {
			if data, err := base64.StdEncoding.DecodeString(parts[1]); err == nil {
				_ = sess.SendInput(string(data))
			}
		}
	case "TAIL":
		lines := 80
		if len(parts) >= 2 {
			if n, err := strconv.Atoi(parts[1]); err == nil && n > 0 {
				lines = n
			}
		}
		_, _ = io.WriteString(conn, sess.Tail(lines))
	case "KILL":
		_ = sess.Kill()
	}
}

func runAttach(args []string) {
	fs := flag.NewFlagSet("attach", flag.ExitOnError)
	id := fs.String("id", "", "session id")
	client := fs.String("client", "ssh-client", "client id")
	rows := fs.Int("rows", 36, "rows")
	cols := fs.Int("cols", 120, "cols")
	_ = fs.Parse(args)

	conn, err := net.Dial("unix", shimSockPath(*id))
	if err != nil {
		_ = protocol.WriteFrame(os.Stdout, protocol.FrameError, []byte("remote shim unavailable: "+err.Error()))
		os.Exit(1)
	}
	defer conn.Close()

	_, _ = fmt.Fprintf(conn, "ATTACH %s %d %d\n", *client, *rows, *cols)

	errCh := make(chan error, 2)
	go func() {
		_, e := io.Copy(conn, os.Stdin)
		errCh <- e
	}()
	go func() {
		_, e := io.Copy(os.Stdout, conn)
		errCh <- e
	}()
	<-errCh
}

func runSend(args []string) {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	id := fs.String("id", "", "session id")
	b64 := fs.String("b64", "", "base64 text")
	_ = fs.Parse(args)

	conn, err := net.Dial("unix", shimSockPath(*id))
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial shim: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "SEND %s\n", *b64)
}

func runTail(args []string) {
	fs := flag.NewFlagSet("tail", flag.ExitOnError)
	id := fs.String("id", "", "session id")
	lines := fs.Int("lines", 80, "lines")
	_ = fs.Parse(args)

	conn, err := net.Dial("unix", shimSockPath(*id))
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial shim: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "TAIL %d\n", *lines)
	_, _ = io.Copy(os.Stdout, conn)
}

func runKill(args []string) {
	fs := flag.NewFlagSet("kill", flag.ExitOnError)
	id := fs.String("id", "", "session id")
	_ = fs.Parse(args)

	conn, err := net.Dial("unix", shimSockPath(*id))
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = fmt.Fprintln(conn, "KILL")
}
