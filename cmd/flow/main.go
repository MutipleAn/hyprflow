package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"
	"hyprflow/internal/adapter"
	"hyprflow/internal/desktop"
	"hyprflow/internal/engine"
	"hyprflow/internal/id"
	"hyprflow/internal/ipc"
	"hyprflow/internal/mcp"
	"hyprflow/internal/protocol"
	"hyprflow/internal/ptybroker"
	"hyprflow/internal/store"
	"hyprflow/internal/transport"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "daemon":
		cmdDaemon(os.Args[2:])
	case "desktop":
		cmdDesktop(os.Args[2:])
	case "open":
		cmdOpen(os.Args[2:])
	case "views":
		cmdViews(os.Args[2:])
	case "jump-gate":
		cmdJumpGate(os.Args[2:])
	case "ui":
		cmdUI(os.Args[2:])
	case "toggle-ui":
		cmdToggleUI(os.Args[2:])
	case "wf":
		cmdWorkflow(os.Args[2:])
	case "task":
		cmdTask(os.Args[2:])
	case "rename":
		cmdRename(os.Args[2:])
	case "attach":
		cmdAttach(os.Args[2:])
	case "mcp":
		cmdMCP(os.Args[2:])
	case "report":
		cmdReport(os.Args[2:])
	case "status":
		cmdStatus(os.Args[2:])
	case "bridge":
		cmdBridge(os.Args[2:])
	case "connect":
		cmdConnect(os.Args[2:])
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`hyprflow (flow) — Hyprland + Kitty Multi-Agent Taskflow Orchestrator (Milestone 3 / v0.1)

Core Daemon & Orchestration (M1):
  flow daemon    [--sock <path>] [--state-dir <dir>] [--adapters <file>]
  flow wf        <new|list|state|load|rename> [flags]
  flow task      <add|link|unlink|delete|dispatch|gate|control|send|tail|rename> [flags]
  flow attach    [--sock <path>] [--master <wf_id> [--adapter <name>] | <task_id>]
  flow mcp       --role <master|worker> [--wf <wf_id>] [--run <run_id> --token <tok>] [--sock <path>]
  flow report    --run <run_id> --token <tok> --status <done|need_human|blocked|failed|progress> [--verdict pass|reject] [--summary ...] [--artifact role=path]
  flow rename    [--sock <path>] <wf_id|task_id> <new_name>
  flow status    [--sock <path>] [--watch] [--json]

Hyprland + Kitty Desktop & Cross-Machine Takeover (M2):
  flow desktop   [--sock <path>] [--auto-stash-done] [--notify=true]
  flow open      [--sock <path>] [--master <wf_id> [--adapter <name>] | <task_id>]
  flow views     [--sock <path>] [list | close [--wf <wf_id> | <task_id>]]
  flow jump-gate [--sock <path>]
  flow ui        [--sock <path>] [--ssh <host>] [--wf <wf_id>] [--qml-dir <dir>] [--toggle]
  flow toggle-ui [--class flow-orchestrator] [--special flow]
  flow connect   <ssh-host | --list> [--remote-sock <path>] [--local-sock <path>] [--reconnect] [--desktop]
  flow bridge    --stdio [--sock <path>] [--wf <wf_id>] [--desktop]
`)
}

func newDesktopManager(sockPath string, autoStash, notify bool, orchClass, specialWS string) *desktop.Manager {
	hypr, err := desktop.DiscoverHyprland()
	if err != nil {
		fatal(err)
	}
	return desktop.NewManager(desktop.ManagerConfig{
		Hyprland:          hypr,
		ControlSock:       sockPath,
		OrchestratorClass: orchClass,
		SpecialWorkspace:  specialWS,
		AutoStashDone:     autoStash,
		EnableNotify:      notify,
	})
}

func cmdDaemon(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "control Unix socket path")
	cbSock := fs.String("cb-sock", ipc.DefaultCallbackSock(), "callback Unix socket path")
	stateDir := fs.String("state-dir", ipc.DefaultStateDir(), "state directory")
	adaptersFile := fs.String("adapters", "", "path to adapters.toml")
	_ = fs.Parse(args)

	st, err := store.Open(filepath.Join(*stateDir, "state.db"))
	if err != nil {
		fatal(err)
	}
	defer st.Close()

	adCfg, err := adapter.LoadConfig(*adaptersFile)
	if err != nil {
		fatal(err)
	}

	broker := ptybroker.NewBroker()
	sshT := transport.NewSSHTransport(filepath.Join(*stateDir, "ssh-ctrl"))
	tm := transport.NewManager(transport.NewLocalTransport(broker), sshT)

	eng := engine.New(engine.Config{
		Store:        st,
		Transport:    tm,
		Adapters:     adCfg,
		ControlSock:  *sockPath,
		CallbackSock: *cbSock,
		StateDir:     *stateDir,
	})
	defer eng.Close()

	srv := ipc.NewServer(eng, *sockPath, *cbSock)
	if err := srv.Start(); err != nil {
		fatal(err)
	}
	defer srv.Close()

	fmt.Fprintf(os.Stderr, "[flowd] listening on %s (callback: %s, db: %s)\n", *sockPath, *cbSock, filepath.Join(*stateDir, "state.db"))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	fmt.Fprintln(os.Stderr, "[flowd] shutting down...")
}

