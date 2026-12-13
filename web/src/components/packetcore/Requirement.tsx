import { useState, type ReactNode } from "react";
import { CheckCircle2, CircleAlert, CircleX, Copy, MinusCircle } from "lucide-react";
import { type Schemas } from "@/lib/api";
import { Badge, Button } from "@/components/ui";

// A row of the core requirements sheet (GET /packet-core), shared by the
// Packet core page and the Wi-Fi Calling page's setup checklist.

export type Requirement = Schemas["CoreRequirement"];
export type CoreCheck = Schemas["CoreCheck"];

/** ResultIcon is a check result: pass, warn, fail or skipped. */
export function ResultIcon({ r }: { r: CoreCheck["result"] }) {
  if (r === "pass") return <CheckCircle2 className="size-4 shrink-0 text-ok" aria-label="passed" />;
  if (r === "warn") return <CircleAlert className="size-4 shrink-0 text-warn" aria-label="warning" />;
  if (r === "fail") return <CircleX className="size-4 shrink-0 text-err" aria-label="failed" />;
  return <MinusCircle className="size-4 shrink-0 text-fg-subtle" aria-label="skipped" />;
}

/** useCopied copies text and remembers which button did it, briefly. */
export function useCopied() {
  const [copied, setCopied] = useState<string>();
  const copy = (key: string, text: string) => {
    void navigator.clipboard?.writeText(text);
    setCopied(key);
    setTimeout(() => setCopied(undefined), 1500);
  };
  return { copied, copy };
}

/** SnippetBlock is configuration to copy, with its title and file. */
export function SnippetBlock({
  id,
  title,
  file,
  text,
  copied,
  onCopy,
}: {
  id: string;
  title: string;
  file?: string;
  text: string;
  copied?: string;
  onCopy: (key: string, text: string) => void;
}) {
  return (
    <div className="overflow-hidden rounded-md border border-line">
      <div className="flex items-center justify-between gap-2 border-b border-line bg-surface-2 px-3 py-1.5">
        <span className="min-w-0 text-[12px]">
          {title}
          {file && <span className="mono ml-2 text-fg-muted">{file}</span>}
        </span>
        <Button size="sm" variant="ghost" onClick={() => onCopy(id, text)}>
          <Copy className="size-3.5" />
          {copied === id ? "Copied" : "Copy"}
        </Button>
      </div>
      <pre className="mono overflow-x-auto bg-surface px-3 py-2 text-[12px] leading-relaxed">
        {text}
      </pre>
    </div>
  );
}

/** RequirementBody is what a requirement says: why, the snippets, notes. */
export function RequirementBody({
  r,
  copied,
  onCopy,
  badge = true,
  extra,
}: {
  r: Requirement;
  copied?: string;
  onCopy: (key: string, text: string) => void;
  badge?: boolean;
  extra?: ReactNode;
}) {
  return (
    <div className="space-y-2">
      <p className="text-[12.5px] text-fg-muted">
        {badge && (
          <Badge tone="neutral" className="mr-2">
            {r.needed_for}
          </Badge>
        )}
        {r.why}
        {extra}
      </p>
      {r.snippets.map((s, i) => (
        <SnippetBlock
          key={i}
          id={`${r.id}-${i}`}
          title={s.title}
          file={s.file}
          text={s.text}
          copied={copied}
          onCopy={onCopy}
        />
      ))}
      {r.notes.length > 0 && (
        <ul className="list-disc space-y-1 pl-5 text-[12.5px] text-fg-muted">
          {r.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
