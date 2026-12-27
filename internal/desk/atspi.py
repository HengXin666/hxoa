# hxoa desk AT-SPI helper: reads one JSON request on stdin, prints one JSON
# reply. It finds and acts on elements through the session accessibility bus,
# which moves no pointer and takes no keyboard focus. hxoad runs it with the
# session environment; it needs python3-gobject and at-spi2-core.
import json, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

MAX_NODES = 600
ROLES_SKIP = {"filler", "panel", "section", "redundant object", "unknown"}


def app_of(pid):
    d = Atspi.get_desktop(0)
    for i in range(d.get_child_count()):
        a = d.get_child_at_index(i)
        try:
            if a is not None and a.get_process_id() == pid:
                return a
        except Exception:
            pass
    return None


def apps():
    d = Atspi.get_desktop(0)
    out = []
    for i in range(d.get_child_count()):
        a = d.get_child_at_index(i)
        try:
            out.append({"pid": a.get_process_id(), "name": a.get_name() or "", "toolkit": a.get_toolkit_name() or ""})
        except Exception:
            pass
    return out


def resolve(path):
    pid, _, rest = path.partition(":")
    if not pid.isdigit():
        raise LookupError("元素路径写成 pid:frame/i/j, 不是 %r" % path)
    node = app_of(int(pid))
    if node is None:
        raise LookupError("程序 %s 不在无障碍总线上" % pid)
    for part in [p for p in rest.split("/") if p != ""]:
        i = int(part)
        if i >= node.get_child_count():
            raise LookupError("元素 %s 已经不在了 (界面变过, 重新 desk tree)" % path)
        node = node.get_child_at_index(i)
        if node is None:
            raise LookupError("元素 %s 已经不在了" % path)
    return node


def info(a, path, text=True):
    st = a.get_state_set()
    ifs = a.get_interfaces()
    n = {"path": path, "role": a.get_role_name(), "name": a.get_name() or ""}
    try:
        r = Atspi.Component.get_extents(a, Atspi.CoordType.WINDOW)
        n["rect"] = {"x": r.x, "y": r.y, "w": r.width, "h": r.height}
    except Exception:
        pass
    flags = []
    for s, f in ((Atspi.StateType.FOCUSED, "focused"), (Atspi.StateType.CHECKED, "checked"), (Atspi.StateType.SELECTED, "selected"),
                 (Atspi.StateType.EDITABLE, "editable"), (Atspi.StateType.EXPANDED, "expanded")):
        if st.contains(s):
            flags.append(f)
    if not st.contains(Atspi.StateType.ENABLED) and not st.contains(Atspi.StateType.SENSITIVE):
        flags.append("disabled")
    if flags:
        n["states"] = flags
    acts = []
    if "Action" in ifs:
        try:
            acts = [Atspi.Action.get_action_name(a, i) for i in range(Atspi.Action.get_n_actions(a))]
        except Exception:
            pass
    can = []
    if any(x.lower() in ("press", "click", "activate", "jump", "toggle", "open") for x in acts):
        can.append("press")
    if "EditableText" in ifs and st.contains(Atspi.StateType.EDITABLE):
        can.append("set")
    if "Selection" in ifs:
        can.append("select")
    if "Value" in ifs:
        can.append("value")
        try:
            n["value"] = Atspi.Value.get_current_value(a)
        except Exception:
            pass
    if can:
        n["can"] = can
    if text and "Text" in ifs and a.get_role_name() not in ("label", "static", "heading"):
        try:
            c = Atspi.Text.get_character_count(a)
            n["text"] = Atspi.Text.get_text(a, 0, min(c, 200))
        except Exception:
            pass
    return n


def walk(a, path, out, frame, depth):
    if len(out) >= MAX_NODES or depth > 40:
        return
    try:
        st = a.get_state_set()
        if depth > 1 and not st.contains(Atspi.StateType.SHOWING):
            return
        role = a.get_role_name()
        keep = depth >= 1 and (role not in ROLES_SKIP or a.get_name())
        if keep:
            n = info(a, path)
            n["depth"] = depth
            n["frame"] = frame
            out.append(n)
        for i in range(a.get_child_count()):
            c = a.get_child_at_index(i)
            if c is not None:
                walk(c, path + "/" + str(i), out, frame, depth + 1)
    except Exception:
        return


def tree(req):
    app = app_of(req["pid"])
    if app is None:
        return {"error": "noapp"}
    frames = []
    for i in range(app.get_child_count()):
        f = app.get_child_at_index(i)
        if f is not None:
            frames.append((i, f, f.get_name() or ""))
    pick = [x for x in frames if x[2] == req.get("title")] or frames
    out = []
    for i, f, title in pick:
        walk(f, "%d:%d" % (req["pid"], i), out, title, 1)
    return {"nodes": out, "truncated": len(out) >= MAX_NODES}


def act(req):
    a = resolve(req["path"])
    op = req["op"]
    if op == "press":
        names = [Atspi.Action.get_action_name(a, i).lower() for i in range(Atspi.Action.get_n_actions(a))]
        for want in ("press", "click", "activate", "jump", "toggle", "open"):
            if want in names:
                ok = Atspi.Action.do_action(a, names.index(want))
                break
        else:
            raise ValueError("这个元素没有按下类的动作 (有: %s)" % ", ".join(names))
    elif op == "set":
        ok = Atspi.EditableText.set_text_contents(a, req.get("text", ""))
    elif op == "select":
        ok = Atspi.Selection.select_child(a, int(req.get("index", 0)))
    elif op == "value":
        ok = Atspi.Value.set_current_value(a, float(req.get("value", 0)))
    elif op == "scroll":
        ok = Atspi.Component.scroll_to(a, Atspi.ScrollType.ANYWHERE)
    else:
        raise ValueError("没有元素动作 " + op)
    return {"ok": bool(ok), "node": info(a, req["path"])}


def main():
    req = json.load(sys.stdin)
    try:
        if req["cmd"] == "apps":
            out = {"apps": apps()}
        elif req["cmd"] == "tree":
            out = tree(req)
        elif req["cmd"] == "act":
            out = act(req)
        else:
            out = {"error": "unknown cmd"}
    except (LookupError, ValueError) as e:
        out = {"error": str(e)}
    except Exception as e:
        out = {"error": "%s: %s" % (type(e).__name__, e)}
    json.dump(out, sys.stdout, ensure_ascii=False)


main()