// cmdDesktop runs the local Hyprland + Kitty event coordinator (live border colors, hot title sync, gate notifications).
func cmdDesktop(args []string) {
	fs := flag.NewFlagSet("desktop", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "flowd control socket (local or SSH-forwarded)")
	autoStash := fs.Bool("auto-stash-done", false, "move completed worker Kitty windows to special:flow-done")
	notify := fs.Bool("notify", true, "emit Hyprland/desktop notifications on GATE and FAILED events")
	orchClass := fs.String("class", "flow-orchestrator", "orchestrator window class")
	specialWS := fs.String("special", "flow", "special workspace name for Win+Tab toggle")
	_ = fs.Parse(args)

	mgr := newDesktopManager(*sockPath, *autoStash, *notify, *orchClass, *specialWS)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	fmt.Fprintf(os.Stderr, "[flow desktop] syncing Hyprland + Kitty with %s (auto-stash-done=%v, notify=%v)\n", *sockPath, *autoStash, *notify)
	if err := mgr.Watch(ctx); err != nil && err != context.Canceled {
		fatal(err)
	}
}

// cmdOpen opens a Kitty window on demand via Hyprland or focuses it if already open anywhere.
func cmdOpen(args []string) {
	fs := flag.NewFlagSet("open", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	masterWf := fs.String("master", "", "workflow id to open/focus Master Agent")
	adName := fs.String("adapter", "", "adapter override for Master Agent")
	_ = fs.Parse(args)

	mgr := newDesktopManager(*sockPath, false, false, "", "")
	var rec desktop.WindowRecord
	var err error
	if *masterWf != "" {
		rec, err = mgr.OpenOrFocusMaster(*masterWf, *adName)
	} else {
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow open [--master <wf_id> | <task_id>]"))
		}
		rec, err = mgr.OpenOrFocusTask(fs.Arg(0))
	}
	if err != nil {
		fatal(err)
	}
	printJSON(rec)
}

func cmdViews(args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}

	switch sub {
	case "list":
		fs := flag.NewFlagSet("views list", flag.ExitOnError)
		sockPath := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		_ = fs.Parse(rest)
		mgr := newDesktopManager(*sockPath, false, false, "", "")
		printJSON(mgr.ListViews())

	case "close":
		fs := flag.NewFlagSet("views close", flag.ExitOnError)
		sockPath := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		wfID := fs.String("wf", "", "close only views belonging to this workflow id")
		_ = fs.Parse(rest)
		mgr := newDesktopManager(*sockPath, false, false, "", "")
		if fs.NArg() > 0 {
			if err := mgr.CloseView(fs.Arg(0)); err != nil {
				fatal(err)
			}
			fmt.Println("ok")
			return
		}
		n, err := mgr.CloseAllViews(*wfID)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("closed %d view(s)\n", n)

	default:
		fatal(fmt.Errorf("usage: flow views [list | close [--wf <wf_id> | <task_id>]]"))
	}
}

func cmdJumpGate(args []string) {
	fs := flag.NewFlagSet("jump-gate", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	orchClass := fs.String("class", "flow-orchestrator", "orchestrator window class")
	_ = fs.Parse(args)

	mgr := newDesktopManager(*sockPath, false, false, *orchClass, "")
	msg, err := mgr.JumpToGate()
	if err != nil {
		fatal(err)
	}
	fmt.Println(msg)
}

func resolveQMLDir(override string) (string, error) {
	candidates := []string{}
	if override != "" {
		candidates = append(candidates, override)
	}
	if envDir := os.Getenv("FLOW_UI_DIR"); envDir != "" {
		candidates = append(candidates, envDir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".config", "quickshell", "hyprflow"))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "ui", "quickshell"))
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "..", "ui", "quickshell"),
			filepath.Join(exeDir, "ui", "quickshell"),
		)
	}
	for _, dir := range candidates {
		if st, err := os.Stat(filepath.Join(dir, "shell.qml")); err == nil && !st.IsDir() {
			abs, aerr := filepath.Abs(dir)
			if aerr == nil {
				return abs, nil
			}
			return dir, nil
		}
	}
	return "", fmt.Errorf("quickshell UI not found (run `make install-ui` or pass --qml-dir <path>)")
}

