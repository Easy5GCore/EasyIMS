import { useState } from "react";
import { Eye, EyeOff, KeyRound } from "lucide-react";
import { ApiError, appHeaders } from "@/lib/api";
import { CopyButton } from "@/components/apidocs/common";
import { Button, Field, Input, Segmented } from "@/components/ui";
import { fmtBytes } from "@/lib/utils";
import { withBase } from "@/lib/env";

/** Backup passphrases are at least this long (internal/backupfmt). */
export const MIN_PASSPHRASE = 12;

// No look-alike characters (0/o, 1/l/i): the passphrase is often copied
// by hand.
const alphabet = "abcdefghjkmnpqrstuvwxyz23456789";

/** generatePassphrase returns 6 groups of 5 random characters (about 148 bits). */
export function generatePassphrase(): string {
  const n = 30;
  const out: string[] = [];
  const buf = new Uint32Array(n * 2);
  crypto.getRandomValues(buf);
  // Rejection sampling keeps every character equally likely.
  const limit = Math.floor(0x100000000 / alphabet.length) * alphabet.length;
  for (const v of buf) {
    if (out.length === n) break;
    if (v < limit) out.push(alphabet[v % alphabet.length]);
  }
  while (out.length < n) {
    const [v] = crypto.getRandomValues(new Uint32Array(1));
    if (v < limit) out.push(alphabet[v % alphabet.length]);
  }
  return out.join("").replace(/(.{5})(?=.)/g, "$1-");
}

export type NewPassphrase = {
  value: string;
  repeat: string;
  generated: boolean;
  saved: boolean;
};

export const emptyPassphrase: NewPassphrase = {
  value: "",
  repeat: "",
  generated: false,
  saved: false,
};

/** passphraseProblem says why a new passphrase can't be used yet ("" when it can). */
export function passphraseProblem(p: NewPassphrase): string {
  if (p.value.length < MIN_PASSPHRASE)
    return `At least ${MIN_PASSPHRASE} characters.`;
  if (!p.generated && p.repeat !== p.value)
    return "The two passphrases don't match.";
  if (!p.saved) return "Confirm you saved the passphrase.";
  return "";
}

/**
 * NewPassphraseFields asks for the passphrase a new backup is encrypted
 * with: generated (shown, with a copy button) or typed twice, and a
 * confirmation that it was saved, since nothing can open the backup
 * without it.
 */
export function NewPassphraseFields({
  value,
  onChange,
}: {
  value: NewPassphrase;
  onChange: (p: NewPassphrase) => void;
}) {
  const [shown, setShown] = useState(false);
  const visible = shown || value.generated;
  return (
    <div className="space-y-3">
      <Field
        label="Passphrase"
        hint={
          <>
            Encrypts the backup (age, scrypt). At least {MIN_PASSPHRASE}{" "}
            characters. EasyIMS doesn't keep it: store it in a password
            manager. A generated one is about 148 random bits.
          </>
        }
      >
        <div className="flex items-center gap-2">
          <Input
            className="mono"
            type={visible ? "text" : "password"}
            autoComplete="new-password"
            spellCheck={false}
            value={value.value}
            onChange={(e) =>
              onChange({
                ...value,
                value: e.target.value,
                generated: false,
                saved: false,
              })
            }
          />
          <Button
            variant="ghost"
            size="icon"
            title={visible ? "Hide" : "Show"}
            aria-label={visible ? "Hide the passphrase" : "Show the passphrase"}
            onClick={() => setShown(!shown)}
            disabled={value.generated}
          >
            {visible ? (
              <EyeOff className="size-4" />
            ) : (
              <Eye className="size-4" />
            )}
          </Button>
          {value.generated && <CopyButton text={value.value} />}
          <Button
            size="sm"
            onClick={() =>
              onChange({
                value: generatePassphrase(),
                repeat: "",
                generated: true,
                saved: false,
              })
            }
          >
            <KeyRound className="size-3.5" /> Generate
          </Button>
        </div>
      </Field>
      {!value.generated && (
        <Field label="Repeat the passphrase">
          <Input
            className="mono"
            type={visible ? "text" : "password"}
            autoComplete="new-password"
            spellCheck={false}
            value={value.repeat}
            onChange={(e) => onChange({ ...value, repeat: e.target.value })}
          />
        </Field>
      )}
      <label className="flex items-start gap-2 text-[13px]">
        <input
          type="checkbox"
          className="mt-0.5 accent-accent"
          checked={value.saved}
          onChange={(e) => onChange({ ...value, saved: e.target.checked })}
        />
        <span>
          I saved this passphrase somewhere safe. Without it the backup can't
          be opened, by anyone.
        </span>
      </label>
    </div>
  );
}

