// hxoa desk virtual cursor: one click-through overlay per screen (a
// layer-shell surface; hxoad drops the LayerShell lines when the module is
// missing). Every LayerShell line must mention LayerShell.
// hxoad writes the state file (atomic rename); this polls it.
import QtQuick
import QtQuick.Window
import org.kde.layershell 1.0 as LayerShell

QtObject {
    id: root
    property string stateUrl: Qt.application.arguments[Qt.application.arguments.length - 1]
    property real px: -100
    property real py: -100
    property string label: ""
    property int clicks: 0
    property real seen: 0
    property bool live: false
    property bool hidden: false

    property list<QtObject> parts: [
        Timer {
            interval: 40; running: true; repeat: true
            onTriggered: {
                var x = new XMLHttpRequest();
                x.open("GET", root.stateUrl, false);
                try { x.send(); } catch (e) { return; }
                var s;
                try { s = JSON.parse(x.responseText); } catch (e) { return; }
                if (s.quit) { Qt.quit(); return; }
                root.hidden = !!s.hide;
                root.px = s.x; root.py = s.y; root.label = s.label || "";
                if (s.clicks !== root.clicks) root.clicks = s.clicks;
                if (s.at !== root.seen) { root.seen = s.at; root.live = true; idle.restart(); }
            }
        },
        Timer { id: idle; interval: 5000; onTriggered: root.live = false },
        Instantiator {
            model: Qt.application.screens
            delegate: Window {
                id: win
                required property var modelData
                screen: modelData
                x: modelData.virtualX; y: modelData.virtualY
                width: modelData.width; height: modelData.height
                color: "transparent"
                flags: Qt.FramelessWindowHint | Qt.WindowTransparentForInput | Qt.WindowDoesNotAcceptFocus | Qt.WindowStaysOnTopHint
                LayerShell.Window.layer: LayerShell.Window.LayerOverlay
                LayerShell.Window.anchors: LayerShell.Window.AnchorTop | LayerShell.Window.AnchorBottom | LayerShell.Window.AnchorLeft | LayerShell.Window.AnchorRight
                LayerShell.Window.exclusionZone: -1
                LayerShell.Window.keyboardInteractivity: LayerShell.Window.KeyboardInteractivityNone
                LayerShell.Window.activateOnShow: false
                LayerShell.Window.scope: "hxoa-desk"
                visible: true

                Item {
                    x: root.px - win.modelData.virtualX
                    y: root.py - win.modelData.virtualY
                    visible: !root.hidden
                    opacity: root.live ? 1 : 0
                    Behavior on opacity { NumberAnimation { duration: 700 } }
                    Behavior on x { NumberAnimation { duration: 160; easing.type: Easing.OutCubic } }
                    Behavior on y { NumberAnimation { duration: 160; easing.type: Easing.OutCubic } }

                    Rectangle {
                        width: 30; height: 30; radius: 15; x: -15; y: -15
                        color: "#332d7ff9"; border.color: "#2d7ff9"; border.width: 2.5
                    }
                    Rectangle { width: 6; height: 6; radius: 3; x: -3; y: -3; color: "#2d7ff9" }
                    Rectangle {
                        property real s: 0
                        width: 30 + s * 70; height: width; radius: width / 2
                        x: -width / 2; y: -height / 2
                        color: "transparent"; border.color: "#2d7ff9"; border.width: 3
                        opacity: 1 - s
                        visible: s > 0 && s < 1
                        NumberAnimation on s { id: ripple; from: 0; to: 1; duration: 550; running: false }
                        Connections { target: root; function onClicksChanged() { ripple.restart() } }
                    }
                    Rectangle {
                        visible: root.label !== ""
                        x: 22; y: 14; radius: 6; color: "#e61b1f24"
                        width: tag.implicitWidth + 16; height: tag.implicitHeight + 8
                        Text { id: tag; anchors.centerIn: parent; text: "AI · " + root.label; color: "white"; font.pixelSize: 13 }
                    }
                }
            }
        }
    ]
}
