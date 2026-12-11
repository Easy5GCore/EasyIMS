import { useEffect, useRef } from "react";
import Editor, { DiffEditor, type OnMount } from "@monaco-editor/react";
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
  path?: string;
  /** false shows one unified (inline) column. */
  sideBySide?: boolean;
}) {
  const [theme] = useTheme();
  return (
    <DiffEditor
      original={original}
      modified={modified}
      language={language}
      originalModelPath={path ? `inmemory://live${path}` : undefined}
      modifiedModelPath={path ? `inmemory://draft${path}` : undefined}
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
