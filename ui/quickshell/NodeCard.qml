import QtQuick
import QtQuick.Layouts
import "theme.js" as Theme

Rectangle {
    id: root

    property var task: ({})
    property bool selected: false
    property bool isOpen: false

    signal clicked(string taskId)
    signal openRequested(string taskId)
    signal renameRequested(string taskId)
    signal dispatchRequested(string taskId)
    signal approveGateRequested(string taskId)
    signal rejectGateRequested(string taskId)

    readonly property color accentColor: Theme.statusColor(task.kind, task.host, task.status)
    readonly property bool isGatePending: task.status === "gate_pending" || task.status === "waiting_input"
    readonly property bool canDispatch: task.kind !== "gate" && (task.status === "pending" || task.status === "failed" || task.status === "done")

    radius: 10
    color: selected ? "#242538" : (cardMouse.containsMouse ? "#202132" : Theme.base)
    border.width: selected ? 2 : 1.5
    border.color: selected ? accentColor : Qt.rgba(accentColor.r, accentColor.g, accentColor.b, 0.72)

    // Subtle outer glow halo when selected or running/gate
    Rectangle {
        anchors.fill: parent
        anchors.margins: -3
        radius: root.radius + 3
        color: "transparent"
        border.width: 2
        border.color: Qt.rgba(root.accentColor.r, root.accentColor.g, root.accentColor.b, root.selected ? 0.35 : 0.14)
        visible: root.selected || root.task.status === "running" || root.isGatePending
        z: -1
    }

    ColumnLayout {
        anchors.fill: parent
        anchors.margins: 10
        spacing: 5

        // Row 1: Display Name + Rename Icon + Host Badge
        RowLayout {
            Layout.fillWidth: true
            spacing: 6

            Text {
                Layout.fillWidth: true
                text: root.task.display_name || root.task.id || ""
                elide: Text.ElideRight
                color: Theme.text
                font.family: Theme.monoFont
                font.pixelSize: 12
                font.bold: true
            }

            Text {
                text: "✎"
                visible: root.selected || cardMouse.containsMouse
                color: renameClick.containsMouse ? Theme.lavender : Theme.overlay1
                font.family: Theme.monoFont
                font.pixelSize: 11

                MouseArea {
                    id: renameClick
                    anchors.fill: parent
                    anchors.margins: -4
                    hoverEnabled: true
                    cursorShape: Qt.PointingHandCursor
                    onClicked: mouse => {
                        mouse.accepted = true;
                        root.renameRequested(root.task.id);
                    }
                }
            }

            Rectangle {
                implicitHeight: 17
                implicitWidth: hostTxt.implicitWidth + 8
                radius: 4
                color: Theme.surface0

                Text {
                    id: hostTxt
                    anchors.centerIn: parent
                    text: Theme.hostBadgeText(root.task.host)
                    color: (root.task.host && root.task.host.indexOf("ssh://") === 0) ? Theme.violet : Theme.cyan
                    font.family: Theme.monoFont
                    font.pixelSize: 9
                    font.bold: true
                }
            }
        }

        // Row 2: Status Badge + Window Visibility Badge (OPEN / DETACHED / HIDDEN)
        RowLayout {
            Layout.fillWidth: true
            spacing: 6

            Rectangle {
                implicitHeight: 17
                implicitWidth: statusTxt.implicitWidth + 10
                radius: 4
                color: Qt.rgba(root.accentColor.r, root.accentColor.g, root.accentColor.b, 0.16)
                border.width: 1
                border.color: Qt.rgba(root.accentColor.r, root.accentColor.g, root.accentColor.b, 0.45)

                Text {
                    id: statusTxt
                    anchors.centerIn: parent
                    text: Theme.statusBadgeText(root.task.status)
                    color: root.accentColor
                    font.family: Theme.monoFont
                    font.pixelSize: 9
                    font.bold: true
                }
            }

            Text {
                visible: root.task.locks && root.task.locks.length > 0
                text: "🔒 " + (root.task.locks ? root.task.locks.join(",") : "")
                color: Theme.gold
                font.family: Theme.monoFont
                font.pixelSize: 9
            }

            Item { Layout.fillWidth: true }

            // Window view state indicator
            Text {
                text: {
                    if (root.isOpen) return "OPEN";
                    if (root.isGatePending) return "HIDDEN [Enter]";
                    if (root.task.status === "pending") return "PENDING";
                    return "DETACHED";
                }
                color: {
                    if (root.isOpen) return root.accentColor;
                    if (root.isGatePending) return Theme.amber;
                    return Theme.overlay1;
                }
                font.family: Theme.monoFont
                font.pixelSize: 9
                font.bold: root.isOpen || root.isGatePending
            }
        }

        // Row 3: Context / Instruction preview OR Inline Gate Actions
        RowLayout {
            Layout.fillWidth: true
            spacing: 6

            Text {
                visible: !root.isGatePending
                Layout.fillWidth: true
                text: {
                    var ctx = root.task.context_mode === "fresh" ? "fresh" : "resume";
                    var ad = root.task.adapter || root.task.kind;
                    var desc = root.task.instruction ? (" · " + root.task.instruction.replace(/\n/g, " ")) : "";
                    return ad + " (" + ctx + ")" + desc;
                }
                elide: Text.ElideRight
                color: Theme.subtext0
                font.family: Theme.monoFont
                font.pixelSize: 10
            }

            // Quick Approve / Reject buttons right on GATE cards
            RowLayout {
                visible: root.isGatePending
                Layout.fillWidth: true
                spacing: 6

                Rectangle {
                    Layout.fillWidth: true
                    implicitHeight: 20
                    radius: 4
                    color: appMouse.containsMouse ? "#2f4a34" : "#223326"
                    border.width: 1
                    border.color: Theme.green

                    Text {
                        anchors.centerIn: parent
                        text: "[A] Approve"
                        color: Theme.green
                        font.family: Theme.monoFont
                        font.pixelSize: 10
                        font.bold: true
                    }

                    MouseArea {
                        id: appMouse
                        anchors.fill: parent
                        hoverEnabled: true
                        cursorShape: Qt.PointingHandCursor
                        onClicked: mouse => {
                            mouse.accepted = true;
                            root.approveGateRequested(root.task.id);
                        }
                    }
                }

                Rectangle {
                    Layout.fillWidth: true
                    implicitHeight: 20
                    radius: 4
                    color: rejMouse.containsMouse ? "#4a2a34" : "#332028"
                    border.width: 1
                    border.color: Theme.red

                    Text {
                        anchors.centerIn: parent
                        text: "[X] Reject"
                        color: Theme.red
                        font.family: Theme.monoFont
                        font.pixelSize: 10
                        font.bold: true
                    }

                    MouseArea {
                        id: rejMouse
                        anchors.fill: parent
                        hoverEnabled: true
                        cursorShape: Qt.PointingHandCursor
                        onClicked: mouse => {
                            mouse.accepted = true;
                            root.rejectGateRequested(root.task.id);
                        }
                    }
                }
            }

            // Quick Run button for pending/failed worker
            Rectangle {
                visible: !root.isGatePending && root.canDispatch && (root.selected || cardMouse.containsMouse)
                implicitHeight: 18
                implicitWidth: 42
                radius: 4
                color: runMouse.containsMouse ? Theme.surface1 : Theme.surface0
                border.width: 1
                border.color: Theme.cyan

                Text {
                    anchors.centerIn: parent
                    text: "▶ Run"
                    color: Theme.cyan
                    font.family: Theme.monoFont
                    font.pixelSize: 9
                    font.bold: true
                }

                MouseArea {
                    id: runMouse
                    anchors.fill: parent
                    hoverEnabled: true
                    cursorShape: Qt.PointingHandCursor
                    onClicked: mouse => {
                        mouse.accepted = true;
                        root.dispatchRequested(root.task.id);
                    }
                }
            }
        }
    }

    MouseArea {
        id: cardMouse
        anchors.fill: parent
        z: -1
        hoverEnabled: true
        cursorShape: Qt.PointingHandCursor
        onClicked: root.clicked(root.task.id)
        onDoubleClicked: root.openRequested(root.task.id)
    }
}
