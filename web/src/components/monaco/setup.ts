// Monaco is bundled locally (the UI's CSP allows no CDNs). This module wires
// the workers, the EasyIMS theme and the Kamailio, INI, hosts and DNS zone
// grammars. Import it once before rendering an editor.
import * as monaco from "monaco-editor";
import { loader } from "@monaco-editor/react";
import EditorWorker from "monaco-editor/esm/vs/editor/editor.worker?worker";
import JsonWorker from "monaco-editor/esm/vs/language/json/json.worker?worker";
import YamlWorker from "monaco-yaml/yaml.worker?worker";
import { configureMonacoYaml } from "monaco-yaml";

self.MonacoEnvironment = {
  getWorker(_id: string, label: string) {
    if (label === "yaml") return new YamlWorker();
    if (label === "json") return new JsonWorker();
    return new EditorWorker();
  },
};

loader.config({ monaco });

configureMonacoYaml(monaco, {
  enableSchemaRequest: false,
  validate: true,
  completion: true,
  hover: true,
});

/* Kamailio configuration language. */
const kamailioKeywords = [
  "if",
  "else",
  "switch",
  "case",
  "default",
  "break",
  "while",
  "return",
  "exit",
  "drop",
  "route",
  "request_route",
  "reply_route",
  "onreply_route",
  "failure_route",
  "branch_route",
  "event_route",
  "onsend_route",
  "and",
  "or",
  "not",
  "true",
  "false",
  "yes",
  "no",
  "on",
  "off",
];

