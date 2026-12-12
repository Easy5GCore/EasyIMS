import { useEffect, useRef, useState } from "react";
import Editor, { DiffEditor, type DiffOnMount, type OnMount } from "@monaco-editor/react";
import "./setup";
import { decorateSecrets, monaco } from "./setup";
import { Spinner } from "@/components/ui";
import { useTheme } from "@/lib/theme";
import { diffModelPaths, releaseDiffModels } from "@/lib/diffmodels";

const common: monaco.editor.IStandaloneEditorConstructionOptions = {
  fontFamily:
    "ui-monospace, SFMono-Regular, 'Cascadia Mono', 'Segoe UI Mono', Menlo, Consolas, monospace",
  fontSize: 13,
  lineHeight: 20,
  minimap: { enabled: true, scale: 1, renderCharacters: false },
  scrollBeyondLastLine: false,
  renderWhitespace: "boundary",
  smoothScrolling: true,
  automaticLayout: true,
  tabSize: 4,
  padding: { top: 8 },
  stickyScroll: { enabled: true },
  bracketPairColorization: { enabled: true },
};

export function CodeEditor({
  value,
  language,
  onChange,
  readOnly,
  path,
  revealLine,
  onSave,
}: {
  value: string;
  language: string;
  onChange?: (v: string) => void;
  readOnly?: boolean;
  path?: string;
  revealLine?: number;
  onSave?: () => void;
}) {
  const [theme] = useTheme();
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const saveRef = useRef(onSave);
  saveRef.current = onSave;

  const onMount: OnMount = (editor) => {
    editorRef.current = editor;
    decorateSecrets(editor);
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () =>
      saveRef.current?.(),
    );
    if (revealLine) {
      editor.revealLineInCenter(revealLine);
      editor.setPosition({ lineNumber: revealLine, column: 1 });
    }
  };

  useEffect(() => {
    const ed = editorRef.current;
    if (ed && revealLine) {
      ed.revealLineInCenter(revealLine);
      ed.setPosition({ lineNumber: revealLine, column: 1 });
      ed.focus();
    }
  }, [revealLine]);

  return (
    <Editor
      value={value}
      language={language}
      path={path}
      theme={theme === "dark" ? "easyims-dark" : "easyims-light"}
      onChange={(v) => onChange?.(v ?? "")}
      onMount={onMount}
      loading={<Spinner />}
      options={{ ...common, readOnly }}
    />
  );
}

let diffViewers = 0;

export function DiffViewer({
  original,
  modified,
  language,
  path,
  sideBySide = true,
}: {
  original: string;
  modified: string;
  language: string;
  /** The file shown; a different one starts at the top again. */
  path?: string;
  /** false shows one unified (inline) column. */
  sideBySide?: boolean;
}) {
  const [theme] = useTheme();
  const editorRef = useRef<monaco.editor.IStandaloneDiffEditor | null>(null);

  // Each viewer owns its two models, under URIs no other viewer uses.
  // @monaco-editor/react creates them on mount and sets their text in place
  // when the content changes. Its own cleanup would dispose them while the
  // editor still shows them, which Monaco reports as "TextModel got disposed
  // before DiffEditorWidget model got reset", so it keeps them
  // (keepCurrent*Model) and this releases them: detached from the editor
  // first, disposed once the editor is gone (see lib/diffmodels.ts). Found by
  // URI, they are released even if the viewer goes before onMount ran.
  const [paths] = useState(() => diffModelPaths(++diffViewers));
  useEffect(
    () => () => {
      const editor = editorRef.current;
      editorRef.current = null;
      const model = (path: string) =>
        monaco.editor.getModel(monaco.Uri.parse(path));
      releaseDiffModels(editor, [model(paths.original), model(paths.modified)]);
    },
    [paths],
  );

  useEffect(() => {
    editorRef.current?.getModifiedEditor().setScrollTop(0);
  }, [path]);

  const onMount: DiffOnMount = (editor) => {
    editorRef.current = editor;
  };

  return (
    <DiffEditor
      original={original}
      modified={modified}
      language={language}
      originalModelPath={paths.original}
      modifiedModelPath={paths.modified}
      keepCurrentOriginalModel
      keepCurrentModifiedModel
      onMount={onMount}
      theme={theme === "dark" ? "easyims-dark" : "easyims-light"}
      loading={<Spinner />}
      options={{
        ...common,
        readOnly: true,
        renderSideBySide: sideBySide,
        minimap: { enabled: false },
        hideUnchangedRegions: {
          enabled: true,
          contextLineCount: 3,
          minimumLineCount: 4,
        },
        renderOverviewRuler: true,
      }}
    />
  );
}