// cmdUI unifies CLI launch (`flow ui --ssh workstation-a`) and Win+Tab toggle (`flow ui --toggle`).
func cmdUI(args []string) {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "flowd control socket")
	sshHost := fs.String("ssh", "", "connect to a remote host's forwarded tunnel (~/.cache/flow/<host>.sock)")
	wfID := fs.String("wf", "", "initial or target workflow id")
	qmlDirFlag := fs.String("qml-dir", "", "directory containing hyprflow shell.qml")
	toggle := fs.Bool("toggle", false, "toggle visibility (Win+Tab): show/hide if running, or launch if not")
	specialWS := fs.String("special", "flow", "special workspace name for Win+Tab")
	_ = fs.Parse(args)

	targetSock := *sockPath
	hostLabel := "LOCAL"
	if *sshHost != "" {
		targetSock = desktop.DefaultTunnelSock(*sshHost)
		hostLabel = "SSH: " + *sshHost
		if _, err := os.Stat(targetSock); err != nil {
			fatal(fmt.Errorf("SSH tunnel socket %s not found; start it first with `flow connect %s`", targetSock, *sshHost))
		}
	}

	qmlDir, err := resolveQMLDir(*qmlDirFlag)
	if err != nil {
		fatal(err)
	}

	// If toggling and radar window already exists in Hyprland, switch workspace / stash immediately.
	if *toggle {
		if hypr, herr := desktop.DiscoverHyprland(); herr == nil {
			mgr := desktop.NewManager(desktop.ManagerConfig{
				Hyprland:         hypr,
				ControlSock:      targetSock,
				SpecialWorkspace: *specialWS,
			})
			state, terr := mgr.ToggleOrchestrator()
			if terr == nil && state != "not_running" {
				fmt.Println(state)
				return
			}
		}
	} else {
		// If already running, steer the existing Quickshell instance via `qs ipc` and focus it.
		if hypr, herr := desktop.DiscoverHyprland(); herr == nil {
			mgr := desktop.NewManager(desktop.ManagerConfig{
				Hyprland:         hypr,
				ControlSock:      targetSock,
				SpecialWorkspace: *specialWS,
			})
			if mgr.FocusOrchestrator() == nil {
				if qsBin, qerr := exec.LookPath("qs"); qerr == nil {
					if *sshHost != "" {
						_ = exec.Command(qsBin, "ipc", "-p", qmlDir, "call", "flow", "connectSock", targetSock, hostLabel).Run()
					}
					if *wfID != "" {
						_ = exec.Command(qsBin, "ipc", "-p", qmlDir, "call", "flow", "openWorkflow", *wfID).Run()
					}
				}
				return
			}
		}
	}

	qsBin, err := exec.LookPath("quickshell")
	if err != nil {
		qsBin, err = exec.LookPath("qs")
		if err != nil {
			fatal(fmt.Errorf("quickshell (or qs) not found in PATH; install quickshell first"))
		}
	}

	flowBin, _ := os.Executable()
	if flowBin == "" {
		flowBin = "flow"
	}

	cmd := exec.Command(qsBin, "-p", qmlDir)
	cmd.Env = append(os.Environ(),
		"FLOW_SOCK="+targetSock,
		"FLOW_HOST_LABEL="+hostLabel,
		"FLOW_INIT_WF="+*wfID,
		"FLOW_BIN="+flowBin,
	)
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		fatal(fmt.Errorf("launch quickshell UI: %w", err))
	}
	fmt.Fprintf(os.Stderr, "[flow ui] launched Quickshell radar (pid=%d, host=%s, sock=%s)\n", cmd.Process.Pid, hostLabel, targetSock)
}

func cmdToggleUI(args []string) {
	fs := flag.NewFlagSet("toggle-ui", flag.ExitOnError)
	sockPath := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	orchClass := fs.String("class", "flow-orchestrator", "orchestrator window class")
	specialWS := fs.String("special", "flow", "special workspace name")
	_ = fs.Parse(args)

	mgr := newDesktopManager(*sockPath, false, false, *orchClass, *specialWS)
	state, err := mgr.ToggleOrchestrator()
	if err != nil {
		fatal(err)
	}
	fmt.Println(state)
}

