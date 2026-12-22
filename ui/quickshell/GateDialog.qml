import QtQuick
import QtQuick.Layouts
import "theme.js" as Theme

Rectangle {
    id: root
    visible: false
    color: "#cc11111b"
    z: 60

    property string taskId: ""
    property string taskName: ""
    property var loopCandidates: []
    property string selectedLoopId: ""

    signal submitted(string taskId, string feedback, string loopToTaskId)
    signal closed()

    function open(tid, tname, tasks) {
        taskId = tid;
        taskName = tname || tid;
        feedbackInput.text = "";
        var cands = [{ id: "", label: "Default (follow on_reject edge)" }];
        for (var i = 0; i < (tasks ? tasks.length : 0); i++) {
            var t = tasks[i];
            if (t.kind === "worker" && t.id !== tid) {
                cands.push({ id: t.id, label: "Loop back -> " + t.display_name });
            }
        }
        loopCandidates = cands;
        selectedLoopId = "";
        visible = true;
        feedbackInput.forceActiveFocus();
    }

    function close() {
        feedbackInput.focus = false;
        visible = false;
        closed();
    }

    MouseArea {
        anchors.fill: parent
        onClicked: root.close()
    }

    Rectangle {
        anchors.centerIn: parent
        width: Math.min(parent.width - 48, 460)
        implicitHeight: dialogCol.implicitHeight + 28
        radius: 10
        color: Theme.base
        border.width: 1.5
        border.color: Theme.amber

        MouseArea { anchors.fill: parent }

        ColumnLayout {
            id: dialogCol
            anchors.fill: parent
            anchors.margins: 14
            spacing: 10

            Text {
                text: "Reject Gate: " + root.taskName
                color: Theme.amber
                font.family: Theme.monoFont
                font.pixelSize: 13
                font.bold: true
            }

            Rectangle {
                Layout.fillWidth: true
                implicitHeight: 36
                radius: 6
                color: Theme.mantle
                border.width: 1
                border.color: Theme.surface2

                TextInput {
                    id: feedbackInput
                    enabled: root.visible
                    anchors.fill: parent
                    anchors.leftMargin: 10
                    anchors.rightMargin: 10
                    verticalAlignment: Text.AlignVCenter
                    color: Theme.text
                    font.family: Theme.monoFont
                    font.pixelSize: 12
                    clip: true

                    Text {
                        anchors.verticalCenter: parent.verticalCenter
                        visible: !feedbackInput.text
                        text: "Rejection reason / feedback for upstream agent..."
                        color: Theme.overlay0
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                    }

                    Keys.onEscapePressed: root.close()
                    Keys.onReturnPressed: {
                        root.submitted(root.taskId, feedbackInput.text.trim(), root.selectedLoopId);
                        root.close();
                    }
                }
            }

            ColumnLayout {
                Layout.fillWidth: true
                spacing: 4

                Repeater {
                    model: root.loopCandidates
                    delegate: Rectangle {
                        required property var modelData
                        Layout.fillWidth: true
                        implicitHeight: 26
                        radius: 5
                        color: root.selectedLoopId === modelData.id ? Theme.surface0 : Theme.mantle
                        border.width: root.selectedLoopId === modelData.id ? 1 : 0
                        border.color: Theme.amber

                        Text {
                            anchors.verticalCenter: parent.verticalCenter
                            anchors.left: parent.left
                            anchors.leftMargin: 8
                            text: (root.selectedLoopId === modelData.id ? "● " : "○ ") + modelData.label
                            color: Theme.text
                            font.family: Theme.monoFont
                            font.pixelSize: 11
                        }

                        MouseArea {
                            anchors.fill: parent
                            cursorShape: Qt.PointingHandCursor
                            onClicked: root.selectedLoopId = modelData.id
                        }
                    }
                }
            }

            RowLayout {
                Layout.fillWidth: true
                Item { Layout.fillWidth: true }

                Rectangle {
                    implicitWidth: 74
                    implicitHeight: 28
                    radius: 6
                    color: Theme.surface0
                    Text {
                        anchors.centerIn: parent
                        text: "Cancel"
                        color: Theme.subtext0
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                    }
                    MouseArea {
                        anchors.fill: parent
                        cursorShape: Qt.PointingHandCursor
                        onClicked: root.close()
                    }
                }

                Rectangle {
                    implicitWidth: 96
                    implicitHeight: 28
                    radius: 6
                    color: "#3d222a"
                    border.width: 1
                    border.color: Theme.red
                    Text {
                        anchors.centerIn: parent
                        text: "Reject [↵]"
                        color: Theme.red
                        font.family: Theme.monoFont
                        font.pixelSize: 11
                        font.bold: true
                    }
                    MouseArea {
                        anchors.fill: parent
                        cursorShape: Qt.PointingHandCursor
                        onClicked: {
                            root.submitted(root.taskId, feedbackInput.text.trim(), root.selectedLoopId);
                            root.close();
                        }
                    }
                }
            }
        }
    }
}
