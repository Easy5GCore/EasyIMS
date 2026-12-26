import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link2, Unlink } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { keysScopeHelp, scopeWord } from "@/lib/coreimport";
import { fmtRelative } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  ErrorBox,
  Field,
  Input,
} from "@/components/ui";
import { useLiveQuery } from "@/lib/live";

/** useCoreLink is the link to the EasyOpen5GS core (never the token). */
export function useCoreLink() {
  const can = useCan();
  return useLiveQuery({
    topic: "status:core-link",
    queryKey: ["core-link"],
    queryFn: () => unwrap(api.GET("/packet-core/link")),
    enabled: can("config.read"),
    refetchInterval: 5000,
  });
}

/**
 * CoreLinkCard pairs EasyIMS with an EasyOpen5GS core so subscribers can be
 * imported from it over the core's API. The pairing link is made on
 * EasyOpen5GS (IMS, Pair with EasyIMS); what the link may do (its scopes) is
 * fixed there when it is made.
 */
export function CoreLinkCard() {
  const can = useCan();
  const qc = useQueryClient();
  const { data: link } = useCoreLink();
  const [text, setText] = useState("");
  const [confirm, setConfirm] = useState(false);
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["core-link"] });
    void qc.invalidateQueries({ queryKey: ["core-import-preview"] });
  };
  const pair = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/packet-core/link/pair", { body: { pairing_link: text.trim() } }),
      ),
    onSuccess: () => {
      setText("");
      refresh();
    },
  });
  const unlink = useMutation({
    mutationFn: () => unwrap(api.DELETE("/packet-core/link")),
    onSuccess: () => {
      setConfirm(false);
      refresh();
    },
  });
  if (!link) return null;
  const write = can("config.write");
  return (
    <Card>
      <CardHeader
        title="Link an EasyOpen5GS core"
        description="Pairs EasyIMS with an EasyOpen5GS core over its API, so the core's subscribers can be imported in one click (Subscribers, Import from core). The pairing only reads subscribers: the core's IMS settings stay editable on the core."
        actions={
          link.linked ? (
            <Badge tone="ok">linked</Badge>
          ) : (
            <Badge>not linked</Badge>
          )
        }
      />
      <div className="space-y-3 p-4">
        <ErrorBox error={pair.error ?? unlink.error} />
        {!link.linked ? (
          <>
            <Field
              label="Pairing link"
              hint="On EasyOpen5GS open IMS, Pair with EasyIMS, tick Let EasyIMS copy SIM keys (needed to import), and copy the pairing link (it starts with eo5glink://). It works once and expires. EasyIMS checks the core's certificate authority against the pin inside the link before it sends the code."
            >
              <Input
                className="mono"
                autoComplete="off"
                spellCheck={false}
                placeholder="eo5glink://core.example.net:8443?v=1&code=…&pin=sha256:…"
                value={text}
                onChange={(e) => setText(e.target.value)}
                disabled={!write}
              />
            </Field>
            <div className="flex justify-end">
              <Button
                disabled={!write || text.trim().length < 12}
                loading={pair.isPending}
                onClick={() => pair.mutate()}
                title="Check the core's CA against the pin, exchange the one-time code for a link token and store it encrypted. No IMS settings are sent."
              >
                <Link2 className="size-4" /> Connect
              </Button>
            </div>
          </>
        ) : (
          <>
            <dl className="grid grid-cols-[10rem_1fr] gap-x-4 gap-y-1.5 text-[13px]">
              <dt className="text-fg-muted">Core</dt>
              <dd className="mono">
                {link.core_ui_url ? (
                  <a className="text-accent underline" href={link.core_ui_url} target="_blank" rel="noreferrer">
                    {link.core_url}
                  </a>
                ) : (
                  link.core_url
                )}
                {link.core_version && (
                  <span className="text-fg-muted"> · {link.core_version}</span>
                )}
              </dd>
              {(link.nodes ?? []).length > 0 && (
                <>
                  <dt
                    className="text-fg-muted"
                    title="The core is a high-availability pair. Only its active node serves the link; EasyIMS tries the node that answered last first and moves to the other one when a node says it is the standby or can't be reached. Each node's CA comes from the core's manifest, so no new pairing is needed after a switchover."
                  >
                    Core nodes
                  </dt>
                  <dd>
                    <ul className="space-y-0.5">
                      {(link.nodes ?? []).map((n) => (
                        <li key={n.node}>
                          <span className="font-medium">Node {n.node}</span>{" "}
                          <span className="mono">{n.url}</span>
                          {n.hostname && (
                            <span className="text-fg-muted"> · {n.hostname}</span>
                          )}
                          {n.role && (
                            <span className="text-fg-muted"> · {n.role}</span>
                          )}
                          {link.active_node === n.node && (
                            <span className="text-ok"> · answering the link</span>
                          )}
                        </li>
                      ))}
                    </ul>
                  </dd>
                </>
              )}
              <dt className="text-fg-muted">Last contact</dt>
              <dd title="EasyIMS sends the core a heartbeat every minute so it does not show the link as unreachable.">
                {link.last_contact ? fmtRelative(link.last_contact) : "not yet"}
                {link.last_error && (
                  <span className="text-err"> · {link.last_error}</span>
                )}
              </dd>
              <dt className="text-fg-muted">The link may</dt>
              <dd>
                <ul className="list-disc pl-4">
                  {link.scopes.map((s) => (
                    <li key={s} title={s}>
                      {scopeWord(s)}
                    </li>
                  ))}
                </ul>
              </dd>
              <dt className="text-fg-muted">Paired by</dt>
              <dd>{link.paired_by}</dd>
            </dl>
            {!link.can_copy_keys && (
              <Callout tone="warn" title="This link cannot copy SIM keys">
                {keysScopeHelp} Until then the preview works but an import
                does not.
              </Callout>
            )}
            <div className="flex justify-end">
              <Button
                variant="outline"
                disabled={!write || link.import_running}
                onClick={() => setConfirm(true)}
                title="Tell the core, then forget the link token. Subscribers already imported stay."
              >
                <Unlink className="size-4" /> Unlink
              </Button>
            </div>
            <Confirm
              open={confirm}
              onOpenChange={setConfirm}
              title="Unlink from the core?"
              confirmLabel="Unlink"
              danger
              loading={unlink.isPending}
              onConfirm={() => unlink.mutate()}
            >
              EasyIMS tells the core, then forgets the link token. Subscribers
              already imported stay in EasyIMS, and nothing on either side is
              deleted. To import again, make a new pairing link.
            </Confirm>
          </>
        )}
      </div>
    </Card>
  );
}
