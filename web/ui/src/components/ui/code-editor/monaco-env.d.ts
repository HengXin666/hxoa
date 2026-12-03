// Types for the monaco entry points the panel loads by path.
declare module "monaco-editor/esm/vs/editor/edcore.main" {
  export * from "monaco-editor";
}
declare module "monaco-editor/esm/vs/basic-languages/markdown/markdown.contribution";
declare module "monaco-editor/esm/vs/editor/editor.worker?worker" {
  const W: new () => Worker;
  export default W;
}