func cmdWorkflow(args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("usage: flow wf <new|list|state|load|rename>"))
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "new":
		fs := flag.NewFlagSet("wf new", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		workdir := fs.String("workdir", "", "working directory")
		_ = fs.Parse(rest)
		name := "workflow"
		if fs.NArg() > 0 {
			name = fs.Arg(0)
		}
		wd := strings.TrimSpace(*workdir)
		var wf store.Workflow
		if err := ipc.NewClient(*sock).Call("workflow.create", map[string]any{"display_name": name, "workdir": wd}, &wf); err != nil {
			fatal(err)
		}
		printJSON(wf)

	case "list":
		fs := flag.NewFlagSet("wf list", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		_ = fs.Parse(rest)
		var list []store.Workflow
		if err := ipc.NewClient(*sock).Call("workflow.list", nil, &list); err != nil {
			fatal(err)
		}
		printJSON(list)

	case "state":
		fs := flag.NewFlagSet("wf state", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		events := fs.Int("events", 15, "recent events count")
		ack := fs.Bool("ack", false, "acknowledge unread master notifications after reading")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow wf state [--ack] <wf_id>"))
		}
		var st engine.WorkflowState
		if err := ipc.NewClient(*sock).Call("workflow.state", map[string]any{
			"wf_id":             fs.Arg(0),
			"recent_events":     *events,
			"ack_notifications": *ack,
		}, &st); err != nil {
			fatal(err)
		}
		printJSON(st)

	case "load":
		fs := flag.NewFlagSet("wf load", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		name := fs.String("name", "", "override display name")
		workdir := fs.String("workdir", "", "working directory")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow wf load <template.yaml>"))
		}
		raw, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			fatal(err)
		}
		wd := *workdir
		if wd == "" {
			wd, _ = os.Getwd()
		}
		var wf store.Workflow
		if err := ipc.NewClient(*sock).Call("workflow.load_template", map[string]any{
			"yaml": string(raw), "workdir": wd, "display_name": *name,
		}, &wf); err != nil {
			fatal(err)
		}
		printJSON(wf)

	case "rename":
		fs := flag.NewFlagSet("wf rename", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		_ = fs.Parse(rest)
		if fs.NArg() < 2 {
			fatal(fmt.Errorf("usage: flow wf rename <wf_id> <new_name>"))
		}
		if err := ipc.NewClient(*sock).Call("workflow.rename", map[string]any{"wf_id": fs.Arg(0), "display_name": fs.Arg(1)}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	default:
		fatal(fmt.Errorf("unknown wf subcommand %q", sub))
	}
}

func cmdTask(args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("usage: flow task <add|link|dispatch|gate|control|send|tail|rename>"))
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "add":
		fs := flag.NewFlagSet("task add", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		wfID := fs.String("wf", "", "workflow id")
		name := fs.String("name", "", "display name")
		kind := fs.String("kind", "worker", "worker|gate")
		ad := fs.String("adapter", "mock", "adapter name")
		host := fs.String("host", "local", "local or ssh://<host>")
		ctxMode := fs.String("context", "fresh", "fresh|resume")
		locks := fs.String("locks", "", "comma-separated mutex lock keys")
		notifyMaster := fs.Bool("notify-master", false, "notify Master inbox when this task completes")
		instr := fs.String("instruction", "", "task instruction")
		_ = fs.Parse(rest)
		var lockList []string
		if *locks != "" {
			for _, l := range strings.Split(*locks, ",") {
				if s := strings.TrimSpace(l); s != "" {
					lockList = append(lockList, s)
				}
			}
		}
		var tk store.Task
		err := ipc.NewClient(*sock).Call("task.upsert", store.Task{
			WfID:         *wfID,
			DisplayName:  *name,
			Kind:         *kind,
			Adapter:      *ad,
			Host:         *host,
			ContextMode:  *ctxMode,
			Locks:        lockList,
			NotifyMaster: *notifyMaster,
			Instruction:  *instr,
		}, &tk)
		if err != nil {
			fatal(err)
		}
		printJSON(tk)

	case "link":
		fs := flag.NewFlagSet("task link", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		wfID := fs.String("wf", "", "workflow id")
		fromID := fs.String("from", "", "from task id")
		toID := fs.String("to", "", "to task id")
		cond := fs.String("cond", "on_pass", "on_pass|on_reject|on_fix|always")
		maxLoops := fs.Int("max-loops", 0, "max loop count for cycles")
		_ = fs.Parse(rest)
		err := ipc.NewClient(*sock).Call("task.link", map[string]any{
			"wf_id": *wfID, "from_task_id": *fromID, "to_task_id": *toID, "condition": *cond, "max_loops": *maxLoops,
		}, nil)
		if err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "unlink":
		fs := flag.NewFlagSet("task unlink", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		wfID := fs.String("wf", "", "workflow id")
		fromID := fs.String("from", "", "from task id")
		toID := fs.String("to", "", "to task id")
		cond := fs.String("cond", "", "optional condition filter: on_pass|on_reject|on_fix|always")
		_ = fs.Parse(rest)
		err := ipc.NewClient(*sock).Call("task.unlink", map[string]any{
			"wf_id": *wfID, "from_task_id": *fromID, "to_task_id": *toID, "condition": *cond,
		}, nil)
		if err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "delete":
		fs := flag.NewFlagSet("task delete", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		force := fs.Bool("force", false, "cancel and delete if task is currently running")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow task delete [--force] <task_id>"))
		}
		if err := ipc.NewClient(*sock).Call("task.delete", map[string]any{"task_id": fs.Arg(0), "force": *force}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "dispatch":
		fs := flag.NewFlagSet("task dispatch", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		instr := fs.String("instruction", "", "override instruction")
		ctxMode := fs.String("context", "", "override context_mode")
		force := fs.Bool("force", false, "bypass upstream on_pass dependency checks")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow task dispatch [--force] <task_id>"))
		}
		var run store.TaskRun
		err := ipc.NewClient(*sock).Call("task.dispatch", engine.DispatchRequest{
			TaskID:      fs.Arg(0),
			Instruction: *instr,
			ContextMode: *ctxMode,
			Force:       *force,
		}, &run)
		if err != nil {
			fatal(err)
		}
		printJSON(run)

	case "gate":
		fs := flag.NewFlagSet("task gate", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		decision := fs.String("decision", "approve", "approve|reject")
		feedback := fs.String("feedback", "", "optional feedback")
		loopTo := fs.String("loop-to", "", "task id to loop back to on reject")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow task gate --decision approve|reject <task_id>"))
		}
		err := ipc.NewClient(*sock).Call("task.resolve_gate", map[string]any{
			"task_id": fs.Arg(0), "decision": *decision, "feedback": *feedback, "loop_to_task_id": *loopTo,
		}, nil)
		if err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "control":
		fs := flag.NewFlagSet("task control", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		action := fs.String("action", "cancel", "pause|resume|cancel|retry")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow task control --action <pause|resume|cancel|retry> <task_id>"))
		}
		if err := ipc.NewClient(*sock).Call("task.control", map[string]any{"task_id": fs.Arg(0), "action": *action}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "send":
		fs := flag.NewFlagSet("task send", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		_ = fs.Parse(rest)
		if fs.NArg() < 2 {
			fatal(fmt.Errorf("usage: flow task send <task_id> <message>"))
		}
		if err := ipc.NewClient(*sock).Call("task.send", map[string]any{"task_id": fs.Arg(0), "message": strings.Join(fs.Args()[1:], " ")}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	case "tail":
		fs := flag.NewFlagSet("task tail", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		lines := fs.Int("lines", 80, "number of lines")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow task tail <task_id>"))
		}
		var out struct {
			Output string `json:"output"`
		}
		if err := ipc.NewClient(*sock).Call("task.tail", map[string]any{"task_id": fs.Arg(0), "lines": *lines}, &out); err != nil {
			fatal(err)
		}
		fmt.Println(out.Output)

	case "rename":
		fs := flag.NewFlagSet("task rename", flag.ExitOnError)
		sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
		_ = fs.Parse(rest)
		if fs.NArg() < 2 {
			fatal(fmt.Errorf("usage: flow task rename <task_id> <new_name>"))
		}
		if err := ipc.NewClient(*sock).Call("task.rename", map[string]any{"task_id": fs.Arg(0), "display_name": fs.Arg(1)}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("ok")

	default:
		fatal(fmt.Errorf("unknown task subcommand %q", sub))
	}
}

func cmdRename(args []string) {
	fs := flag.NewFlagSet("rename", flag.ExitOnError)
	sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	_ = fs.Parse(args)
	if fs.NArg() < 2 {
		fatal(fmt.Errorf("usage: flow rename <wf_id|task_id> <new_name>"))
	}
	targetID := fs.Arg(0)
	newName := fs.Arg(1)
	client := ipc.NewClient(*sock)
	if strings.HasPrefix(targetID, "wf_") {
		if err := client.Call("workflow.rename", map[string]any{"wf_id": targetID, "display_name": newName}, nil); err != nil {
			fatal(err)
		}
	} else {
		if err := client.Call("task.rename", map[string]any{"task_id": targetID, "display_name": newName}, nil); err != nil {
			fatal(err)
		}
	}
	fmt.Println("ok")
}

// cmdAttach puts the local Kitty terminal into raw passthrough mode and streams binary ptyframes (zero tmux).
func cmdAttach(args []string) {
	fs := flag.NewFlagSet("attach", flag.ExitOnError)
	sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	masterWf := fs.String("master", "", "workflow id to lazy-spawn and attach Master Agent")
	adName := fs.String("adapter", "", "adapter override when starting Master Agent")
	_ = fs.Parse(args)

	client := ipc.NewClient(*sock)
	var taskID string

	if *masterWf != "" {
		var tk store.Task
		if err := client.Call("master.ensure", map[string]any{"wf_id": *masterWf, "adapter": *adName}, &tk); err != nil {
			fatal(err)
		}
		taskID = tk.ID
	} else {
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: flow attach [--master <wf_id> | <task_id>]"))
		}
		taskID = fs.Arg(0)
	}

	stdinFd := int(os.Stdin.Fd())
	rows, cols := uint16(36), uint16(120)
	if term.IsTerminal(stdinFd) {
		if w, h, err := term.GetSize(stdinFd); err == nil && w > 0 && h > 0 {
			cols, rows = uint16(w), uint16(h)
		}
	}

	clientID := id.New("cli")
	conn, err := client.OpenAttach(taskID, clientID, rows, cols)
	if err != nil {
		fatal(err)
	}
	defer conn.Close()

	if term.IsTerminal(stdinFd) {
		oldState, err := term.MakeRaw(stdinFd)
		if err != nil {
			fatal(err)
		}
		defer func() { _ = term.Restore(stdinFd, oldState) }()
	}

	// Forward SIGWINCH resize events dynamically (Last-Focus Wins)
	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)
	go func() {
		for range winchCh {
			if w, h, err := term.GetSize(stdinFd); err == nil && w > 0 && h > 0 {
				_ = protocol.WriteFrame(conn, protocol.FrameResize, protocol.EncodeResize(uint16(h), uint16(w)))
			}
		}
	}()

	doneCh := make(chan error, 2)
	holdOnExit := os.Getenv("FLOW_ATTACH_HOLD") == "1" && term.IsTerminal(stdinFd)
	var holding atomic.Bool

	// Remote/Local PTY -> Kitty stdout (zero parsing)
	go func() {
		for {
			f, err := protocol.ReadFrame(conn)
			if err != nil {
				doneCh <- err
				return
			}
			switch f.Type {
			case protocol.FrameReplay, protocol.FrameStdout:
				_, _ = os.Stdout.Write(f.Payload)
			case protocol.FrameError:
				_, _ = fmt.Fprintf(os.Stderr, "\r\n[flow attach error] %s\r\n", string(f.Payload))
				if holdOnExit {
					holding.Store(true)
					_, _ = fmt.Fprintf(os.Stderr, "[flow] Press Enter, q, or Ctrl+\\ to close...\r\n")
					return
				}
				doneCh <- io.EOF
				return
			case protocol.FrameExit:
				code := protocol.DecodeExit(f.Payload)
				_, _ = fmt.Fprintf(os.Stderr, "\r\n[flow] process exited (code=%d)\r\n", code)
				if holdOnExit {
					holding.Store(true)
					_, _ = fmt.Fprintf(os.Stderr, "[flow] Press Enter, q, or Ctrl+\\ to close...\r\n")
					return
				}
				doneCh <- io.EOF
				return
			}
		}
	}()

	// Kitty stdin -> PTY (Ctrl+\ detaches cleanly without killing remote/background agent)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				if holding.Load() {
					for _, b := range buf[:n] {
						if b == '\r' || b == '\n' || b == 'q' || b == 'Q' || b == 0x03 || b == 0x04 || b == 0x1c {
							doneCh <- io.EOF
							return
						}
					}
					continue
				}
				if n == 1 && buf[0] == 0x1c {
					doneCh <- io.EOF
					return
				}
				if werr := protocol.WriteFrame(conn, protocol.FrameStdin, buf[:n]); werr != nil {
					if holding.Load() {
						continue
					}
					doneCh <- werr
					return
				}
			}
			if err != nil {
				doneCh <- err
				return
			}
		}
	}()

	<-doneCh
}

func cmdMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	role := fs.String("role", "master", "master|worker")
	wfID := fs.String("wf", "", "workflow id (required for master)")
	runID := fs.String("run", "", "run id (required for worker)")
	token := fs.String("token", "", "attempt token (required for worker)")
	sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	_ = fs.Parse(args)

	srv := mcp.NewServer(mcp.ServerConfig{
		Role:         *role,
		WfID:         *wfID,
		RunID:        *runID,
		AttemptToken: *token,
		ControlSock:  *sock,
	})
	if err := srv.ServeStdio(); err != nil {
		fatal(err)
	}
}

