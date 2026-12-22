import QtQuick
import QtQuick.Layouts
import "theme.js" as Theme

Rectangle {
    id: root
    implicitHeight: 42
    color: Theme.mantle

    property var bridge
    signal openWorkflowPalette()
    signal openHostPalette()
    signal startRenameWorkflow()
    signal openMasterRequested()
    signal closeAllViewsRequested()

    property string wfName: (bridge && bridge.wfState && bridge.wfState.workflow)
                            ? bridge.wfState.workflow.display_name
                            : "no-workflow"

    Rectangle {
        anchors.left: parent.left
        anchors.right: parent.right
        anchors.bottom: parent.bottom
        height: 1
        color: Theme.surface0
    }

    RowLayout {
        anchors.fill: parent
        anchors.leftMargin: 12
        anchors.rightMargin: 12
        spacing: 10

        // 1. Host / SSH Takeover pill
        Rectangle {
            id: hostPill
            Layout.preferredHeight: 26
            implicitWidth: hostRow.implicitWidth + 16
            radius: 6
            color: hostMouse.containsMouse ? Theme.surface0 : Theme.base
            border.width: 1
            border.color: bridge && bridge.connected
                          ? (bridge.hostLabel.indexOf("SSH:") === 0 ? Theme.violet : Theme.green)
                          : Theme.red

            RowLayout {
                id: hostRow
                anchors.centerIn: parent
                spacing: 6

                Rectangle {
                    width: 7
                    height: 7
                    radius: 4
                    color: bridge && bridge.connected ? Theme.green : Theme.red
                }

                Text {
                    text: bridge
                          ? (bridge.hostLabel + (bridge.connected && bridge.latencyMs > 0 ? " (" + bridge.latencyMs + "ms)" : " (offline)"))
                          : "LOCAL"
                    color: Theme.text
                    font.family: Theme.monoFont
                    font.pixelSize: 11
                    font.bold: true
                }
            }

            MouseArea {
                id: hostMouse
                anchors.fill: parent
                hoverEnabled: true
                cursorShape: Qt.PointingHandCursor
                onClicked: root.openHostPalette()
            }
        }

        // 2. Clickable Workflow Switcher + Inline Rename pill
        Rectangle {
            id: wfPill
            Layout.fillWidth: true
            Layout.minimumWidth: 160
            Layout.maximumWidth: 340
            Layout.preferredHeight: 28
            radius: 6
            color: wfMouse.containsMouse ? Theme.surface0 : Theme.base
            border.width: 1
            border.color: bridge && bridge.pendingGateCount > 0 ? Theme.amber : Theme.surface1

            RowLayout {
                anchors.fill: parent
                anchors.leftMargin: 8
                anchors.rightMargin: 8
                spacing: 6

                Text {
                    text: "▾"
                    color: Theme.lavender
                    font.family: Theme.monoFont
                    font.pixelSize: 12
                }

                Text {
                    id: renameIcon
                    text: "✎"
                    color: renameMouse.containsMouse ? Theme.lavender : Theme.subtext0
                    font.family: Theme.monoFont
                    font.pixelSize: 12

                    MouseArea {
                        id: renameMouse
                        anchors.fill: parent
                        anchors.margins: -4
                        hoverEnabled: true
                        cursorShape: Qt.PointingHandCursor
                        onClicked: mouse => {
                            mouse.accepted = true;
                            root.startRenameWorkflow();
                        }
                    }
                }

                Text {
                    Layout.fillWidth: true
                    text: root.wfName
                    elide: Text.ElideRight
                    color: Theme.text
                    font.family: Theme.monoFont
                    font.pixelSize: 12
                    font.bold: true
                }

                Text {
                    text: "[" + (bridge ? bridge.workerDone : 0) + "/" + (bridge ? bridge.workerTotal : 0) + "]"
                    color: bridge && bridge.pendingGateCount > 0 ? Theme.amber : Theme.subtext0
                    font.family: Theme.monoFont
                    font.pixelSize: 11
                }

                Rectangle {
                    implicitWidth: 42
                    implicitHeight: 18
                    radius: 4
                    color: Theme.surface0
                    border.width: 1
                    border.color: Theme.surface1

                    Text {
                        anchors.centerIn: parent
                        text: "Ctrl+K"
                        color: Theme.subtext0
                        font.family: Theme.monoFont
                        font.pixelSize: 9
                    }
                }
            }

            MouseArea {
                id: wfMouse
                anchors.fill: parent
                z: -1
                hoverEnabled: true
                cursorShape: Qt.PointingHandCursor
                onClicked: root.openWorkflowPalette()
                onDoubleClicked: root.startRenameWorkflow()
            }
        }

        Item { Layout.fillWidth: true }

        // 3. On-demand Master Agent button (default hidden; click or press `c` to attach)
        Rectangle {
            id: masterBtn
            Layout.preferredHeight: 26
            implicitWidth: masterRow.implicitWidth + 16
            radius: 6
            color: masterMouse.containsMouse ? "#38342a" : (bridge && bridge.masterOpen ? "#2b2820" : Theme.base)
            border.width: 1
            border.color: bridge && bridge.masterOpen ? Theme.gold : "#7f745c"

            RowLayout {
                id: masterRow
                anchors.centerIn: parent
                spacing: 5

                Text {
                    text: "★ Master (c)"
                    color: Theme.gold
                    font.family: Theme.monoFont
                    font.pixelSize: 11
                    font.bold: true
                }

                Rectangle {
                    visible: bridge && bridge.masterOpen
                    width: 6
                    height: 6
                    radius: 3
                    color: Theme.gold
                }
            }

            MouseArea {
                id: masterMouse
                anchors.fill: parent
                hoverEnabled: true
                cursorShape: Qt.PointingHandCursor
                onClicked: root.openMasterRequested()
            }
        }

        // 4. Open Views Counter + Detach All [×]
        RowLayout {
            spacing: 4

            Text {
                text: "Views: " + (bridge ? bridge.openViews.length : 0) + "/" + ((bridge ? bridge.workerTotal : 0) + 1)
                color: Theme.subtext0
                font.family: Theme.monoFont
                font.pixelSize: 11
            }

            Rectangle {
                implicitWidth: 22
                implicitHeight: 22
                radius: 5
                color: closeAllMouse.containsMouse ? Theme.surface1 : Theme.base
                border.width: 1
                border.color: Theme.surface1

                Text {
                    anchors.centerIn: parent
                    text: "×"
                    color: closeAllMouse.containsMouse ? Theme.red : Theme.subtext0
                    font.family: Theme.monoFont
                    font.pixelSize: 12
                    font.bold: true
                }

                MouseArea {
                    id: closeAllMouse
                    anchors.fill: parent
                    hoverEnabled: true
                    cursorShape: Qt.PointingHandCursor
                    onClicked: root.closeAllViewsRequested()
                }
            }
        }

        // 5. Win+Tab badge
        Text {
            text: "Win+Tab"
            color: Theme.overlay1
            font.family: Theme.monoFont
            font.pixelSize: 10
        }
    }
}
