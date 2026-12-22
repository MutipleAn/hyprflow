import QtQuick
import QtQuick.Controls
import "theme.js" as Theme
import "dagLayout.js" as DagLayout

Rectangle {
    id: root
    color: Theme.crust
    clip: true

    property var tasks: []
    property var edges: []
    property var openViewMap: ({})
    property string selectedTaskId: ""
    property var layoutData: ({ nodes: [], edges: [], width: 640, height: 320 })

    signal taskSelected(string taskId)
    signal taskOpenRequested(string taskId)
    signal taskRenameRequested(string taskId)
    signal taskDispatchRequested(string taskId)
    signal gateApproveRequested(string taskId)
    signal gateRejectRequested(string taskId)
    signal openMasterRequested()

    function recompute() {
        layoutData = DagLayout.computeLayout(tasks, edges, Math.max(width - 8, 560));
        // Auto-select first worker node if selection is missing or deleted
        var found = false;
        for (var i = 0; i < layoutData.nodes.length; i++) {
            if (layoutData.nodes[i].id === selectedTaskId) {
                found = true;
                break;
            }
        }
        if (!found && layoutData.nodes.length > 0) {
            selectedTaskId = layoutData.nodes[0].id;
            taskSelected(selectedTaskId);
        }
        edgeCanvas.requestPaint();
        Qt.callLater(ensureSelectedVisible);
    }

    function ensureSelectedVisible() {
        if (!selectedTaskId || !layoutData || !layoutData.nodes) return;
        var node = null;
        for (var i = 0; i < layoutData.nodes.length; i++) {
            if (layoutData.nodes[i].id === selectedTaskId) {
                node = layoutData.nodes[i];
                break;
            }
        }
        if (!node || flick.width <= 0 || flick.height <= 0) return;

        var margin = 28;
        var maxX = Math.max(0, flick.contentWidth - flick.width);
        var maxY = Math.max(0, flick.contentHeight - flick.height);

        if (node.y - margin < flick.contentY) {
            flick.contentY = Math.max(0, node.y - margin);
        } else if (node.y + node.h + margin > flick.contentY + flick.height) {
            flick.contentY = Math.min(maxY, node.y + node.h + margin - flick.height);
        }

        if (node.x - margin < flick.contentX) {
            flick.contentX = Math.max(0, node.x - margin);
        } else if (node.x + node.w + margin > flick.contentX + flick.width) {
            flick.contentX = Math.min(maxX, node.x + node.w + margin - flick.width);
        }
    }

    function navigate(dir) {
        var nextId = DagLayout.moveSelection(layoutData.nodes, selectedTaskId, dir);
        if (nextId && nextId !== selectedTaskId) {
            selectedTaskId = nextId;
            taskSelected(nextId);
        }
        ensureSelectedVisible();
    }

    onTasksChanged: recompute()
    onEdgesChanged: recompute()
    onWidthChanged: recompute()
    onHeightChanged: Qt.callLater(ensureSelectedVisible)
    onSelectedTaskIdChanged: Qt.callLater(ensureSelectedVisible)

    // Subtle dark blueprint grid background
    Canvas {
        id: gridBg
        anchors.fill: parent
        onPaint: {
            var ctx = getContext("2d");
            ctx.clearRect(0, 0, width, height);
            ctx.strokeStyle = "rgba(69, 71, 90, 0.22)";
            ctx.lineWidth = 1;
            var step = 28;
            for (var x = 0; x < width; x += step) {
                ctx.beginPath();
                ctx.moveTo(x + 0.5, 0);
                ctx.lineTo(x + 0.5, height);
                ctx.stroke();
            }
            for (var y = 0; y < height; y += step) {
                ctx.beginPath();
                ctx.moveTo(0, y + 0.5);
                ctx.lineTo(width, y + 0.5);
                ctx.stroke();
            }
        }
    }

    // Empty state guidance (press `c` to call Master Agent to build DAG dynamically)
    Column {
        anchors.centerIn: parent
        spacing: 10
        visible: layoutData.nodes.length === 0

        Text {
            anchors.horizontalCenter: parent.horizontalCenter
            text: "No tasks in this workflow yet"
            color: Theme.subtext0
            font.family: Theme.monoFont
            font.pixelSize: 14
            font.bold: true
        }

        Text {
            anchors.horizontalCenter: parent.horizontalCenter
            text: "Press [c] to summon Master Agent (MCP) or load a YAML template"
            color: Theme.overlay1
            font.family: Theme.monoFont
            font.pixelSize: 11
        }

        Rectangle {
            anchors.horizontalCenter: parent.horizontalCenter
            width: emptyBtnTxt.implicitWidth + 24
            height: 30
            radius: 6
            color: emptyMouse.containsMouse ? "#38342a" : Theme.base
            border.width: 1
            border.color: Theme.gold

            Text {
                id: emptyBtnTxt
                anchors.centerIn: parent
                text: "★ Summon Master Agent (c)"
                color: Theme.gold
                font.family: Theme.monoFont
                font.pixelSize: 11
                font.bold: true
            }

            MouseArea {
                id: emptyMouse
                anchors.fill: parent
                hoverEnabled: true
                cursorShape: Qt.PointingHandCursor
                onClicked: root.openMasterRequested()
            }
        }
    }

    Flickable {
        id: flick
        anchors.fill: parent
        visible: layoutData.nodes.length > 0
        contentWidth: Math.max(width, layoutData.width)
        contentHeight: Math.max(height, layoutData.height)
        boundsBehavior: Flickable.StopAtBounds

        ScrollBar.vertical: ScrollBar {
            policy: ScrollBar.AsNeeded
        }
        ScrollBar.horizontal: ScrollBar {
            policy: ScrollBar.AsNeeded
        }

        Item {
            width: flick.contentWidth
            height: flick.contentHeight

            // Directed edges + curved bounded on_reject loop arrows
            Canvas {
                id: edgeCanvas
                anchors.fill: parent

                onPaint: {
                    var ctx = getContext("2d");
                    ctx.clearRect(0, 0, width, height);

                    var list = root.layoutData.edges || [];
                    for (var i = 0; i < list.length; i++) {
                        var ed = list[i];
                        var src = ed.from;
                        var dst = ed.to;

                        ctx.save();
                        if (ed.isBack) {
                            // Draw right-side sweeping dashed back-edge for on_reject loops
                            var sx = src.x + src.w;
                            var sy = src.y + src.h / 2;
                            var tx = dst.x + dst.w;
                            var ty = dst.y + dst.h / 2;
                            var ctrlX = Math.max(sx, tx) + 54;

                            ctx.strokeStyle = Theme.amber;
                            ctx.lineWidth = 1.6;
                            ctx.setLineDash([5, 4]);
                            ctx.beginPath();
                            ctx.moveTo(sx, sy);
                            ctx.bezierCurveTo(ctrlX, sy, ctrlX, ty, tx + 6, ty);
                            ctx.stroke();

                            // Arrowhead pointing left into target card
                            ctx.setLineDash([]);
                            ctx.fillStyle = Theme.amber;
                            ctx.beginPath();
                            ctx.moveTo(tx + 2, ty);
                            ctx.lineTo(tx + 10, ty - 4);
                            ctx.lineTo(tx + 10, ty + 4);
                            ctx.closePath();
                            ctx.fill();

                            // Loop counter pill label
                            if (ed.maxLoops > 0) {
                                var lx = ctrlX - 10;
                                var ly = (sy + ty) / 2;
                                var lbl = "reject " + ed.loopCount + "/" + ed.maxLoops;
                                ctx.font = "10px monospace";
                                var tw = ctx.measureText(lbl).width + 10;
                                ctx.fillStyle = Theme.mantle;
                                ctx.fillRect(lx - tw / 2, ly - 9, tw, 18);
                                ctx.strokeStyle = Theme.amber;
                                ctx.lineWidth = 1;
                                ctx.strokeRect(lx - tw / 2, ly - 9, tw, 18);
                                ctx.fillStyle = Theme.amber;
                                ctx.fillText(lbl, lx - tw / 2 + 5, ly + 3);
                            }
                        } else {
                            // Smooth vertical cubic bezier forward edge
                            var fx = src.x + src.w / 2;
                            var fy = src.y + src.h;
                            var dx = dst.x + dst.w / 2;
                            var dy = dst.y;
                            var midY = (fy + dy) / 2;

                            var strokeCol = src.task.status === "done" ? Theme.cyan : Theme.surface2;
                            ctx.strokeStyle = strokeCol;
                            ctx.lineWidth = 1.7;
                            ctx.beginPath();
                            ctx.moveTo(fx, fy);
                            ctx.bezierCurveTo(fx, midY, dx, midY, dx, dy - 6);
                            ctx.stroke();

                            // Arrowhead pointing down into target card
                            ctx.fillStyle = strokeCol;
                            ctx.beginPath();
                            ctx.moveTo(dx, dy - 1);
                            ctx.lineTo(dx - 4.5, dy - 8.5);
                            ctx.lineTo(dx + 4.5, dy - 8.5);
                            ctx.closePath();
                            ctx.fill();
                        }
                        ctx.restore();
                    }
                }
            }

            // Node cards positioned from computed layout
            Repeater {
                model: root.layoutData.nodes
                delegate: NodeCard {
                    required property var modelData
                    x: modelData.x
                    y: modelData.y
                    width: modelData.w
                    height: modelData.h
                    task: modelData.task
                    selected: modelData.id === root.selectedTaskId
                    isOpen: !!root.openViewMap[modelData.id]

                    onClicked: tid => {
                        root.selectedTaskId = tid;
                        root.taskSelected(tid);
                    }
                    onOpenRequested: tid => root.taskOpenRequested(tid)
                    onRenameRequested: tid => root.taskRenameRequested(tid)
                    onDispatchRequested: tid => root.taskDispatchRequested(tid)
                    onApproveGateRequested: tid => root.gateApproveRequested(tid)
                    onRejectGateRequested: tid => root.gateRejectRequested(tid)
                }
            }
        }
    }
}