type artifactFlag []protocol.ReportArtifact

func (a *artifactFlag) String() string { return "" }
func (a *artifactFlag) Set(val string) error {
	parts := strings.SplitN(val, "=", 2)
	if len(parts) == 2 {
		*a = append(*a, protocol.ReportArtifact{Role: parts[0], Path: parts[1]})
	} else {
		*a = append(*a, protocol.ReportArtifact{Role: filepath.Base(val), Path: val})
	}
	return nil
}

func cmdReport(args []string) {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	sock := fs.String("sock", ipc.DefaultCallbackSock(), "callback socket path")
	runID := fs.String("run", os.Getenv("FLOW_RUN_ID"), "run id")
	token := fs.String("token", os.Getenv("FLOW_ATTEMPT_TOKEN"), "attempt token")
	status := fs.String("status", "done", "done|need_human|blocked|failed|progress")
	verdict := fs.String("verdict", "", "pass|reject")
	summary := fs.String("summary", "", "short summary")
	var arts artifactFlag
	fs.Var(&arts, "artifact", "repeatable artifact in role=path format")
	_ = fs.Parse(args)

	rep := protocol.ReportPayload{
		Protocol:     "flow.report/v1",
		RunID:        *runID,
		AttemptToken: *token,
		Status:       *status,
		Verdict:      *verdict,
		Summary:      *summary,
		Artifacts:    arts,
	}

	if err := ipc.SubmitCallbackReport(*sock, rep); err != nil {
		if rf := os.Getenv("FLOW_REPORT_FILE"); rf != "" {
			raw, _ := json.Marshal(rep)
			tmp := rf + ".tmp"
			if werr := os.WriteFile(tmp, raw, 0o644); werr == nil {
				if rerr := os.Rename(tmp, rf); rerr == nil {
					fmt.Println("ok (atomic fallback)")
					return
				}
			}
		}
		fatal(err)
	}
	fmt.Println("ok")
}

