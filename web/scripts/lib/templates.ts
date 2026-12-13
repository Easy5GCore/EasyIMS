// The CSCF Kamailio templates (internal/ims/templates/kamailio_<role>) as the
// files a site has under /etc/kamailio_<role>, for scripts and tests that
// need realistic scripts. Plain TypeScript: Node runs it with its types stripped.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

export const ROLES = ["pcscf", "icscf", "scscf", "tas"] as const;
export type Role = (typeof ROLES)[number];

const TPL = join(dirname(fileURLToPath(import.meta.url)), "../../../internal/ims/templates");

/** renderGo renders a [[ ]]-delimited Go template crudely: every if takes its first branch, values become placeholders. */
export function renderGo(src: string): string {
  let out = "";
  const stack: boolean[] = [];
  const emitting = () => stack.every(Boolean);
  const re = /\[\[(-?)\s*(.*?)\s*(-?)\]\]/gs;
  let last = 0;
  let trimNext = false;
  for (let m: RegExpExecArray | null; (m = re.exec(src)); ) {
    let text = src.slice(last, m.index);
    if (trimNext) text = text.replace(/^\s+/, "");
    if (m[1] === "-") text = text.replace(/\s+$/, "");
    if (emitting()) out += text;
    last = m.index + m[0].length;
    trimNext = m[3] === "-";
    const act = m[2];
    if (/^(if|with|range)\b/.test(act)) stack.push(true);
    else if (/^else\b/.test(act)) stack[stack.length - 1] = false;
    else if (act === "end") stack.pop();
    else if (emitting()) {
      if (/^secret\b/.test(act)) out += "REDACTED";
      else if (/Port/.test(act)) out += "5060";
      else if (/^len\b/.test(act)) out += "1";
      else if (/IP$/.test(act)) out += "192.0.2.10";
      else if (/Domain|Realm/.test(act)) out += "ims.mnc001.mcc001.3gppnetwork.org";
      else if (/ResponseCode/.test(act)) out += "380";
      else out += "1";
    }
  }
  let tail = src.slice(last);
  if (trimNext) tail = tail.replace(/^\s+/, "");
  if (emitting()) out += tail;
  return out;
}

/** templateFiles reads a CSCF's templates, rendered, keyed by their path under /etc/kamailio_<role>. */
export function templateFiles(role: Role): { entry: string; files: Record<string, string> } {
  const dir = join(TPL, `kamailio_${role}`);
  const files: Record<string, string> = {};
  const walkDir = (d: string) => {
    for (const n of readdirSync(d)) {
      const p = join(d, n);
      if (statSync(p).isDirectory()) walkDir(p);
      else {
        let rel = relative(dir, p);
        let text = readFileSync(p, "utf8");
        if (rel.endsWith(".tmpl")) {
          rel = rel.slice(0, -5);
          text = renderGo(text);
        }
        files[rel] = text;
      }
    }
  };
  walkDir(dir);
  return { entry: `kamailio_${role}.cfg`, files };
}
