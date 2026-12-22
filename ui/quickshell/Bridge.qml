import QtQuick
import Quickshell
import Quickshell.Io

Item {
    id: root
    visible: false

    property string flowBin: Quickshell.env("FLOW_BIN") || "flow"
    property string sockPath: Quickshell.env("FLOW_SOCK") || ""
    property string hostLabel: Quickshell.env("FLOW_HOST_LABEL") || "LOCAL"
    property string initialWfId: Quickshell.env("FLOW_INIT_WF") || ""

    property bool connected: false
    property int latencyMs: 0
    property string defaultWorkdir: ""
    property string lastError: ""

    property var workflows: []
    property string currentWfId: ""
    property var wfState: ({})
    property var tasks: []
    property var edges: []
    property var artifacts: []
    property var decisions: []
    property var events: []
    property var openViews: []
    property var openViewMap: ({})
    property var connections: []

    // Derived metrics for embedded header bar
    property int workerTotal: 0
    property int workerDone: 0
    property int pendingGateCount: 0
    property bool masterOpen: false
    property string masterTaskId: ""

    property int _nextRpcId: 1
    property var _pendingCallbacks: ({})
    property int _stateReqSeq: 0
    property int _pollTick: 0

    signal toast(string level, string message)

    function _buildBridgeCmd() {
        var cmd = [flowBin, "bridge", "--stdio", "--desktop"];
        if (sockPath && sockPath.length > 0) {
            cmd.push("--sock", sockPath);
        }
        return cmd;
    }

    function sendRPC(method, params, cb) {
        if (!bridgeProc.running) {
            if (cb) cb(false, null, "bridge disconnected");
            return;
        }
        var id = "r" + (_nextRpcId++);
        if (cb) {
            _pendingCallbacks[id] = cb;
        }
        var payload = { id: id, method: method };
        if (params !== undefined && params !== null) {
            payload.params = params;
        }
        bridgeProc.write(JSON.stringify(payload) + "\n");
    }

    function refreshAll() {
        refreshWorkflows();
        refreshViews();
        refreshConnections();
        measurePing();
    }

    function refreshWorkflows() {
        sendRPC("workflow.list", null, function(ok, res, err) {
            if (!ok) {
                lastError = err || "failed to list workflows";
                return;
            }
            workflows = res || [];
            if (currentWfId === "") {
                if (initialWfId !== "") {
                    currentWfId = initialWfId;
                    initialWfId = "";
                } else if (workflows.length > 0) {
                    currentWfId = workflows[0].id;
                }
            }
            if (currentWfId !== "") {
                refreshState(currentWfId);
            } else {
                _applyEmptyState();
            }
        });
    }

    function scheduleRefreshState() {
        if (currentWfId !== "") {
            stateRefreshTimer.restart();
        }
    }

    function refreshState(wfId) {
        if (!wfId) return;
        var seq = ++_stateReqSeq;
        sendRPC("workflow.state", { wf_id: wfId, recent_events: 25 }, function(ok, res, err) {
            if (seq !== _stateReqSeq || wfId !== currentWfId) {
                return;
            }
            if (!ok || !res) {
                lastError = err || "failed to load workflow state";
                return;
            }
            lastError = "";
            wfState = res;
            tasks = res.tasks || [];
            edges = res.edges || [];
            artifacts = res.artifacts || [];
            decisions = res.decisions || [];
            events = res.recent_events || [];
            masterTaskId = (res.workflow && res.workflow.master_task_id) ? res.workflow.master_task_id : "";
            _recomputeCounters();
        });
    }

    function refreshViews() {
        sendRPC("desktop.list_views", null, function(ok, res) {
            if (!ok) return;
            openViews = res || [];
            var map = {};
            for (var i = 0; i < openViews.length; i++) {
                map[openViews[i].task_id] = openViews[i];
            }
            openViewMap = map;
            _recomputeCounters();
        });
    }

    function refreshConnections() {
        sendRPC("desktop.connections", null, function(ok, res) {
            if (ok) {
                connections = res || [];
            }
        });
    }

    function measurePing() {
        sendRPC("desktop.ping", null, function(ok, res) {
            if (ok && res) {
                connected = true;
                latencyMs = res.latency_ms || 1;
                if (res.default_workdir !== undefined) {
                    defaultWorkdir = res.default_workdir || "";
                }
            }
        });
    }

    function selectWorkflow(wfId) {
        if (!wfId) return;
        currentWfId = wfId;
        refreshState(wfId);
        refreshViews();
    }

    function switchHost(newSock, newLabel) {
        sockPath = newSock || "";
        hostLabel = newLabel || "LOCAL";
        currentWfId = "";
        defaultWorkdir = "";
        _applyEmptyState();
        connected = false;
        bridgeProc.running = false;
        restartTimer.restart();
    }

    function createWorkflow(name, workdir) {
        sendRPC("workflow.create", { display_name: name, workdir: workdir || "" }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "create workflow failed");
                return;
            }
            toast("info", "Created workflow " + res.display_name);
            currentWfId = res.id;
            refreshWorkflows();
        });
    }

    function renameWorkflow(wfId, newName) {
        if (!wfId || !newName.trim()) return;
        sendRPC("workflow.rename", { wf_id: wfId, display_name: newName.trim() }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "rename failed");
                return;
            }
            refreshWorkflows();
        });
    }

    function renameTask(taskId, newName) {
        if (!taskId || !newName.trim()) return;
        sendRPC("task.rename", { task_id: taskId, display_name: newName.trim() }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "rename failed");
                return;
            }
            refreshState(currentWfId);
        });
    }

    function openTask(taskId) {
        if (!taskId) return;
        sendRPC("desktop.open_task", { task_id: taskId }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "failed to open task window");
                return;
            }
            refreshState(currentWfId);
            refreshViews();
        });
    }

    function openMaster(adapterOverride) {
        if (!currentWfId) {
            toast("warn", "No active workflow selected");
            return;
        }
        sendRPC("desktop.open_master", { wf_id: currentWfId, adapter: adapterOverride || "" }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "failed to open Master Agent");
                return;
            }
            refreshState(currentWfId);
            refreshViews();
        });
    }

    function closeAllViews(wfOnly) {
        var p = wfOnly && currentWfId ? { wf_id: currentWfId } : {};
        sendRPC("desktop.close_views", p, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "failed to close views");
                return;
            }
            toast("info", "Detached " + (res ? res.closed : 0) + " view(s)");
            refreshViews();
        });
    }

    function dispatchTask(taskId) {
        if (!taskId) return;
        sendRPC("task.dispatch", { task_id: taskId }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "dispatch failed");
                return;
            }
            refreshState(currentWfId);
        });
    }

    function controlTask(taskId, action) {
        if (!taskId) return;
        sendRPC("task.control", { task_id: taskId, action: action }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "control action failed");
                return;
            }
            refreshState(currentWfId);
        });
    }

    function resolveGate(taskId, decision, feedback, loopToTaskId) {
        if (!taskId) return;
        sendRPC("task.resolve_gate", {
            task_id: taskId,
            decision: decision,
            feedback: feedback || "",
            loop_to_task_id: loopToTaskId || ""
        }, function(ok, res, err) {
            if (!ok) {
                toast("error", err || "resolve gate failed");
                return;
            }
            toast("info", "Gate " + decision + "d");
            refreshState(currentWfId);
        });
    }

    function jumpGate() {
        sendRPC("desktop.jump_gate", null, function(ok, res, err) {
            if (!ok) {
                toast("warn", err || "no pending gates");
            }
        });
    }

    function toggleUI() {
        sendRPC("desktop.toggle_ui", null, null);
    }

    function _applyEmptyState() {
        wfState = {};
        tasks = [];
        edges = [];
        artifacts = [];
        decisions = [];
        events = [];
        masterTaskId = "";
        _recomputeCounters();
    }

    function _recomputeCounters() {
        var total = 0;
        var done = 0;
        var gates = 0;
        for (var i = 0; i < tasks.length; i++) {
            var t = tasks[i];
            if (t.kind === "master") continue;
            total++;
            if (t.status === "done") done++;
            if (t.status === "gate_pending" || t.status === "waiting_input") gates++;
        }
        workerTotal = total;
        workerDone = done;
        pendingGateCount = gates;
        masterOpen = masterTaskId !== "" && !!openViewMap[masterTaskId];
    }

    function _handleIncomingLine(line) {
        if (!line || !line.trim()) return;
        var msg;
        try {
            msg = JSON.parse(line);
        } catch (e) {
            return;
        }

        if (msg.type === "rpc" && msg.data) {
            var resp = msg.data;
            var cb = _pendingCallbacks[resp.id];
            if (cb) {
                delete _pendingCallbacks[resp.id];
                cb(resp.ok, resp.result, resp.error);
            }
            return;
        }

        if (msg.type === "resync") {
            refreshAll();
            return;
        }

        if (msg.type === "event" && msg.data) {
            var ev = msg.data;
            if (ev.wf_id === currentWfId) {
                var nextEvs = events.slice(-39);
                nextEvs.push(ev);
                events = nextEvs;
                scheduleRefreshState();
            }
            if (ev.event_type === "workflow.created" || ev.event_type === "rename" || ev.event_type === "workflow.done") {
                refreshWorkflows();
            }
            refreshViews();
        }
    }

    Process {
        id: bridgeProc
        stdinEnabled: true
        command: root._buildBridgeCmd()
        running: true

        stdout: SplitParser {
            onRead: data => root._handleIncomingLine(data)
        }

        stderr: SplitParser {
            onRead: data => {
                if (data && data.trim().length > 0) {
                    root.lastError = data.trim();
                }
            }
        }

        onRunningChanged: {
            if (running) {
                root.connected = true;
                initFetchTimer.restart();
            } else {
                root.connected = false;
                root._pendingCallbacks = {};
                restartTimer.restart();
            }
        }
    }

    Timer {
        id: initFetchTimer
        interval: 180
        repeat: false
        onTriggered: root.refreshAll()
    }

    Timer {
        id: restartTimer
        interval: 1500
        repeat: false
        onTriggered: {
            bridgeProc.command = root._buildBridgeCmd();
            bridgeProc.running = true;
        }
    }

    Timer {
        id: stateRefreshTimer
        interval: 120
        repeat: false
        onTriggered: {
            if (root.currentWfId !== "") {
                root.refreshState(root.currentWfId);
            }
        }
    }

    Timer {
        id: pollTimer
        interval: 5000
        repeat: true
        running: true
        onTriggered: {
            if (bridgeProc.running) {
                root._pollTick++;
                root.refreshViews();
                root.measurePing();
                if (root.currentWfId !== "" && (root._pollTick % 2) === 0) {
                    root.refreshState(root.currentWfId);
                }
            }
        }
    }
}