func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	watch := fs.Bool("watch", false, "stream JSON status updates (for Quickshell pill)")
	asJSON := fs.Bool("json", true, "JSON output")
	_ = fs.Parse(args)

	client := ipc.NewClient(*sock)
	printOnce := func() error {
		var sum protocol.StatusSummary
		if err := client.Call("status.summary", nil, &sum); err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.Marshal(sum)
			fmt.Println(string(b))
		} else {
			fmt.Printf("host=%s active=%d gates=%d failed=%d views=%d\n", sum.Host, sum.Active, sum.Gates, sum.Failed, sum.ViewsOpen)
		}
		return nil
	}

	if err := printOnce(); err != nil {
		fatal(err)
	}
	if !*watch {
		return
	}

	conn, err := client.OpenSubscribe("*", 0)
	if err != nil {
		fatal(err)
	}
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		_ = printOnce()
	}
}

// cmdBridge provides NDJSON over stdio for Milestone 3 Quickshell UI, supporting both flowd RPC and local desktop.* actions.
func cmdBridge(args []string) {
	fs := flag.NewFlagSet("bridge", flag.ExitOnError)
	sock := fs.String("sock", ipc.DefaultControlSock(), "control socket")
	wfFilter := fs.String("wf", "*", "workflow filter")
	enableDesktop := fs.Bool("desktop", false, "enable local Hyprland + Kitty desktop.* RPC methods & live border sync")
	autoStash := fs.Bool("auto-stash-done", false, "auto-stash done worker windows when --desktop is enabled")
	_ = fs.Bool("stdio", true, "run NDJSON bridge on stdio")
	_ = fs.Parse(args)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	var mgr *desktop.Manager
	if *enableDesktop {
		if hypr, err := desktop.DiscoverHyprland(); err == nil {
			mgr = desktop.NewManager(desktop.ManagerConfig{
				Hyprland:      hypr,
				ControlSock:   *sock,
				AutoStashDone: *autoStash,
				EnableNotify:  true,
			})
			go func() { _ = mgr.Watch(ctx) }()
		}
	}

	client := ipc.NewClient(*sock)
	defer client.Close()

	var outMu sync.Mutex
	writeLine := func(line string) {
		outMu.Lock()
		fmt.Println(line)
		outMu.Unlock()
	}

	// Forward live flowd events to stdout with automatic reconnect and UI resync.
	go func() {
		var lastSeq int64 = -1
		connectedOnce := false
		for {
			if ctx.Err() != nil {
				return
			}
			conn, err := client.OpenSubscribe(*wfFilter, lastSeq)
			if err != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(1500 * time.Millisecond):
					continue
				}
			}
			if connectedOnce {
				writeLine(`{"type":"resync"}`)
			}
			connectedOnce = true

			sc := bufio.NewScanner(conn)
			sc.Buffer(make([]byte, 16*1024), 1024*1024)
			for sc.Scan() {
				raw := sc.Text()
				var meta struct {
					Seq int64 `json:"seq"`
				}
				if json.Unmarshal([]byte(raw), &meta) == nil && meta.Seq > lastSeq {
					lastSeq = meta.Seq
				}
				writeLine(`{"type":"event","data":` + raw + `}`)
			}
			_ = conn.Close()

			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Second):
			}
		}
	}()

	// Accept RPC requests on stdin
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 16*1024), 1024*1024)
	for sc.Scan() {
		var req protocol.RPCRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		var res json.RawMessage
		var callErr error

		if strings.HasPrefix(req.Method, "desktop.") {
			res, callErr = handleDesktopBridgeRPC(mgr, client, *sock, req.Method, req.Params)
		} else {
			callErr = client.Call(req.Method, req.Params, &res)
		}

		resp := protocol.RPCResponse{ID: req.ID, OK: callErr == nil, Result: res}
		if callErr != nil {
			resp.Error = callErr.Error()
		}
		b, _ := json.Marshal(resp)
		writeLine(`{"type":"rpc","data":` + string(b) + `}`)
	}
}

