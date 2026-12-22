import QtQuick
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import "theme.js" as Theme

// Optional compact status capsule you can embed into your existing Quickshell bar.
// Displays live agent count & alerts when hyprflow radar is hidden; click toggles radar.
Rectangle {
    id: root
    property string flowBin: "flow"
    property string sockPath: ""

    property int activeCount: 0
    property int gateCount: 0
    property int failedCount: 0
    property int viewsOpen: 0

    implicitHeight: 24
    implicitWidth: pillRow.implicitWidth + 16
    radius: 12
    color: gateCount > 0 ? "#382c1e" : (failedCount > 0 ? "#382028" : Theme.base)
    border.width: 1
    border.color: failedCount > 0 ? Theme.red : (gateCount > 0 ? Theme.amber : Theme.surface1)

    Process {
        id: watchProc
        command: root.sockPath
                 ? [root.flowBin, "status", "--watch", "--json", "--sock", root.sockPath]
                 : [root.flowBin, "status", "--watch", "--json"]
        running: true
        stdout: SplitParser {
            onRead: data => {
                try {
                    var s = JSON.parse(data);
                    root.activeCount = s.active || 0;
                    root.gateCount = s.gates || 0;
                    root.failedCount = s.failed || 0;
                    root.viewsOpen = s.views_open || 0;
                } catch (e) {}
            }
        }
        onRunningChanged: if (!running) reconnectTimer.restart()
    }

    Timer {
        id: reconnectTimer
        interval: 2500
        repeat: false
        onTriggered: watchProc.running = true
    }

    RowLayout {
        id: pillRow
        anchors.centerIn: parent
        spacing: 5

        Rectangle {
            width: 6
            height: 6
            radius: 3
            color: root.failedCount > 0 ? Theme.red : (root.gateCount > 0 ? Theme.amber : (root.activeCount > 0 ? Theme.cyan : Theme.overlay0))
        }

        Text {
            text: {
                if (root.failedCount > 0) return root.failedCount + " ERR";
                if (root.gateCount > 0) return root.gateCount + " GATE";
                return root.activeCount + "⚡";
            }
            color: root.failedCount > 0 ? Theme.red : (root.gateCount > 0 ? Theme.amber : Theme.text)
            font.family: Theme.monoFont
            font.pixelSize: 11
            font.bold: true
        }
    }

    MouseArea {
        anchors.fill: parent
        cursorShape: Qt.PointingHandCursor
        onClicked: Quickshell.execDetached([root.flowBin, "ui", "--toggle"])
    }
}
