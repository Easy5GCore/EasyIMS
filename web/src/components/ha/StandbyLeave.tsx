import { useState } from "react";
import { LogOut } from "lucide-react";
import { Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input } from "@/components/ui";
import { ProgressSteps, PRODUCT } from "@/components/ha/shared";
import { LEAVE_PHRASE, leaveOutcome, typedOK, type LeaveResult } from "@/lib/hapage";
import { withBase } from "@/lib/env";

/**
 * leaveRequest runs the standby's Leave the pair (POST /api/v1/ha/leave):
 * the standby has no sessions, so the request carries the administrator's
 * credentials and a single-use CSRF token fetched just before.
 */
async function leaveRequest(body: { username: string; password: string; code: string; force: boolean; confirm: string; dry_run: boolean }): Promise<LeaveResult> {
  const t = await fetch(withBase("/api/v1/ha/leave/token"), { credentials: "same-origin", cache: "no-store" });
  if (!t.ok) throw new Error(`This node did not issue a token (HTTP ${t.status}): it may be an older version.`);
  const { csrf_token } = (await t.json()) as { csrf_token: string };
  let r: Response;
  try {
    r = await fetch(withBase("/api/v1/ha/leave"), {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf_token },
      body: JSON.stringify(body),
    });
  } catch {
    // The web UI restarts as a single node once the node left: the answer
    // may not come back. The page follows the node's role by itself.
    throw new Error("The connection dropped: after a leave this node's web UI restarts as a single node. This page moves to the sign-in when it is back.");
  }
  const data = await r.json().catch(() => null);
  if (!r.ok) throw new Error((data && (data.detail || data.title)) || `HTTP ${r.status}`);
  return data as LeaveResult;
}

/**
 * StandbyLeave is the standby page's Leave the pair: for a node whose pair
 * was dissolved on the other node, or which the other node replaced (or,
 * forced, the failed node before a Replace). It shows on a node that is not
 * active only (the standby page). The agent checks this node and asks the
 * peer on both paths; it refuses while the peer still hears this node.
 */
export function StandbyLeave({ node, peer }: { node: string; peer: string }) {
  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState<"" | "check" | "leave">("");
  const [error, setError] = useState<unknown>(null);
  const [result, setResult] = useState<LeaveResult | null>(null);
  const outcome = result ? leaveOutcome(result) : null;
  const force = outcome?.kind === "force";
  const done = outcome?.kind === "done";

  const run = async (dry: boolean) => {
    setBusy(dry ? "check" : "leave");
    setError(null);
    try {
      const r = await leaveRequest({ username, password, code, force: !dry && force, confirm: !dry && force ? typed : "", dry_run: dry });
      // A forced run keeps the force state (its result replaces the check's).
      setResult(r);
    } catch (e) {
      setError(e);
    } finally {
      setBusy("");
      setCode("");
    }
  };
  const close = (v: boolean) => {
    setOpen(v);
    if (!v) {
      setPassword("");
      setCode("");
      setTyped("");
      setError(null);
      setResult(null);
    }
  };
  const canSend = username.trim() !== "" && password !== "" && !busy && !done;

  return (
    <Card>
      <CardHeader
        title="Take this node out of the pair"
        description={`For a node whose pair was dissolved on ${peer ? `Node ${peer.toUpperCase()}` : "the other node"}, or which that node replaced. Afterwards Node ${node.toUpperCase()} serves nothing, starts no IMS service at boot and offers a join code again.`}
        actions={
          <Button variant="danger" onClick={() => setOpen(true)}>
            <LogOut className="size-4" /> Leave the pair…
          </Button>
        }
      />
      <Dialog
        open={open}
        onOpenChange={close}
        title={`Take Node ${node.toUpperCase()} out of its pair?`}
        description={`This node is not active. ${PRODUCT.agent} ha leave runs on it: the same as the command line.`}
        footer={
          done ? (
            <Button onClick={() => close(false)}>Close</Button>
          ) : (
            <>
              <Button onClick={() => close(false)}>Cancel</Button>
              <Button onClick={() => run(true)} loading={busy === "check"} disabled={!canSend}>
                Check first
              </Button>
              <Button variant="danger" onClick={() => run(false)} loading={busy === "leave"} disabled={!canSend || (force && !typedOK(typed, LEAVE_PHRASE))}>
                {force ? "Force the leave" : "Leave the pair"}
              </Button>
            </>
          )
        }
      >
        <div className="space-y-3 text-[13px]">
          <p>
            The HA controller and the IMS services stop here for good; the identity, the pair's keys and the HA state move to an archive under /var/lib/easyims/ha/left
            (never deleted); the pair link goes. The databases keep their contents: a new pairing or a Replace re-seeds them from the active node. Nothing is
            redeployed.
          </p>
          <p className="text-fg-muted">
            The other node is asked first. If it still hears this node, the leave is refused: dissolve the pair there, or Replace this node from it. This page has
            no sign-in: enter an administrator's credentials (checked against this node's copy of the users, with the sign-in's limits).
          </p>
          <div className="grid gap-3 sm:grid-cols-3">
            <Field label="Username">
              <Input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" disabled={done} />
            </Field>
            <Field label="Password">
              <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" disabled={done} />
            </Field>
            <Field label="One-time code" hint="If the account uses an authenticator app">
              <Input value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" inputMode="numeric" disabled={done} />
            </Field>
          </div>
          {outcome && outcome.kind !== "refused" && (
            <Callout tone={outcome.kind === "done" || outcome.kind === "ready" ? "info" : "warn"}>
              {outcome.kind === "force" ? (
                <>
                  <p>{outcome.text}</p>
                  <p className="mt-2">
                    Forcing leaves the pair with no standby; Node {(peer || "?").toUpperCase()}, when it returns, runs alone until you Replace this node from it or dissolve the pair
                    there.
                  </p>
                </>
              ) : (
                outcome.text
              )}
            </Callout>
          )}
          {force && !done && (
            <Field label={`Type "${LEAVE_PHRASE}" to force it`}>
              <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" />
            </Field>
          )}
          {result && <ProgressSteps progress={result.progress} compact />}
          <ErrorBox error={error} />
        </div>
      </Dialog>
    </Card>
  );
}