func handleDesktopBridgeRPC(mgr *desktop.Manager, client *ipc.Client, sockPath, method string, params json.RawMessage) (json.RawMessage, error) {
	if method == "desktop.connections" {
		conns, err := desktop.ListConnections()
		if err != nil {
			return nil, err
		}
		return json.Marshal(conns)
	}
	if method == "desktop.ping" {
		info, err := desktop.PingSockWithClient(client)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{
			"latency_ms":      info.LatencyMS,
			"host":            info.Host,
			"default_workdir": info.DefaultWorkdir,
			"sock":            sockPath,
		})
	}
	if mgr == nil {
		return nil, fmt.Errorf("desktop integration unavailable (start bridge with --desktop inside Hyprland)")
	}

	switch method {
	case "desktop.open_task":
		var p struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		rec, err := mgr.OpenOrFocusTask(p.TaskID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(rec)

	case "desktop.open_master":
		var p struct {
			WfID    string `json:"wf_id"`
			Adapter string `json:"adapter"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		rec, err := mgr.OpenOrFocusMaster(p.WfID, p.Adapter)
		if err != nil {
			return nil, err
		}
		return json.Marshal(rec)

	case "desktop.close_view":
		var p struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return json.RawMessage(`{"ok":true}`), mgr.CloseView(p.TaskID)

	case "desktop.close_views":
		var p struct {
			WfID string `json:"wf_id"`
		}
		_ = json.Unmarshal(params, &p)
		n, err := mgr.CloseAllViews(p.WfID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]int{"closed": n})

	case "desktop.list_views":
		return json.Marshal(mgr.ListViews())

	case "desktop.jump_gate":
		msg, err := mgr.JumpToGate()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"message": msg})

	case "desktop.toggle_ui":
		state, err := mgr.ToggleOrchestrator()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"state": state})

	default:
		return nil, fmt.Errorf("unknown desktop rpc method %q", method)
	}
}

// cmdConnect manages single-tunnel OpenSSH Unix Socket forwarding for cross-device takeover.
func cmdConnect(args []string) {
	fs := flag.NewFlagSet("connect", flag.ExitOnError)
	remoteSock := fs.String("remote-sock", "~/.local/run/flowd/control.sock", "remote flowd control.sock path")
	localSock := fs.String("local-sock", "", "local forwarded socket path")
	reconnect := fs.Bool("reconnect", true, "auto-reconnect if SSH tunnel drops")
	withDesktop := fs.Bool("desktop", false, "also run local Hyprland + Kitty desktop coordinator against this tunnel")
	listOnly := fs.Bool("list", false, "list active SSH takeover connections with live RTT")
	_ = fs.Parse(args)

	if *listOnly {
		conns, err := desktop.ListConnections()
		if err != nil {
			fatal(err)
		}
		printJSON(conns)
		return
	}

	if fs.NArg() < 1 {
		fatal(fmt.Errorf("usage: flow connect <ssh-host | --list> [--desktop] [--reconnect=true]"))
	}
	host := fs.Arg(0)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	var desktopStarted bool
	err := desktop.RunTakeoverTunnel(ctx, desktop.TunnelConfig{
		Host:       host,
		RemoteSock: *remoteSock,
		LocalSock:  *localSock,
		Reconnect:  *reconnect,
		OnReady: func(meta desktop.ConnectionMeta) {
			fmt.Fprintf(os.Stderr, "[flow connect] connected to %s (RTT %dms)\n", meta.Host, meta.LatencyMS)
			fmt.Fprintf(os.Stderr, "[flow connect] local sock: %s -> %s:%s\n", meta.LocalSock, meta.Host, meta.RemoteSock)
			fmt.Fprintf(os.Stderr, "[flow connect] export FLOW_SOCK=%s\n", meta.LocalSock)
			if *withDesktop && !desktopStarted {
				desktopStarted = true
				if hypr, herr := desktop.DiscoverHyprland(); herr == nil {
					mgr := desktop.NewManager(desktop.ManagerConfig{
						Hyprland:     hypr,
						ControlSock:  meta.LocalSock,
						EnableNotify: true,
					})
					fmt.Fprintf(os.Stderr, "[flow connect] started Hyprland + Kitty desktop coordinator for %s\n", meta.Host)
					go func() { _ = mgr.Watch(ctx) }()
				}
			}
		},
	})
	if err != nil && err != context.Canceled {
		fatal(err)
	}
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	os.Exit(1)
}