monaco.languages.register({
  id: "kamailio",
  extensions: [".cfg"],
  aliases: ["Kamailio"],
});
monaco.languages.setMonarchTokensProvider("kamailio", {
  keywords: kamailioKeywords,
  tokenizer: {
    root: [
      [
        /^\s*#!(define|trydef|redefine|ifdef|ifndef|ifexp|else|endif|subst|substdef|substdefs|include_file|import_file|defenv|defenvs)\b/,
        "keyword.directive",
      ],
      [/^\s*(include_file|import_file)\b/, "keyword.directive"],
      [/^\s*#.*$/, "comment"],
      [/\/\/.*$/, "comment"],
      [/\/\*/, "comment", "@comment"],
      [/\b(loadmodule|modparam|loadpath|mpath)\b/, "keyword.module"],
      [/^\s*[a-z_][a-z0-9_.]*(?=\s*=)/, "variable.core"],
      [/\$\(?[a-zA-Z_][\w.]*(\([^)]*\))?(\{[^}]*\})?\)?/, "variable.pv"],
      [/\$[a-zA-Z_]+/, "variable.pv"],
      [/"([^"\\]|\\.)*"/, "string"],
      [/'([^'\\]|\\.)*'/, "string"],
      [/\b(0x[0-9a-fA-F]+|\d+)\b/, "number"],
      [/\b[A-Z][A-Z0-9_]{2,}\b/, "constant"],
      [
        /[a-zA-Z_][\w]*(?=\s*\()/,
        { cases: { "@keywords": "keyword", "@default": "function" } },
      ],
      [
        /[a-zA-Z_][\w]*/,
        { cases: { "@keywords": "keyword", "@default": "identifier" } },
      ],
      [/[{}()[\]]/, "@brackets"],
      [/[=!<>]=?|&&|\|\||[+\-*/%]|=~/, "operator"],
    ],
    comment: [
      [/[^/*]+/, "comment"],
      [/\*\//, "comment", "@pop"],
      [/[/*]/, "comment"],
    ],
  },
} as monaco.languages.IMonarchLanguage);
monaco.languages.setLanguageConfiguration("kamailio", {
  comments: { lineComment: "#", blockComment: ["/*", "*/"] },
  brackets: [
    ["{", "}"],
    ["(", ")"],
    ["[", "]"],
  ],
  autoClosingPairs: [
    { open: "{", close: "}" },
    { open: "(", close: ")" },
    { open: "[", close: "]" },
    { open: '"', close: '"' },
  ],
  folding: { markers: { start: /^\s*#!ifn?def\b/, end: /^\s*#!endif\b/ } },
});

/* INI / systemd / rtpengine.conf / my.cnf */
monaco.languages.register({ id: "ini", extensions: [".ini", ".conf", ".cnf"] });
monaco.languages.setMonarchTokensProvider("ini", {
  tokenizer: {
    root: [
      [/^\s*[#;].*$/, "comment"],
      [/^\s*\[[^\]]*\]/, "keyword.section"],
      [/^\s*[\w.\-]+(?=\s*=)/, "variable.core"],
      [/=/, "operator"],
      [/"([^"\\]|\\.)*"/, "string"],
      [/\b\d+\b/, "number"],
      [/\b(yes|no|true|false|on|off)\b/i, "keyword"],
    ],
  },
});

monaco.languages.register({ id: "hosts" });
monaco.languages.setMonarchTokensProvider("hosts", {
  tokenizer: {
    root: [
      [/#.*$/, "comment"],
      [/^\s*[0-9a-fA-F:.]+/, "number"],
      [/[\w.\-]+/, "identifier"],
    ],
  },
});

monaco.languages.register({ id: "dns" });
monaco.languages.setMonarchTokensProvider("dns", {
  tokenizer: {
    root: [
      [/;.*$/, "comment"],
      [/^\$\w+/, "keyword.directive"],
      [/\b(IN|SOA|NS|A|AAAA|CNAME|NAPTR|SRV|TXT|PTR|MX)\b/, "keyword"],
      [/"([^"\\]|\\.)*"/, "string"],
      [/\b\d+\b/, "number"],
    ],
  },
});

monaco.languages.register({ id: "nftables" });
monaco.languages.setMonarchTokensProvider("nftables", {
  tokenizer: {
    root: [
      [/#.*$/, "comment"],
      [
        /\b(table|chain|set|map|type|hook|priority|policy|accept|drop|reject|counter|ct|state|iif|oif|iifname|oifname|ip|ip6|tcp|udp|dport|sport|saddr|daddr|meta|l4proto|define|include|flush|ruleset|inet|filter|input|output|forward|established|related|new|invalid|log|prefix|limit|rate)\b/,
        "keyword",
      ],
      [/"([^"\\]|\\.)*"/, "string"],
      [/\$[\w]+/, "variable.pv"],
      [/\b\d+(\.\d+){0,3}(\/\d+)?\b/, "number"],
    ],
  },
});

// FRR's configuration (frr.conf, the Dynamic routing Advanced snippet).
monaco.languages.register({ id: "frr" });
monaco.languages.setMonarchTokensProvider("frr", {
  tokenizer: {
    root: [
      [/^\s*!.*$/, "comment"],
      [/«secret:[^»]*»/, "variable.pv"],
      [
        /^\s*(router|interface|address-family|exit-address-family|exit|key chain|key|route-map|bfd|profile|peer|line|frr)\b/,
        "keyword.section",
      ],
      [
        /\b(neighbor|network|redistribute|ip|ipv6|prefix-list|ospf|bgp|area|remote-as|description|password|permit|deny|match|set|seq|le|ge|maximum-prefix|timers|update-source|ebgp-multihop|graceful-restart|log|hostname|no|passive-interface|authentication|message-digest-key|key-string|cryptographic-algorithm|cost|hello-interval|dead-interval|mtu-ignore|max-metric|router-id|activate|soft-reconfiguration|inbound|shutdown)\b/,
        "keyword",
      ],
      [/\b\d+(\.\d+){3}(\/\d+)?\b/, "number"],
      [/\b[0-9a-fA-F:]+::[0-9a-fA-F:]*(\/\d+)?\b/, "number"],
      [/\b\d+\b/, "number"],
    ],
  },
});

// Editor themes in EasyRMM's palette: the dark editor sits on the canvas like
// the other code wells, the light one on the white surface.
monaco.editor.defineTheme("easyims-dark", {
  base: "vs-dark",
  inherit: true,
  rules: [
    { token: "comment", foreground: "6b778b", fontStyle: "italic" },
    { token: "keyword", foreground: "c4a7ff" },
    { token: "keyword.directive", foreground: "f0a35e", fontStyle: "bold" },
    { token: "keyword.module", foreground: "22d3ee" },
    { token: "keyword.section", foreground: "22d3ee", fontStyle: "bold" },
    { token: "variable.core", foreground: "6a9dff" },
    { token: "variable.pv", foreground: "f9d76e" },
    { token: "string", foreground: "86e5a4" },
    { token: "number", foreground: "f6a6c1" },
    { token: "constant", foreground: "f0a35e" },
    { token: "function", foreground: "82d2ff" },
    { token: "operator", foreground: "9aa6b8" },
    { token: "identifier", foreground: "e6ebf2" },
  ],
  colors: {
    "editor.background": "#0b0f17",
    "editor.foreground": "#e6ebf2",
    "editorLineNumber.foreground": "#4a5871",
    "editorLineNumber.activeForeground": "#9aa6b8",
    "editor.lineHighlightBackground": "#121824",
    "editor.lineHighlightBorder": "#00000000",
    "editor.selectionBackground": "#24406e",
    "editor.inactiveSelectionBackground": "#1a2a45",
    "editorCursor.foreground": "#4f8cff",
    "editorIndentGuide.background1": "#1c2433",
    "editorGutter.background": "#0b0f17",
    "editorWidget.background": "#121824",
    "editorWidget.border": "#243044",
    "editorHoverWidget.background": "#121824",
    "editorHoverWidget.border": "#243044",
    "diffEditor.insertedTextBackground": "#16a34a33",
    "diffEditor.removedTextBackground": "#dc262633",
    "diffEditor.insertedLineBackground": "#16a34a1a",
    "diffEditor.removedLineBackground": "#dc26261a",
    "scrollbarSlider.background": "#33415a88",
    "scrollbarSlider.hoverBackground": "#33415aaa",
    "minimap.background": "#0b0f17",
  },
});

monaco.editor.defineTheme("easyims-light", {
  base: "vs",
  inherit: true,
  rules: [
    { token: "comment", foreground: "8a94a6", fontStyle: "italic" },
    { token: "keyword", foreground: "7c3aed" },
    { token: "keyword.directive", foreground: "b45309", fontStyle: "bold" },
    { token: "keyword.module", foreground: "0e7490" },
    { token: "keyword.section", foreground: "0e7490", fontStyle: "bold" },
    { token: "variable.core", foreground: "1d4ed8" },
    { token: "variable.pv", foreground: "a16207" },
    { token: "string", foreground: "15803d" },
    { token: "number", foreground: "be185d" },
    { token: "constant", foreground: "c2410c" },
    { token: "function", foreground: "0369a1" },
    { token: "operator", foreground: "5b6678" },
    { token: "identifier", foreground: "0f172a" },
  ],
  colors: {
    "editor.background": "#ffffff",
    "editor.foreground": "#0f172a",
    "editorLineNumber.foreground": "#a3adbd",
    "editorLineNumber.activeForeground": "#5b6678",
    "editor.lineHighlightBackground": "#f4f6f9",
    "editor.lineHighlightBorder": "#00000000",
    "editor.selectionBackground": "#cfe0ff",
    "editor.inactiveSelectionBackground": "#e7efff",
    "editorCursor.foreground": "#2563eb",
    "editorIndentGuide.background1": "#eef2f7",
    "editorGutter.background": "#ffffff",
    "editorWidget.background": "#ffffff",
    "editorWidget.border": "#dde3ea",
    "editorHoverWidget.background": "#ffffff",
    "editorHoverWidget.border": "#dde3ea",
    "diffEditor.insertedTextBackground": "#16a34a26",
    "diffEditor.removedTextBackground": "#dc262626",
    "diffEditor.insertedLineBackground": "#16a34a14",
    "diffEditor.removedLineBackground": "#dc262614",
    "scrollbarSlider.background": "#c5ced988",
    "scrollbarSlider.hoverBackground": "#c5ced9cc",
    "minimap.background": "#ffffff",
  },
});

/** Highlights «secret:NAME» placeholders as locked tokens. */
export function decorateSecrets(editor: monaco.editor.ICodeEditor) {
  const model = editor.getModel();
  if (!model) return () => {};
  let ids: string[] = [];
  const update = () => {
    const matches = model.findMatches(
      "«secret:[A-Za-z0-9_.\\-]+»",
      false,
      true,
      false,
      null,
      false,
    );
    ids = model.deltaDecorations(
      ids,
      matches.map((m) => ({
        range: m.range,
        options: {
          inlineClassName: "eims-secret",
          hoverMessage: {
            value:
              "Stored secret — the real value is kept encrypted and inserted only when the file is written. Change it under **System → Secrets**.",
          },
        },
      })),
    );
  };
  update();
  const sub = model.onDidChangeContent(update);
  return () => sub.dispose();
}

export { monaco };
