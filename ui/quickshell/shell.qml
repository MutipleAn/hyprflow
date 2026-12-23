import QtQuick
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import "theme.js" as Theme

ShellRoot {
    id: root

    Bridge {
        id: bridge
        onToast: (level, msg) => {
            toastBar.level = level;
            toastBar.message = msg;
            toastBar.visible = true;
            toastTimer.restart();
        }
    }

    // Unified Quickshell IPC target: `qs ipc -p ~/.config/quickshell/hyprflow call flow <fn>`
    IpcHandler {
        target: "flow"

        function toggle(): string {
            bridge.toggleUI();
            return "toggled";
        }

        function openWorkflow(wfId: string): void {
            bridge.selectWorkflow(wfId);
        }

        function connectSock(sockPath: string, hostLabel: string): void {
            bridge.switchHost(sockPath, hostLabel);
        }

        function openMaster(): void {
            bridge.openMaster("");
        }

        function jumpGate(): void {
            bridge.jumpGate();
        }

        function refresh(): void {
            bridge.refreshAll();
        }
    }

    // Standard xdg-toplevel FloatingWindow: obeys Hyprland tiling, dragging, workspaces & windowrules
    FloatingWindow {
        id: radarWindow
        visible: true
        onVisibleChanged: if (!visible) Qt.quit()
        implicitWidth: 760
        implicitHeight: 820
        minimumSize: Qt.size(520, 480)
        color: Theme.crust
        title: {
            var wf = (bridge.wfState && bridge.wfState.workflow) ? bridge.wfState.workflow.display_name : "idle";
            return "hyprflow — " + wf + " (" + bridge.hostLabel + ")";
        }

        // Inline rename state (bottom footer turns into input bar when active)
        property string renameTargetType: "" // "" | "workflow" | "task"
        property string renameTargetId: ""

        function beginRename(targetType, targetId, currentName) {
            renameTargetType = targetType;
            renameTargetId = targetId;
            renameInput.text = currentName || "";
            renameInput.forceActiveFocus();
            renameInput.selectAll();
        }

        function cancelRename() {
            renameInput.focus = false;
            renameTargetType = "";
            renameTargetId = "";
            keyScope.forceActiveFocus();
        }

        function commitRename() {
            var val = renameInput.text.trim();
            if (val.length > 0) {
                if (renameTargetType === "workflow") {
                    bridge.renameWorkflow(renameTargetId, val);
                } else if (renameTargetType === "task") {
                    bridge.renameTask(renameTargetId, val);
                }
            }
            cancelRename();
        }

        function selectedTaskObj() {
            var tid = dagCanvas.selectedTaskId;
            for (var i = 0; i < bridge.tasks.length; i++) {
                if (bridge.tasks[i].id === tid) return bridge.tasks[i];
            }
            return null;
        }

        FocusScope {
            id: keyScope
            anchors.fill: parent
            focus: true

            Keys.onPressed: event => {
                // Defer keys when any modal or inline rename input is active
                if (palette.visible || gateDialog.visible || radarWindow.renameTargetType !== "") {
                    return;
                }

                // Ctrl+K -> Fuzzy Workflow Switcher
                if ((event.modifiers & Qt.ControlModifier) && event.key === Qt.Key_K) {
                    palette.open("workflows");
                    event.accepted = true;
                    return;
                }
                // Ctrl+H -> Host / SSH Takeover Switcher
                if ((event.modifiers & Qt.ControlModifier) && event.key === Qt.Key_H) {
                    palette.open("hosts");
                    event.accepted = true;
                    return;
                }

                switch (event.key) {
                case Qt.Key_J:
                case Qt.Key_Down:
                    dagCanvas.navigate("down");
                    event.accepted = true;
                    break;
                case Qt.Key_K:
                case Qt.Key_Up:
                    dagCanvas.navigate("up");
                    event.accepted = true;
                    break;
                case Qt.Key_H:
                case Qt.Key_Left:
                    dagCanvas.navigate("left");
                    event.accepted = true;
                    break;
                case Qt.Key_L:
                case Qt.Key_Right:
                    dagCanvas.navigate("right");
                    event.accepted = true;
                    break;
                case Qt.Key_Return:
                case Qt.Key_Enter:
                    if (dagCanvas.selectedTaskId) {
                        var st = radarWindow.selectedTaskObj();
                        if (st && st.kind === "gate") {
                            if (st.status === "gate_pending") {
                                bridge.resolveGate(st.id, "approve", "", "");
                            }
                        } else {
                            bridge.openTask(dagCanvas.selectedTaskId);
                        }
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_C:
                    bridge.openMaster("");
                    event.accepted = true;
                    break;
                case Qt.Key_A:
                    var aTask = radarWindow.selectedTaskObj();
                    if (aTask && (aTask.status === "gate_pending" || aTask.status === "waiting_input")) {
                        bridge.resolveGate(aTask.id, "approve", "", "");
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_X:
                    var xTask = radarWindow.selectedTaskObj();
                    if (xTask && (xTask.status === "gate_pending" || xTask.status === "waiting_input")) {
                        gateDialog.open(xTask.id, xTask.display_name, bridge.tasks);
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_D:
                    var dTask = radarWindow.selectedTaskObj();
                    if (dTask && dTask.kind !== "gate") {
                        bridge.dispatchTask(dTask.id);
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_R:
                    if (event.modifiers & Qt.ShiftModifier) {
                        if (bridge.wfState && bridge.wfState.workflow) {
                            radarWindow.beginRename("workflow", bridge.wfState.workflow.id, bridge.wfState.workflow.display_name);
                        }
                    } else {
                        var rTask = radarWindow.selectedTaskObj();
                        if (rTask) {
                            radarWindow.beginRename("task", rTask.id, rTask.display_name);
                        }
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_F2:
                    var f2Task = radarWindow.selectedTaskObj();
                    if (f2Task) {
                        radarWindow.beginRename("task", f2Task.id, f2Task.display_name);
                    }
                    event.accepted = true;
                    break;
                case Qt.Key_G:
                    bridge.jumpGate();
                    event.accepted = true;
                    break;
                case Qt.Key_F:
                    dagCanvas.toggleFit();
                    event.accepted = true;
                    break;
                case Qt.Key_Plus:
                case Qt.Key_Equal:
                    dagCanvas.zoomBy(0.1);
                    event.accepted = true;
                    break;
                case Qt.Key_Minus:
                    dagCanvas.zoomBy(-0.1);
                    event.accepted = true;
                    break;
                case Qt.Key_0:
                    dagCanvas.resetZoom();
                    event.accepted = true;
                    break;
                }
            }

            ColumnLayout {
                anchors.fill: parent
                spacing: 0

                // 1. Embedded Header Bar (No OS top bar, no left workflow sidebar)
                HeaderBar {
                    Layout.fillWidth: true
                    bridge: bridge
                    onOpenWorkflowPalette: palette.open("workflows")
                    onOpenHostPalette: palette.open("hosts")
                    onStartRenameWorkflow: {
                        if (bridge.wfState && bridge.wfState.workflow) {
                            radarWindow.beginRename("workflow", bridge.wfState.workflow.id, bridge.wfState.workflow.display_name);
                        }
                    }
                    onOpenMasterRequested: bridge.openMaster("")
                    onCloseAllViewsRequested: bridge.closeAllViews(false)
                }

                // 2. Pure DAG Radar Canvas
                DagCanvas {
                    id: dagCanvas
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    tasks: bridge.tasks
                    edges: bridge.edges
                    openViewMap: bridge.openViewMap

                    onTaskOpenRequested: tid => {
                        for (var i = 0; i < bridge.tasks.length; i++) {
                            if (bridge.tasks[i].id === tid && bridge.tasks[i].kind === "gate") {
                                if (bridge.tasks[i].status === "gate_pending") {
                                    bridge.resolveGate(tid, "approve", "", "");
                                } else {
                                    toastBar.level = "warn";
                                    toastBar.message = "Gate node has no terminal; waiting for upstream tasks";
                                    toastBar.visible = true;
                                    toastTimer.restart();
                                }
                                return;
                            }
                        }
                        bridge.openTask(tid);
                    }
                    onTaskDispatchRequested: tid => bridge.dispatchTask(tid)
                    onTaskRenameRequested: tid => {
                        for (var i = 0; i < bridge.tasks.length; i++) {
                            if (bridge.tasks[i].id === tid) {
                                radarWindow.beginRename("task", tid, bridge.tasks[i].display_name);
                                break;
                            }
                        }
                    }
                    onGateApproveRequested: tid => bridge.resolveGate(tid, "approve", "", "")
                    onGateRejectRequested: tid => {
                        for (var i = 0; i < bridge.tasks.length; i++) {
                            if (bridge.tasks[i].id === tid) {
                                gateDialog.open(tid, bridge.tasks[i].display_name, bridge.tasks);
                                break;
                            }
                        }
                    }
                    onOpenMasterRequested: bridge.openMaster("")
                }

                // 3. Compact Event Bus Ticker
                EventTicker {
                    Layout.fillWidth: true
                    events: bridge.events
                }

                // 4. Slim Vim-style Footer Bar (doubles as inline Rename bar)
                Rectangle {
                    Layout.fillWidth: true
                    implicitHeight: 30
                    color: Theme.crust

                    Rectangle {
                        anchors.left: parent.left
                        anchors.right: parent.right
                        anchors.top: parent.top
                        height: 1
                        color: Theme.surface0
                    }

                    // Normal shortcut hints
                    Text {
                        anchors.verticalCenter: parent.verticalCenter
                        anchors.left: parent.left
                        anchors.leftMargin: 12
                        anchors.right: parent.right
                        anchors.rightMargin: 12
                        visible: radarWindow.renameTargetType === ""
                        elide: Text.ElideRight
                        text: ": j/k/h/l select · Enter attach · c master · a/x gate · d run · f fit · +/- zoom · r/R rename · Ctrl+K wf"
                        color: Theme.overlay1
                        font.family: Theme.monoFont
                        font.pixelSize: 10
                    }

                    // Inline Rename bar
                    RowLayout {
                        anchors.fill: parent
                        anchors.leftMargin: 12
                        anchors.rightMargin: 12
                        spacing: 8
                        visible: radarWindow.renameTargetType !== ""

                        Text {
                            text: ":rename " + radarWindow.renameTargetType + " >"
                            color: Theme.lavender
                            font.family: Theme.monoFont
                            font.pixelSize: 11
                            font.bold: true
                        }

                        TextInput {
                            id: renameInput
                            enabled: radarWindow.renameTargetType !== ""
                            Layout.fillWidth: true
                            color: Theme.text
                            selectionColor: Theme.surface2
                            font.family: Theme.monoFont
                            font.pixelSize: 11
                            clip: true

                            Keys.onReturnPressed: radarWindow.commitRename()
                            Keys.onEscapePressed: radarWindow.cancelRename()
                        }

                        Text {
                            text: "[Enter] save · [Esc] cancel"
                            color: Theme.overlay1
                            font.family: Theme.monoFont
                            font.pixelSize: 10
                        }
                    }
                }
            }

            // Ephemeral toast banner (top-right inside radar)
            Rectangle {
                id: toastBar
                visible: false
                property string level: "info"
                property string message: ""

                anchors.top: parent.top
                anchors.topMargin: 50
                anchors.right: parent.right
                anchors.rightMargin: 14
                width: Math.min(parent.width - 28, toastTxt.implicitWidth + 24)
                height: 28
                radius: 6
                z: 40
                color: Theme.base
                border.width: 1
                border.color: level === "error" ? Theme.red : (level === "warn" ? Theme.amber : Theme.cyan)

                Text {
                    id: toastTxt
                    anchors.centerIn: parent
                    text: toastBar.message
                    color: Theme.text
                    font.family: Theme.monoFont
                    font.pixelSize: 11
                }
            }

            Timer {
                id: toastTimer
                interval: 3200
                repeat: false
                onTriggered: toastBar.visible = false
            }

            // Ctrl+K Workflow & SSH Host Command Palette
            CommandPalette {
                id: palette
                anchors.fill: parent
                bridge: bridge
                onClosed: keyScope.forceActiveFocus()
            }

            // Gate Rejection Feedback Modal
            GateDialog {
                id: gateDialog
                anchors.fill: parent
                onSubmitted: (tid, fb, loopTo) => bridge.resolveGate(tid, "reject", fb, loopTo)
                onClosed: keyScope.forceActiveFocus()
            }
        }
    }
}
