import { useEffect, useRef } from "react";
import Editor, { DiffEditor, type DiffOnMount, type OnMount } from "@monaco-editor/react";
import "./setup";
import { decorateSecrets, monaco } from "./setup";
import { Spinner } from "@/components/ui";
import { useTheme } from "@/lib/theme";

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

  // Each viewer owns its two models. @monaco-editor/react creates them on
  // mount (without model paths, so no other viewer shares or reuses them)
  // and sets their text in place when the content changes. Its own cleanup
  // disposes them while the editor still shows them, which Monaco reports
  // as "TextModel got disposed before DiffEditorWidget model got reset", so
  // it keeps them (keepCurrent*Model) and this releases them: reset, then
  // dispose. React runs a parent's cleanup before its children's when it
  // removes them, so this comes before the library disposes the editor.
  useEffect(
    () => () => {
      const editor = editorRef.current;
      editorRef.current = null;
      const models = editor?.getModel();
      try {
        editor?.setModel(null);
      } catch {
        // Already disposed: it no longer watches the models.
      }
      models?.original.dispose();
      models?.modified.dispose();
    },
    [],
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
