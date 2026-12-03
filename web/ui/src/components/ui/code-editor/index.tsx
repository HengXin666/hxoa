// CodeEditor: monaco (the VS Code editor) loaded on demand from the local bundle, themed from the panel tokens.
import * as React from "react";
import Editor, { loader, type OnMount } from "@monaco-editor/react";
import type * as Monaco from "monaco-editor";
import { Skeleton } from "@hx/ui/ui/skeleton";
import { cn } from "@/lib/utils";
import { defineTheme, THEME } from "./theme";

const MONO = `"JetBrains Mono", "SF Mono", ui-monospace, Menlo, Consolas, "Noto Sans Mono", "PingFang SC", "Noto Sans CJK SC", monospace`;

let ready: Promise<typeof Monaco> | null = null;
function load() {
  ready ??= import("./monaco").then((m) => {
    loader.config({ monaco: m.default });
    defineTheme(m.default);
    return m.default as typeof Monaco;
  });
  return ready;
}

// Redefine the theme whenever the root flips between light and dark.
function useThemeSync(monaco: typeof Monaco | null) {
  React.useEffect(() => {
    if (!monaco) return;
    const sync = () => {
      defineTheme(monaco);
      monaco.editor.setTheme(THEME);
    };
    const mo = new MutationObserver(sync);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => mo.disconnect();
  }, [monaco]);
}

export type CodeEditorProps = {
  value: string;
  onChange?: (v: string) => void;
  language?: string;
  readOnly?: boolean;
  // Grow with the content between these heights (px).
  minHeight?: number;
  maxHeight?: number;
  lineNumbers?: boolean;
  className?: string;
  "aria-label"?: string;
};

export function CodeEditor({
  value,
  onChange,
  language = "markdown",
  readOnly,
  minHeight = 240,
  maxHeight = 720,
  lineNumbers = true,
  className,
  "aria-label": label,
}: CodeEditorProps) {
  const [monaco, setMonaco] = React.useState<typeof Monaco | null>(null);
  const [height, setHeight] = React.useState(minHeight);
  React.useEffect(() => {
    let live = true;
    load().then((m) => live && setMonaco(m));
    return () => {
      live = false;
    };
  }, []);
  useThemeSync(monaco);

  const mount: OnMount = (ed) => {
    const fit = () => setHeight(Math.min(maxHeight, Math.max(minHeight, ed.getContentHeight())));
    ed.onDidContentSizeChange(fit);
    fit();
  };

  return (
    <div data-slot="code-editor" className={cn("overflow-hidden", className)} style={{ height }}>
      {monaco ? (
        <Editor
          height="100%"
          language={language}
          value={value}
          theme={THEME}
          onChange={(v) => onChange?.(v ?? "")}
          onMount={mount}
          loading={null}
          options={{
            readOnly: readOnly || !onChange,
            domReadOnly: readOnly || !onChange,
            ariaLabel: label,
            minimap: { enabled: false },
            lineNumbers: lineNumbers ? "on" : "off",
            lineNumbersMinChars: 3,
            lineDecorationsWidth: 8,
            glyphMargin: false,
            folding: !readOnly,
            fontSize: 12.5,
            lineHeight: 20,
            fontFamily: MONO,
            wordWrap: "on",
            wrappingIndent: "same",
            padding: { top: 10, bottom: 10 },
            scrollBeyondLastLine: false,
            smoothScrolling: true,
            renderLineHighlight: readOnly || !onChange ? "none" : "line",
            occurrencesHighlight: "off",
            unicodeHighlight: { ambiguousCharacters: false, invisibleCharacters: false },
            overviewRulerLanes: 0,
            hideCursorInOverviewRuler: true,
            automaticLayout: true,
            scrollbar: { verticalScrollbarSize: 8, horizontalScrollbarSize: 8, alwaysConsumeMouseWheel: false },
            stickyScroll: { enabled: false },
            contextmenu: !readOnly,
          }}
        />
      ) : (
        <Skeleton className="h-full w-full rounded-none" aria-busy />
      )}
    </div>
  );
}
