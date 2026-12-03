// Monaco theme built from the panel tokens of the current mode, redefined when the mode flips.
import type * as Monaco from "monaco-editor";

export const THEME = "hxoa";

// Monaco only takes hex colors; the tokens are oklch, so let the browser paint one pixel and read it back.
function hex(css: string, alpha = 1): string {
  const c = document.createElement("canvas");
  c.width = c.height = 1;
  const g = c.getContext("2d")!;
  g.fillStyle = css;
  g.fillRect(0, 0, 1, 1);
  const [r, gr, b, a] = g.getImageData(0, 0, 1, 1).data;
  const h = (n: number) => n.toString(16).padStart(2, "0");
  return "#" + h(r) + h(gr) + h(b) + h(Math.round(a * alpha));
}

function token(el: HTMLElement, name: string): string {
  el.style.color = `var(${name})`;
  return getComputedStyle(el).color;
}

function palette() {
  const el = document.createElement("span");
  el.style.display = "none";
  document.body.appendChild(el);
  const read = (n: string, a?: number) => hex(token(el, n), a);
  const p = {
    bg: read("--card"),
    fg: read("--foreground"),
    muted: read("--muted-foreground", 0.6),
    thumb: read("--muted-foreground", 0.2),
    thumbHover: read("--muted-foreground", 0.35),
    line: read("--muted", 0.6),
    border: read("--border"),
    popover: read("--popover"),
    ring: read("--ring", 0.35),
  };
  el.remove();
  return p;
}

export const isDark = () => document.documentElement.classList.contains("dark");

export function defineTheme(monaco: typeof Monaco): void {
  const dark = isDark();
  const p = palette();
  monaco.editor.defineTheme(THEME, {
    base: dark ? "vs-dark" : "vs",
    inherit: true,
    rules: [],
    colors: {
      "editor.background": p.bg,
      "editor.foreground": p.fg,
      "editorGutter.background": p.bg,
      "editorLineNumber.foreground": p.muted,
      "editorLineNumber.activeForeground": p.fg,
      "editor.lineHighlightBackground": p.line,
      "editor.lineHighlightBorder": "#00000000",
      "editor.selectionBackground": p.ring,
      "editor.inactiveSelectionBackground": p.ring,
      "editorWidget.background": p.popover,
      "editorWidget.border": p.border,
      "editorHoverWidget.background": p.popover,
      "editorHoverWidget.border": p.border,
      "editorSuggestWidget.background": p.popover,
      "editorSuggestWidget.border": p.border,
      "editorIndentGuide.background1": p.border,
      "scrollbarSlider.background": p.thumb,
      "scrollbarSlider.hoverBackground": p.thumbHover,
      "scrollbarSlider.activeBackground": p.thumbHover,
      focusBorder: "#00000000",
    },
  });
}