/**
 * PassphraseInput asks for what opens an existing backup: its passphrase
 * or, for backups made on a schedule to an age public key, the age identity
 * file (the text of the file is the value).
 */
export function PassphraseInput({
  value,
  onChange,
  hint,
}: {
  value: string;
  onChange: (v: string) => void;
  hint?: string;
}) {
  const [shown, setShown] = useState(false);
  const [mode, setMode] = useState<"passphrase" | "identity">(
    value.includes("AGE-SECRET-KEY-") ? "identity" : "passphrase",
  );
  const [fileName, setFileName] = useState("");
  return (
    <div className="space-y-3">
      <Segmented
        value={mode}
        onChange={(m) => {
          setMode(m);
          setFileName("");
          onChange("");
        }}
        options={[
          { value: "passphrase", label: "Passphrase" },
          { value: "identity", label: "Age identity file" },
        ]}
      />
      {mode === "passphrase" ? (
        <Field
          label="Passphrase"
          hint={hint ?? "The passphrase the backup was made with."}
        >
          <div className="flex items-center gap-2">
            <Input
              className="mono"
              type={shown ? "text" : "password"}
              autoComplete="off"
              spellCheck={false}
              value={value}
              onChange={(e) => onChange(e.target.value)}
            />
            <Button
              variant="ghost"
              size="icon"
              title={shown ? "Hide" : "Show"}
              aria-label={shown ? "Hide the passphrase" : "Show the passphrase"}
              onClick={() => setShown(!shown)}
            >
              {shown ? (
                <EyeOff className="size-4" />
              ) : (
                <Eye className="size-4" />
              )}
            </Button>
          </div>
        </Field>
      ) : (
        <Field
          label="Age identity file"
          hint={
            fileName
              ? `${fileName} is read in your browser and sent only to open this backup; it is not kept.`
              : "The secret key file that goes with the age public key the backup was made to (a text file with an AGE-SECRET-KEY line)."
          }
        >
          <Input
            type="file"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (!f) return;
              setFileName(f.name);
              void f.text().then((t) => onChange(t));
            }}
          />
        </Field>
      )}
    </div>
  );
}

/**
 * uploadFile streams a file to an upload endpoint (the body is the file
 * itself), reporting progress, and returns the JSON answer.
 */
export function uploadFile<T>(
  path: string,
  file: File,
  onProgress?: (done: number, total: number) => void,
): Promise<T> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", withBase("/api/v1") + path);
    const h = new Headers();
    appHeaders("POST", h);
    h.forEach((v, k) => xhr.setRequestHeader(k, v));
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    // Header values are Latin-1: other characters in the name become _.
    xhr.setRequestHeader(
      "X-Filename",
      file.name.replace(/[^\x20-\x7e]/g, "_").slice(0, 255),
    );
    xhr.upload.onprogress = (e) => onProgress?.(e.loaded, e.total);
    xhr.onload = () => {
      let body: { detail?: string; title?: string } | undefined;
      try {
        body = JSON.parse(xhr.responseText);
      } catch {
        body = undefined;
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(body as T);
        return;
      }
      if (xhr.status === 401)
        window.dispatchEvent(new CustomEvent("easyims:unauthorized"));
      reject(
        new ApiError(
          xhr.status,
          body?.detail || body?.title || `HTTP ${xhr.status}`,
        ),
      );
    };
    xhr.onerror = () =>
      reject(new Error("The upload failed: the connection was lost."));
    xhr.send(file);
  });
}

/** UploadProgress is a thin progress bar for an upload. */
export function UploadProgress({
  done,
  total,
}: {
  done: number;
  total: number;
}) {
  const pct = total > 0 ? Math.min(100, (done / total) * 100) : 0;
  return (
    <div className="space-y-1">
      <div className="h-1.5 overflow-hidden rounded-full bg-surface-3">
        <div
          className="h-full rounded-full bg-accent transition-[width]"
          style={{ width: `${pct}%` }}
        />
      </div>
      <p className="text-xs text-fg-muted tabular-nums">
        {fmtBytes(done)} of {fmtBytes(total)} uploaded
        {pct >= 100 && " · checking"}
      </p>
    </div>
  );
}

/** The restore in progress, kept for the restore page (it outlives the sign-in). */
export const RESTORE_KEY = "easyims-restore";

export type RestoreTicket = { id: string; token: string; host: string };

export function readRestoreTicket(): RestoreTicket | null {
  try {
    const v = sessionStorage.getItem(RESTORE_KEY);
    return v ? (JSON.parse(v) as RestoreTicket) : null;
  } catch {
    return null;
  }
}
