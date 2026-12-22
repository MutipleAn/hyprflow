import QtQuick
import QtQuick.Layouts
import "theme.js" as Theme

Rectangle {
    id: root
    visible: false
    color: "#cc11111b"
    z: 50

    property var bridge
    property string mode: "workflows" // "workflows" | "hosts" | "create_workdir"
    property int highlightIndex: 0
    property string pendingWfName: ""
    property bool userMovedSelection: false

    signal closed()

    function open(initialMode) {
        mode = initialMode || "workflows";
        pendingWfName = "";
        userMovedSelection = false;
        queryInput.text = "";
        highlightIndex = 0;
        if (bridge) {
            bridge.refreshWorkflows();
            bridge.refreshConnections();
            bridge.measurePing();
        }
        visible = true;
        queryInput.forceActiveFocus();
    }

    function enterCreateWorkdir(wfName) {
        pendingWfName = wfName;
        mode = "create_workdir";
        userMovedSelection = false;
        highlightIndex = 0;
        queryInput.text = (bridge && bridge.defaultWorkdir) ? bridge.defaultWorkdir : "";
        queryInput.forceActiveFocus();
        queryInput.selectAll();
    }

    function backToWorkflows() {
        var name = pendingWfName;
        mode = "workflows";
        pendingWfName = "";
        userMovedSelection = false;
        highlightIndex = 0;
        queryInput.text = name;
        queryInput.forceActiveFocus();
    }

    function close() {
        queryInput.focus = false;
        visible = false;
        closed();
    }

    function filteredItems() {
        var q = (queryInput.text || "").trim().toLowerCase();
        var out = [];

        if (mode === "hosts") {
            out.push({
                kind: "host",
                title: "LOCAL",
                subtitle: "Local flowd (~/.local/run/flowd/control.sock)",
                sock: "",
                label: "LOCAL",
                badge: bridge && bridge.hostLabel === "LOCAL" ? "ACTIVE" : "",
                badgeColor: Theme.green
            });
            var conns = (bridge && bridge.connections) ? bridge.connections : [];
            for (var c = 0; c < conns.length; c++) {
                var cn = conns[c];
                var lbl = "SSH: " + cn.host;
                if (q && lbl.toLowerCase().indexOf(q) < 0) continue;
                out.push({
                    kind: "host",
                    title: lbl,
                    subtitle: cn.local_sock + " -> " + cn.remote_sock,
                    sock: cn.local_sock,
                    label: lbl,
                    badge: cn.connected ? (cn.latency_ms + "ms") : "OFFLINE",
                    badgeColor: cn.connected ? Theme.violet : Theme.red
                });
            }
            return out;
        }

        if (mode === "create_workdir") {
            var typed = (queryInput.text || "").trim();
            var defDir = (bridge && bridge.defaultWorkdir) ? bridge.defaultWorkdir : "";
            var hostName = (bridge && bridge.hostLabel) ? bridge.hostLabel : "LOCAL";
            var seen = {};
            var addDir = function(dir, title, subtitle, badge, badgeColor) {
                if (!dir || seen[dir]) return;
                seen[dir] = true;
                out.push({
                    kind: "pick_workdir",
                    title: title,
                    subtitle: subtitle,
                    workdir: dir,
                    badge: badge,
                    badgeColor: badgeColor
                });
            };

            if (typed.length > 0 && typed !== defDir) {
                addDir(typed, typed, "Use typed directory on " + hostName, "CUSTOM", Theme.cyan);
            }
            if (defDir.length > 0) {
                addDir(defDir, defDir, "Default workdir on " + hostName, "DEFAULT", Theme.green);
            }
            var hostWfs = (bridge && bridge.workflows) ? bridge.workflows : [];
            for (var j = 0; j < hostWfs.length; j++) {
                var wd = (hostWfs[j].workdir || "").trim();
                if (wd.length > 0) {
                    addDir(wd, wd, "Used by " + hostWfs[j].display_name + " on " + hostName, "RECENT", Theme.lavender);
                }
            }
            if (out.length === 0) {
                out.push({
                    kind: "pick_workdir",
                    title: "(Use " + hostName + " default directory)",
                    subtitle: "Let remote daemon choose its configured default_workdir / cwd",
                    workdir: "",
                    badge: "DEFAULT",
                    badgeColor: Theme.green
                });
            }
            return out;
        }

        var wfs = (bridge && bridge.workflows) ? bridge.workflows : [];
        for (var i = 0; i < wfs.length; i++) {
            var wf = wfs[i];
            if (q && wf.display_name.toLowerCase().indexOf(q) < 0 && wf.id.toLowerCase().indexOf(q) < 0) {
                continue;
            }
            var bColor = Theme.subtext0;
            if (wf.status === "waiting_gate") bColor = Theme.amber;
            else if (wf.status === "running") bColor = Theme.cyan;
            else if (wf.status === "done") bColor = Theme.green;
            else if (wf.status === "failed") bColor = Theme.red;

            out.push({
                kind: "workflow",
                id: wf.id,
                title: wf.display_name,
                subtitle: wf.id + " · " + wf.workdir,
                badge: (wf.status || "idle").toUpperCase(),
                badgeColor: bColor,
                isCurrent: bridge && bridge.currentWfId === wf.id
            });
        }

        // Allow creating a new blank workflow right from Ctrl+K
        if (q.length > 0) {
            var targetHost = (bridge && bridge.hostLabel) ? bridge.hostLabel : "LOCAL";
            var defHint = (bridge && bridge.defaultWorkdir) ? (" · default: " + bridge.defaultWorkdir) : "";
            out.push({
                kind: "create_wf",
                title: "+ Create workflow \"" + queryInput.text.trim() + "\"",
                subtitle: "Choose workdir on " + targetHost + defHint,
                newName: queryInput.text.trim(),
                badge: "NEW",
                badgeColor: Theme.lavender
            });
        }
        return out;
    }

    function activateItem(item) {
        if (!item || !bridge) return;
        if (item.kind === "workflow") {
            bridge.selectWorkflow(item.id);
            close();
        } else if (item.kind === "create_wf") {
            enterCreateWorkdir(item.newName);
        } else if (item.kind === "pick_workdir") {
            bridge.createWorkflow(pendingWfName, item.workdir || "");
            close();
        } else if (item.kind === "host") {
            bridge.switchHost(item.sock, item.label);
            close();
        }
    }

    MouseArea {
        anchors.fill: parent
        onClicked: root.close()
    }

    Rectangle {
        anchors.horizontalCenter: parent.horizontalCenter
        anchors.top: parent.top
        anchors.topMargin: 58
        width: Math.min(parent.width - 48, 520)
        height: Math.min(parent.height - 110, 390)
        radius: 10
        color: Theme.base
        border.width: 1.5
        border.color: Theme.lavender

        // Prevent clicks inside modal from closing backdrop
        MouseArea { anchors.fill: parent }

        ColumnLayout {
            anchors.fill: parent
            anchors.margins: 12
            spacing: 8

            // Tabs: Workflows | Hosts (SSH Takeover)
            RowLayout {
                Layout.fillWidth: true
                spacing: 8

                Rectangle {
                    implicitHeight: 24
                    implicitWidth: wfTabTxt.implicitWidth + 16
                    radius: 5
                    color: root.mode === "workflows" ? Theme.surface1 : Theme.mantle
                    border.width: 1
                    border.color: root.mode === "workflows" ? Theme.lavender : Theme.surface0

                    Text {
                        id: wfTabTxt
                        anchors.centerIn: parent
                        text: "Workflows"
                        color: root.mode === "workflows" ? Theme.lavender : Theme.subtext0
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                        font.bold: true
                    }
                    MouseArea {
                        anchors.fill: parent
                        cursorShape: Qt.PointingHandCursor
                        onClicked: { root.mode = "workflows"; root.highlightIndex = 0; queryInput.forceActiveFocus(); }
                    }
                }

                Rectangle {
                    implicitHeight: 24
                    implicitWidth: hostTabTxt.implicitWidth + 16
                    radius: 5
                    color: root.mode === "hosts" ? Theme.surface1 : Theme.mantle
                    border.width: 1
                    border.color: root.mode === "hosts" ? Theme.violet : Theme.surface0

                    Text {
                        id: hostTabTxt
                        anchors.centerIn: parent
                        text: "Hosts / SSH Takeover"
                        color: root.mode === "hosts" ? Theme.violet : Theme.subtext0
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                        font.bold: true
                    }
                    MouseArea {
                        anchors.fill: parent
                        cursorShape: Qt.PointingHandCursor
                        onClicked: { root.mode = "hosts"; root.highlightIndex = 0; queryInput.forceActiveFocus(); }
                    }
                }

                Item { Layout.fillWidth: true }

                Text {
                    text: root.mode === "create_workdir"
                          ? ("New \"" + root.pendingWfName + "\" · Esc back")
                          : "Tab switch · Esc close"
                    color: root.mode === "create_workdir" ? Theme.cyan : Theme.overlay1
                    font.family: Theme.monoFont
                    font.pixelSize: 10
                }
            }

            // Search / New Workflow input
            Rectangle {
                Layout.fillWidth: true
                implicitHeight: 34
                radius: 6
                color: Theme.mantle
                border.width: 1
                border.color: Theme.surface2

                TextInput {
                    id: queryInput
                    enabled: root.visible
                    anchors.fill: parent
                    anchors.leftMargin: 10
                    anchors.rightMargin: 10
                    verticalAlignment: Text.AlignVCenter
                    color: Theme.text
                    selectionColor: Theme.surface2
                    font.family: Theme.monoFont
                    font.pixelSize: 12
                    clip: true

                    Text {
                        anchors.verticalCenter: parent.verticalCenter
                        visible: !queryInput.text
                        text: root.mode === "workflows"
                              ? "Filter workflows or type new name to create..."
                              : (root.mode === "create_workdir"
                                 ? ("Workdir on " + ((bridge && bridge.hostLabel) ? bridge.hostLabel : "LOCAL") + " (leave empty for host default)...")
                                 : "Filter connected hosts...")
                        color: Theme.overlay0
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                    }

                    onTextChanged: {
                        root.highlightIndex = 0;
                        root.userMovedSelection = false;
                    }

                    Keys.onPressed: event => {
                        var items = root.filteredItems();
                        if (event.key === Qt.Key_Escape) {
                            if (root.mode === "create_workdir") {
                                root.backToWorkflows();
                            } else {
                                root.close();
                            }
                            event.accepted = true;
                        } else if (event.key === Qt.Key_Tab) {
                            if (root.mode === "create_workdir") {
                                if (items.length > 0) {
                                    root.highlightIndex = (root.highlightIndex + 1) % items.length;
                                    root.userMovedSelection = true;
                                    if (items[root.highlightIndex].workdir !== undefined) {
                                        queryInput.text = items[root.highlightIndex].workdir;
                                    }
                                }
                            } else {
                                root.mode = root.mode === "workflows" ? "hosts" : "workflows";
                                root.highlightIndex = 0;
                            }
                            event.accepted = true;
                        } else if (event.key === Qt.Key_Down || (event.key === Qt.Key_N && (event.modifiers & Qt.ControlModifier))) {
                            if (items.length > 0) {
                                root.highlightIndex = (root.highlightIndex + 1) % items.length;
                                root.userMovedSelection = true;
                            }
                            event.accepted = true;
                        } else if (event.key === Qt.Key_Up || (event.key === Qt.Key_P && (event.modifiers & Qt.ControlModifier))) {
                            if (items.length > 0) {
                                root.highlightIndex = (root.highlightIndex - 1 + items.length) % items.length;
                                root.userMovedSelection = true;
                            }
                            event.accepted = true;
                        } else if (event.key === Qt.Key_Return || event.key === Qt.Key_Enter) {
                            if (root.mode === "create_workdir") {
                                if (root.userMovedSelection && items.length > 0 && root.highlightIndex < items.length) {
                                    root.activateItem(items[root.highlightIndex]);
                                } else {
                                    bridge.createWorkflow(root.pendingWfName, (queryInput.text || "").trim());
                                    root.close();
                                }
                            } else if (items.length > 0 && root.highlightIndex < items.length) {
                                root.activateItem(items[root.highlightIndex]);
                            }
                            event.accepted = true;
                        }
                    }
                }
            }

            // Results list
            ListView {
                id: resList
                Layout.fillWidth: true
                Layout.fillHeight: true
                clip: true
                spacing: 4
                model: root.filteredItems()

                delegate: Rectangle {
                    required property var modelData
                    required property int index
                    width: resList.width
                    height: 46
                    radius: 6
                    color: index === root.highlightIndex ? Theme.surface0 : Theme.mantle
                    border.width: index === root.highlightIndex ? 1 : 0
                    border.color: Theme.lavender

                    RowLayout {
                        anchors.fill: parent
                        anchors.leftMargin: 10
                        anchors.rightMargin: 10
                        spacing: 8

                        ColumnLayout {
                            Layout.fillWidth: true
                            spacing: 2

                            Text {
                                Layout.fillWidth: true
                                text: (modelData.isCurrent ? "▸ " : "") + modelData.title
                                elide: Text.ElideRight
                                color: Theme.text
                                font.family: Theme.monoFont
                                font.pixelSize: 12
                                font.bold: true
                            }

                            Text {
                                Layout.fillWidth: true
                                text: modelData.subtitle || ""
                                elide: Text.ElideRight
                                color: Theme.overlay1
                                font.family: Theme.monoFont
                                font.pixelSize: 10
                            }
                        }

                        Rectangle {
                            visible: !!modelData.badge
                            implicitHeight: 18
                            implicitWidth: bTxt.implicitWidth + 10
                            radius: 4
                            color: Theme.base
                            border.width: 1
                            border.color: modelData.badgeColor || Theme.surface1

                            Text {
                                id: bTxt
                                anchors.centerIn: parent
                                text: modelData.badge || ""
                                color: modelData.badgeColor || Theme.subtext0
                                font.family: Theme.monoFont
                                font.pixelSize: 9
                                font.bold: true
                            }
                        }
                    }

                    MouseArea {
                        anchors.fill: parent
                        hoverEnabled: true
                        cursorShape: Qt.PointingHandCursor
                        onEntered: root.highlightIndex = index
                        onClicked: root.activateItem(modelData)
                    }
                }
            }
        }
    }
}
