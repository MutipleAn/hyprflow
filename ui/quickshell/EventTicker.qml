import QtQuick
import QtQuick.Layouts
import "theme.js" as Theme

Rectangle {
    id: root
    property var events: []
    property bool expanded: false

    implicitHeight: expanded ? 180 : 88
    color: Theme.mantle

    Rectangle {
        anchors.left: parent.left
        anchors.right: parent.right
        anchors.top: parent.top
        height: 1
        color: Theme.surface0
    }

    function formatEvent(ev) {
        var ts = "[" + Theme.formatTime(ev.created_at) + "] ";
        var et = (ev.event_type || "event").toUpperCase();
        var p = ev.payload || {};
        var detail = "";
        if (et === "HANDOFF") {
            detail = (p.verdict ? "[" + p.verdict + "] " : "") + (p.summary || "artifact handoff");
        } else if (et === "GATE.HIT") {
            detail = "GATE PENDING — " + (p.reason || p.display_name || "awaiting approval");
        } else if (et === "RENAME") {
            detail = (p.target_type || "") + " renamed -> " + (p.display_name || "");
        } else if (et === "LOCK.WAIT") {
            detail = "waiting mutex lock [" + (p.lock_key || "") + "]";
        } else if (et === "LOOP.TRIGGERED") {
            detail = "loop " + p.loop_count + "/" + p.max_loops + " -> " + (p.to || "");
        } else if (p.summary) {
            detail = p.summary;
        } else if (p.status) {
            detail = "status=" + p.status + (p.error ? (" (" + p.error + ")") : "");
        } else if (p.display_name) {
            detail = p.display_name;
        } else {
            detail = JSON.stringify(p);
        }
        var taskTag = ev.task_id ? (" (" + ev.task_id + ")") : "";
        return ts + et + taskTag + ": " + detail;
    }

    function eventColor(ev) {
        var et = ev.event_type || "";
        if (et === "gate.hit") return Theme.amber;
        if (et === "handoff" || et === "workflow.done") return Theme.green;
        if (et === "lock.wait" || et === "loop.triggered") return Theme.gold;
        if (et === "task.status" && ev.payload && (ev.payload.status === "failed" || ev.payload.status === "blocked")) return Theme.red;
        return Theme.subtext0;
    }

    ColumnLayout {
        anchors.fill: parent
        anchors.leftMargin: 12
        anchors.rightMargin: 12
        anchors.topMargin: 5
        anchors.bottomMargin: 5
        spacing: 3

        RowLayout {
            Layout.fillWidth: true
            spacing: 6

            Text {
                text: (root.expanded ? "▾" : "▸") + " EVENT BUS (" + (root.events ? root.events.length : 0) + ")"
                color: Theme.overlay1
                font.family: Theme.monoFont
                font.pixelSize: 10
                font.bold: true

                MouseArea {
                    anchors.fill: parent
                    anchors.margins: -3
                    cursorShape: Qt.PointingHandCursor
                    onClicked: root.expanded = !root.expanded
                }
            }

            Item { Layout.fillWidth: true }
        }

        ListView {
            id: evList
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            spacing: 2
            model: root.events || []

            onCountChanged: {
                if (count > 0) positionViewAtEnd();
            }

            delegate: Text {
                required property var modelData
                width: evList.width
                text: root.formatEvent(modelData)
                elide: Text.ElideRight
                color: root.eventColor(modelData)
                font.family: Theme.monoFont
                font.pixelSize: 10
            }
        }
    }
}
