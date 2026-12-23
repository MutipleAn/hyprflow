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

    // Zoom & Fit-to-View state (auto-fits wide multi-subtree DAGs down to minFitScale)
    property bool fitMode: true
    property real manualZoom: 1.0
    readonly property real minFitScale: 0.62
    readonly property real effectiveZoom: {
        if (!fitMode) return manualZoom;
        if (width <= 20 || height <= 20 || !layoutData || layoutData.width <= 0 || layoutData.height <= 0) return 1.0;
        var sx = (width - 8) / layoutData.width;
        var sy = (height - 8) / layoutData.height;
        return Math.max(minFitScale, Math.min(1.0, Math.min(sx, sy)));
    }

    signal taskSelected(string taskId)
    signal taskOpenRequested(string taskId)
    signal taskRenameRequested(string taskId)
    signal taskDispatchRequested(string taskId)
    signal gateApproveRequested(string taskId)
    signal gateRejectRequested(string taskId)
    signal openMasterRequested()

    function toggleFit() {
        if (fitMode) {
            fitMode = false;
            manualZoom = 1.0;
        } else {
            fitMode = true;
        }
        Qt.callLater(ensureSelectedVisible);
    }

    function zoomBy(delta) {
        if (fitMode) {
            manualZoom = effectiveZoom;
            fitMode = false;
        }
        manualZoom = Math.max(0.45, Math.min(1.6, Math.round((manualZoom + delta) * 20) / 20));
        Qt.callLater(ensureSelectedVisible);
    }

    function resetZoom() {
        fitMode = false;
        manualZoom = 1.0;
        Qt.callLater(ensureSelectedVisible);
    }

    function recompute() {
        layoutData = DagLayout.computeLayout(tasks, edges, Math.max(width - 8, 560));
        // Keep current selection if still present; otherwise focus active node (gate/running/failed/pending)
        var found = false;
        for (var i = 0; i < layoutData.nodes.length; i++) {
            if (layoutData.nodes[i].id === selectedTaskId) {
                found = true;
                break;
            }
        }
        if (!found && layoutData.nodes.length > 0) {
            selectedTaskId = DagLayout.pickDefaultTaskId(layoutData.nodes);
            taskSelected(selectedTaskId);
        }
        edgeCanvas.requestPaint();
        Qt.callLater(function() {
            edgeCanvas.requestPaint();
            ensureSelectedVisible();
        });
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

        var z = effectiveZoom;
        var nx = node.x * z;
        var ny = node.y * z;
        var nw = node.w * z;
        var nh = node.h * z;
        var margin = 28;
        var maxX = Math.max(0, flick.contentWidth - flick.width);
        var maxY = Math.max(0, flick.contentHeight - flick.height);

        if (ny - margin < flick.contentY) {
            flick.contentY = Math.max(0, ny - margin);
        } else if (ny + nh + margin > flick.contentY + flick.height) {
            flick.contentY = Math.min(maxY, ny + nh + margin - flick.height);
        }

        if (nx - margin < flick.contentX) {
            flick.contentX = Math.max(0, nx - margin);
        } else if (nx + nw + margin > flick.contentX + flick.width) {
            flick.contentX = Math.min(maxX, nx + nw + margin - flick.width);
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
        contentWidth: Math.max(width, Math.ceil(layoutData.width * root.effectiveZoom))
        contentHeight: Math.max(height, Math.ceil(layoutData.height * root.effectiveZoom))
        boundsBehavior: Flickable.StopAtBounds

        ScrollBar.vertical: ScrollBar {
            policy: ScrollBar.AsNeeded
        }
        ScrollBar.horizontal: ScrollBar {
            policy: ScrollBar.AsNeeded
        }

        // Ctrl + Wheel zoom support
        WheelHandler {
            acceptedModifiers: Qt.ControlModifier
            onWheel: event => {
                if (event.angleDelta.y > 0) root.zoomBy(0.1);
                else if (event.angleDelta.y < 0) root.zoomBy(-0.1);
            }
        }

        Item {
            id: stage
            width: layoutData.width
            height: layoutData.height
            x: Math.max(0, Math.round((flick.contentWidth - layoutData.width * root.effectiveZoom) / 2))
            y: 0

            transform: Scale {
                origin.x: 0
                origin.y: 0
                xScale: root.effectiveZoom
                yScale: root.effectiveZoom
            }

            // Directed edges + curved bounded on_reject loop arrows
            Canvas {
                id: edgeCanvas
                width: stage.width
                height: stage.height
                onWidthChanged: requestPaint()
                onHeightChanged: requestPaint()

                onPaint: {
                    var ctx = getContext("2d");
                    ctx.clearRect(0, 0, width, height);

                    var list = root.layoutData.edges || [];
                    for (var i = 0; i < list.length; i++) {
                        var ed = list[i];
                        var src = ed.from;
                        var dst = ed.to;

                        ctx.save();
                        if (ed.isBack && ed.style === "horiz_right") {
                            // Horizontal dashed amber arrow into a right-side reject handler (e.g. 3 -> 3d Debug)
                            var hx1 = src.x + src.w;
                            var hy = src.y + src.h / 2;
                            var hx2 = dst.x;
                            ctx.strokeStyle = Theme.amber;
                            ctx.lineWidth = 1.6;
                            ctx.setLineDash([5, 4]);
                            ctx.beginPath();
                            ctx.moveTo(hx1, hy);
                            ctx.lineTo(hx2 - 6, hy);
                            ctx.stroke();

                            ctx.setLineDash([]);
                            ctx.fillStyle = Theme.amber;
                            ctx.beginPath();
                            ctx.moveTo(hx2 - 1, hy);
                            ctx.lineTo(hx2 - 9, hy - 4);
                            ctx.lineTo(hx2 - 9, hy + 4);
                            ctx.closePath();
                            ctx.fill();

                            if (ed.maxLoops > 0) {
                                var hmx = (hx1 + hx2) / 2;
                                var hlbl = ed.loopCount + "/" + ed.maxLoops;
                                ctx.font = "10px monospace";
                                var htw = ctx.measureText(hlbl).width + 10;
                                ctx.fillStyle = Theme.mantle;
                                ctx.fillRect(hmx - htw / 2, hy - 22, htw, 16);
                                ctx.strokeStyle = Theme.amber;
                                ctx.lineWidth = 1;
                                ctx.strokeRect(hmx - htw / 2, hy - 22, htw, 16);
                                ctx.fillStyle = Theme.amber;
                                ctx.fillText(hlbl, hmx - htw / 2 + 5, hy - 11);
                            }
                        } else if (ed.isBack && ed.style === "fix_up_left") {
                            // Curved dashed green arrow from right-side Debug node up-left into Coding node (3d -> 2)
                            var fx1 = src.x + src.w / 2;
                            var fy1 = src.y;
                            var fx2 = dst.x + dst.w;
                            var fy2 = dst.y + dst.h / 2;
                            ctx.strokeStyle = Theme.green;
                            ctx.lineWidth = 1.7;
                            ctx.setLineDash([5, 4]);
                            ctx.beginPath();
                            ctx.moveTo(fx1, fy1);
                            ctx.bezierCurveTo(fx1, fy2, fx1, fy2, fx2 + 6, fy2);
                            ctx.stroke();

                            ctx.setLineDash([]);
                            ctx.fillStyle = Theme.green;
                            ctx.beginPath();
                            ctx.moveTo(fx2 + 2, fy2);
                            ctx.lineTo(fx2 + 10, fy2 - 4);
                            ctx.lineTo(fx2 + 10, fy2 + 4);
                            ctx.closePath();
                            ctx.fill();

                            var flbl = ed.maxLoops > 0 ? ("fix " + ed.loopCount + "/" + ed.maxLoops) : "fix";
                            var flx = fx1 - 32;
                            var fly = fy2;
                            ctx.font = "10px monospace";
                            var ftw = ctx.measureText(flbl).width + 10;
                            ctx.fillStyle = Theme.mantle;
                            ctx.fillRect(flx - ftw / 2, fly - 9, ftw, 18);
                            ctx.strokeStyle = Theme.green;
                            ctx.lineWidth = 1;
                            ctx.strokeRect(flx - ftw / 2, fly - 9, ftw, 18);
                            ctx.fillStyle = Theme.green;
                            ctx.fillText(flbl, flx - ftw / 2 + 5, fly + 3);
                        } else if (ed.isBack) {
                            var laneOffset = (ed.lane || 0) * 20;
                            var sweep = 42 + laneOffset;
                            var isLeft = ed.side === "left";
                            var sx = isLeft ? src.x : (src.x + src.w);
                            var sy = src.y + src.h / 2;
                            var tx = isLeft ? dst.x : (dst.x + dst.w);
                            var ty = dst.y + dst.h / 2;
                            var ctrlX = isLeft ? (Math.min(sx, tx) - sweep) : (Math.max(sx, tx) + sweep);
                            var backCol = ed.condition === "on_fix" ? Theme.green : Theme.amber;

                            ctx.strokeStyle = backCol;
                            ctx.lineWidth = 1.6;
                            ctx.setLineDash([5, 4]);
                            ctx.beginPath();
                            ctx.moveTo(sx, sy);
                            ctx.bezierCurveTo(ctrlX, sy, ctrlX, ty, isLeft ? (tx - 6) : (tx + 6), ty);
                            ctx.stroke();

                            // Arrowhead pointing into target card side
                            ctx.setLineDash([]);
                            ctx.fillStyle = backCol;
                            ctx.beginPath();
                            if (isLeft) {
                                ctx.moveTo(tx - 2, ty);
                                ctx.lineTo(tx - 10, ty - 4);
                                ctx.lineTo(tx - 10, ty + 4);
                            } else {
                                ctx.moveTo(tx + 2, ty);
                                ctx.lineTo(tx + 10, ty - 4);
                                ctx.lineTo(tx + 10, ty + 4);
                            }
                            ctx.closePath();
                            ctx.fill();

                            // Loop counter pill label tucked inside reserved corridor
                            if (ed.maxLoops > 0) {
                                var apexX = 0.25 * (sx + tx) / 2 + 0.75 * ctrlX;
                                var ly = (sy + ty) / 2;
                                var lbl = (ed.condition === "on_fix" ? "fix " : "") + ed.loopCount + "/" + ed.maxLoops;
                                ctx.font = "10px monospace";
                                var tw = ctx.measureText(lbl).width + 10;
                                ctx.fillStyle = Theme.mantle;
                                ctx.fillRect(apexX - tw / 2, ly - 9, tw, 18);
                                ctx.strokeStyle = backCol;
                                ctx.lineWidth = 1;
                                ctx.strokeRect(apexX - tw / 2, ly - 9, tw, 18);
                                ctx.fillStyle = backCol;
                                ctx.fillText(lbl, apexX - tw / 2 + 5, ly + 3);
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

    // Subtle Zoom / Fit-to-View pill (top-right corner)
    Rectangle {
        visible: layoutData.nodes.length > 0 && (Math.abs(root.effectiveZoom - 1.0) > 0.01 || !root.fitMode)
        anchors.top: parent.top
        anchors.topMargin: 10
        anchors.right: parent.right
        anchors.rightMargin: 12
        width: zoomPillTxt.implicitWidth + 16
        height: 22
        radius: 5
        z: 10
        color: zoomPillMouse.containsMouse ? Theme.surface0 : Qt.rgba(0.11, 0.11, 0.16, 0.88)
        border.width: 1
        border.color: root.fitMode ? Theme.cyan : Theme.surface2

        Text {
            id: zoomPillTxt
            anchors.centerIn: parent
            text: (root.fitMode ? "FIT " : "ZOOM ") + Math.round(root.effectiveZoom * 100) + "% [f]"
            color: root.fitMode ? Theme.cyan : Theme.subtext0
            font.family: Theme.monoFont
            font.pixelSize: 10
            font.bold: true
        }

        MouseArea {
            id: zoomPillMouse
            anchors.fill: parent
            hoverEnabled: true
            cursorShape: Qt.PointingHandCursor
            onClicked: root.toggleFit()
        }
    }
}
