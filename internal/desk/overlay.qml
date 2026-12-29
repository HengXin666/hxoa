// hxoa desk overlay: the virtual cursor, the hand-drawn marks and the
// outline of the area the last shot looked at, one
// click-through overlay per screen (a layer-shell surface; hxoad drops the
// LayerShell lines when the module is missing). Every LayerShell line must
// mention LayerShell.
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
    property bool marksHidden: false
    property string marksKey: ""
    property string hand: pickHand()
    property int frameId: 0
    property var framePieces: []
    property real frameTop: 0
    property real frameBottom: 0
    property real frameGlow: 0
    property real frameSweep: 0

    // playFrame shows a shot's area once: a soft blue edge and a faint band
    // sweeping down it, gone in about a second.
    function playFrame(f) {
        frameId = f.id;
        var top = Infinity, bottom = -Infinity;
        f.pieces.forEach(function (p) { top = Math.min(top, p.rect.y); bottom = Math.max(bottom, p.rect.y + p.rect.h); });
        frameTop = top; frameBottom = bottom;
        framePieces = f.pieces;
        shutter.restart();
    }

    // pickHand is the first handwriting-like family installed, "" for the default.
    function pickHand() {
        var have = Qt.fontFamilies();
        var want = ["LXGW WenKai", "LXGW WenKai Screen", "霞鹜文楷", "Xiaolai SC", "Klee One", "KaiTi", "楷体", "STKaiti", "华文楷体", "AR PL UKai CN", "Comic Sans MS"];
        for (var i = 0; i < want.length; i++)
            if (have.indexOf(want[i]) >= 0) return want[i];
        return "";
    }

    // syncMarks keeps one model row per mark id, so a new mark does not
    // replay the ones already drawn.
    function syncMarks(ms) {
        var key = ms.map(function (m) { return m.id; }).join(",");
        if (key === marksKey) return;
        marksKey = key;
        var want = {};
        ms.forEach(function (m) { want[m.id] = m; });
        for (var i = marks.count - 1; i >= 0; i--)
            if (!want[marks.get(i).mid]) marks.remove(i);
        var have = {};
        for (i = 0; i < marks.count; i++) have[marks.get(i).mid] = true;
        ms.forEach(function (m) { if (!have[m.id]) marks.append({ mid: m.id, spec: JSON.stringify(m) }); });
    }

    function rng(seed) {
        var a = seed * 2654435761 >>> 0;
        return function () {
            a = (a + 0x6D2B79F5) >>> 0;
            var t = a;
            t = Math.imul(t ^ (t >>> 15), t | 1);
            t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
            return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
        };
    }

    // wobbly is a hand-drawn line from a to b: a slight bow and a little tremor.
    function wobbly(a, b, r) {
        var dx = b.x - a.x, dy = b.y - a.y, len = Math.hypot(dx, dy) || 1;
        var bow = (r() - 0.5) * Math.min(len * 0.08, 18);
        var cx = (a.x + b.x) / 2 - dy / len * bow, cy = (a.y + b.y) / 2 + dx / len * bow;
        var n = Math.max(8, Math.round(len / 12)), pts = [];
        for (var i = 0; i <= n; i++) {
            var t = i / n, u = 1 - t, e = (i === 0 || i === n) ? 0 : 0.7;
            pts.push({ x: u * u * a.x + 2 * u * t * cx + t * t * b.x + (r() - 0.5) * e,
                       y: u * u * a.y + 2 * u * t * cy + t * t * b.y + (r() - 0.5) * e });
        }
        return pts;
    }

    // loop is a hand-drawn ellipse around c that overshoots its start.
    function loop(c, rx, ry, r) {
        var t0 = r() * Math.PI * 2, sweep = Math.PI * 2 * (1.08 + r() * 0.06), ph = r() * 6, tilt = (r() - 0.5) * 0.12;
        var n = 72, pts = [];
        for (var i = 0; i <= n; i++) {
            var t = t0 + sweep * i / n, k = 1 + 0.045 * Math.sin(2 * t + ph) + 0.05 * i / n;
            var x = Math.cos(t) * rx * k, y = Math.sin(t) * ry * k;
            pts.push({ x: c.x + x * Math.cos(tilt) - y * Math.sin(tilt), y: c.y + x * Math.sin(tilt) + y * Math.cos(tilt) });
        }
        return pts;
    }

    // bubble is a hand-drawn rounded box, drawn as one closing stroke.
    function bubble(x, y, w, h, r) {
        var rad = Math.min(14, h / 2), pts = [], n = 6;
        var corners = [[x + w - rad, y + rad, -Math.PI / 2], [x + w - rad, y + h - rad, 0], [x + rad, y + h - rad, Math.PI / 2], [x + rad, y + rad, Math.PI]];
        corners.forEach(function (c) {
            for (var i = 0; i <= n; i++) {
                var t = c[2] + Math.PI / 2 * i / n;
                pts.push({ x: c[0] + Math.cos(t) * rad + (r() - 0.5) * 1.6, y: c[1] + Math.sin(t) * rad + (r() - 0.5) * 1.6 });
            }
        });
        pts.push({ x: pts[0].x - 6, y: pts[0].y + (r() - 0.5) * 3 });
        return pts;
    }

    function screenOf(p) {
        var l = Qt.application.screens;
        for (var i = 0; i < l.length; i++) {
            var s = l[i];
            if (p.x >= s.virtualX && p.x < s.virtualX + s.width && p.y >= s.virtualY && p.y < s.virtualY + s.height) return s;
        }
        return l[0];
    }

    // inside moves a w by h box at p onto the screen ref is on.
    function inside(p, w, h, ref) {
        var s = screenOf(ref);
        return { x: Math.max(s.virtualX + 4, Math.min(p.x, s.virtualX + s.width - w - 4)),
                 y: Math.max(s.virtualY + 4, Math.min(p.y, s.virtualY + s.height - h - 4)) };
    }

    // shape is a mark's strokes, its bubble fill, where its words go
    // (tx, ty) and the box that holds all of it, in desktop logical pixels.
    function shape(m, tw, th) {
        var r = rng(m.id + 7), p = m.pts, out = { strokes: [], fill: null, tx: 0, ty: 0 };
        var x0 = 0, y0 = 0, x1 = 0, y1 = 0;
        if (p.length === 2) {
            x0 = Math.min(p[0].x, p[1].x); y0 = Math.min(p[0].y, p[1].y);
            x1 = Math.max(p[0].x, p[1].x); y1 = Math.max(p[0].y, p[1].y);
        }
        var below = function (gap) {
            var s = screenOf({ x: x0, y: y1 });
            out.tx = x0;
            out.ty = y1 + gap + th > s.virtualY + s.height ? y0 - gap - th : y1 + gap;
        };
        switch (m.kind) {
        case "arrow":
            var a = p[0], b = p[1], len = Math.hypot(b.x - a.x, b.y - a.y) || 1;
            var ux = (b.x - a.x) / len, uy = (b.y - a.y) / len, hl = Math.min(26, len * 0.4);
            out.strokes.push(wobbly(a, b, r));
            [0.5, -0.5].forEach(function (ang) {
                var c = Math.cos(ang + (r() - 0.5) * 0.15), s = Math.sin(ang);
                out.strokes.push(wobbly(b, { x: b.x - hl * (ux * c - uy * s), y: b.y - hl * (uy * c + ux * s) }, r));
            });
            out.tx = a.x - ux * (tw / 2 + 12) - tw / 2;
            out.ty = a.y - uy * (th / 2 + 12) - th / 2;
            break;
        case "circle":
            out.strokes.push(loop({ x: (x0 + x1) / 2, y: (y0 + y1) / 2 }, (x1 - x0) / 2 + 14, (y1 - y0) / 2 + 12, r));
            below(18);
            break;
        case "box":
            var g = 6, o = 7, L = x0 - g, T = y0 - g, R = x1 + g, B = y1 + g;
            out.strokes.push(wobbly({ x: L - o, y: T }, { x: R + o * r(), y: T }, r));
            out.strokes.push(wobbly({ x: R, y: T - o }, { x: R, y: B + o * r() }, r));
            out.strokes.push(wobbly({ x: R + o, y: B }, { x: L - o * r(), y: B }, r));
            out.strokes.push(wobbly({ x: L, y: B + o }, { x: L, y: T - o * r() }, r));
            below(10);
            break;
        case "underline":
            out.strokes.push(wobbly({ x: x0 - 4, y: y1 + 5 }, { x: x1 + 6, y: y1 + 3 + r() * 4 }, r));
            below(12);
            break;
        case "text":
            var at = inside(p[0], tw + 28, th + 18, p[0]);
            out.tx = at.x + 14; out.ty = at.y + 9;
            out.strokes.push(bubble(at.x, at.y, tw + 28, th + 18, r));
            out.fill = { x: at.x, y: at.y, w: tw + 28, h: th + 18 };
            break;
        }
        if (m.kind !== "text") {
            var t = inside({ x: out.tx, y: out.ty }, tw, th, p[0]);
            out.tx = t.x; out.ty = t.y;
        }
        var bx0 = Infinity, by0 = Infinity, bx1 = -Infinity, by1 = -Infinity;
        out.strokes.forEach(function (st) {
            st.forEach(function (q) {
                bx0 = Math.min(bx0, q.x); by0 = Math.min(by0, q.y);
                bx1 = Math.max(bx1, q.x); by1 = Math.max(by1, q.y);
            });
        });
        out.box = { x: bx0 - 8, y: by0 - 8, w: bx1 - bx0 + 16, h: by1 - by0 + 16 };
        return out;
    }

    property list<QtObject> parts: [
        ListModel { id: marks },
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
                root.marksHidden = !!s.hide_marks;
                root.syncMarks(s.marks || []);
                if (s.frame && s.frame.id !== root.frameId) root.playFrame(s.frame);
                root.px = s.x; root.py = s.y; root.label = s.label || "";
                if (s.clicks !== root.clicks) root.clicks = s.clicks;
                if (s.at !== root.seen) { root.seen = s.at; root.live = true; idle.restart(); }
            }
        },
        Timer { id: idle; interval: 5000; onTriggered: root.live = false },
        ParallelAnimation {
            id: shutter
            SequentialAnimation {
                NumberAnimation { target: root; property: "frameGlow"; from: 0; to: 1; duration: 140; easing.type: Easing.OutQuad }
                PauseAnimation { duration: 360 }
                NumberAnimation { target: root; property: "frameGlow"; to: 0; duration: 500; easing.type: Easing.InQuad }
            }
            NumberAnimation { target: root; property: "frameSweep"; from: 0; to: 1; duration: 650; easing.type: Easing.InOutQuad }
        },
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

                Repeater {
                    model: marks
                    delegate: Item {
                        id: mk
                        required property string spec
                        property var m: JSON.parse(spec)
                        property var g: root.shape(m, words.width, words.height)
                        property real drawn: 0
                        x: -win.modelData.virtualX; y: -win.modelData.virtualY
                        visible: !root.marksHidden

                        NumberAnimation on drawn { from: 0; to: 1; duration: 450; easing.type: Easing.OutQuad }
                        NumberAnimation { id: fade; target: mk; property: "opacity"; to: 0; duration: 700 }
                        Timer { interval: Math.max(0, mk.m.until - Date.now() - 700); running: true; onTriggered: fade.start() }

                        Canvas {
                            id: ink
                            x: mk.g.box.x; y: mk.g.box.y
                            width: mk.g.box.w; height: mk.g.box.h
                            property real drawn: mk.drawn
                            onDrawnChanged: requestPaint()
                            onPaint: {
                                var c = getContext("2d"), g = mk.g;
                                c.reset();
                                c.translate(-g.box.x, -g.box.y);
                                if (g.fill) {
                                    c.globalAlpha = Math.min(1, mk.drawn * 1.5) * 0.92;
                                    c.fillStyle = "white";
                                    c.fillRect(g.fill.x + 4, g.fill.y + 4, g.fill.w - 8, g.fill.h - 8);
                                    c.globalAlpha = 1;
                                }
                                var total = 0;
                                g.strokes.forEach(function (st) { for (var i = 1; i < st.length; i++) total += Math.hypot(st[i].x - st[i - 1].x, st[i].y - st[i - 1].y); });
                                c.lineCap = "round"; c.lineJoin = "round";
                                [["rgba(255, 255, 255, 0.9)", 8], [mk.m.color, 4]].forEach(function (pen) {
                                    var left = total * mk.drawn;
                                    c.strokeStyle = pen[0]; c.lineWidth = pen[1];
                                    g.strokes.forEach(function (st) {
                                        if (left <= 0) return;
                                        c.beginPath();
                                        c.moveTo(st[0].x, st[0].y);
                                        for (var i = 1; i < st.length && left > 0; i++) {
                                            var d = Math.hypot(st[i].x - st[i - 1].x, st[i].y - st[i - 1].y), f = Math.min(1, left / (d || 1));
                                            c.lineTo(st[i - 1].x + (st[i].x - st[i - 1].x) * f, st[i - 1].y + (st[i].y - st[i - 1].y) * f);
                                            left -= d;
                                        }
                                        c.stroke();
                                    });
                                });
                            }
                        }
                        Text {
                            id: words
                            visible: mk.m.text !== undefined && mk.m.text !== ""
                            text: mk.m.text || ""
                            x: mk.g.tx; y: mk.g.ty
                            width: Math.min(implicitWidth, 420)
                            wrapMode: Text.Wrap
                            opacity: Math.max(0, mk.drawn * 2 - 1)
                            color: mk.m.color
                            style: Text.Outline; styleColor: "#ccffffff"
                            font.family: root.hand
                            font.pixelSize: 24
                        }
                    }
                }

                Item {
                    visible: !root.hidden && root.frameGlow > 0
                    opacity: root.frameGlow
                    Repeater {
                        model: root.framePieces
                        delegate: Item {
                            id: piece
                            required property var modelData
                            property var r: modelData.rect
                            x: r.x - win.modelData.virtualX; y: r.y - win.modelData.virtualY
                            width: r.w; height: r.h
                            clip: true

                            Rectangle {
                                property real band: Math.max(48, (root.frameBottom - root.frameTop) * 0.22)
                                width: piece.width; height: band
                                y: root.frameTop - piece.r.y - band + (root.frameBottom - root.frameTop + band) * root.frameSweep
                                gradient: Gradient {
                                    GradientStop { position: 0; color: "#002d7ff9" }
                                    GradientStop { position: 0.75; color: "#1a2d7ff9" }
                                    GradientStop { position: 1; color: "#002d7ff9" }
                                }
                            }
                            Repeater {
                                model: piece.modelData.edges
                                delegate: Item {
                                    id: edge
                                    required property var modelData
                                    property bool vert: modelData.side === "l" || modelData.side === "r"
                                    property bool far: modelData.side === "r" || modelData.side === "b"
                                    property real glow: 14
                                    x: vert ? (far ? piece.width - glow : 0) : modelData.from - piece.r.x
                                    y: vert ? modelData.from - piece.r.y : (far ? piece.height - glow : 0)
                                    width: vert ? glow : modelData.to - modelData.from
                                    height: vert ? modelData.to - modelData.from : glow
                                    Rectangle {
                                        anchors.fill: parent
                                        gradient: Gradient {
                                            orientation: edge.vert ? Gradient.Horizontal : Gradient.Vertical
                                            GradientStop { position: 0; color: edge.far ? "#002d7ff9" : "#382d7ff9" }
                                            GradientStop { position: 1; color: edge.far ? "#382d7ff9" : "#002d7ff9" }
                                        }
                                    }
                                    Rectangle {
                                        x: edge.vert && edge.far ? edge.width - 2 : 0
                                        y: !edge.vert && edge.far ? edge.height - 2 : 0
                                        width: edge.vert ? 2 : edge.width
                                        height: edge.vert ? edge.height : 2
                                        color: "#8c2d7ff9"
                                    }
                                }
                            }
                        }
                    }
                }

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
