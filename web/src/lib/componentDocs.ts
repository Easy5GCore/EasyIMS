/**
 * The in-app documentation pages that explain each managed component, for the
 * documents menu on its Components page. Paths are "section/slug" under
 * web/src/docs; the generic pages (the Components guide, Configuration and
 * deploy) come from their front-matter routes, not from here.
 */
export const componentDocs: Record<string, string[]> = {
  pcscf: ['ims/architecture', 'ims/registration-and-security', 'ims/qos-and-policy', 'ims/wifi-calling', 'ims/dns-and-naming'],
  icscf: ['ims/architecture', 'ims/dns-and-naming', 'ims/subscribers-and-hss'],
  scscf: ['ims/architecture', 'ims/registration-and-security', 'ims/subscribers-and-hss', 'ims/charging'],
  tas: ['ims/architecture', 'ims/mmtel', 'ims/calls-and-media', 'ims/voicemail'],
  mmtel: ['ims/mmtel', 'ims/voicemail', 'ims/video-calls'],
  pyhss: ['ims/subscribers-and-hss', 'ims/architecture', 'ims/packet-core-integration'],
  chfgw: ['ims/charging', 'ims/packet-core-integration'],
  rtpengine: ['ims/calls-and-media', 'ims/video-calls', 'ims/architecture'],
  asterisk: ['pstn/overview', 'pstn/carriers', 'pstn/dids', 'pstn/rules-and-pbx', 'pstn/numbering-and-routes', 'pstn/short-codes', 'pstn/emergency'],
  voicemail: ['ims/voicemail', 'ims/mmtel'],
  conference: ['ims/calls-and-media', 'pstn/rules-and-pbx'],
  smsc: ['ims/sms-over-ims', 'ims/sending-sms'],
  mms: ['ims/mms'],
  mm1: ['ims/mms'],
  redis: ['operations/backup-and-restore', 'ims/architecture'],
  mariadb: ['operations/backup-and-restore', 'ims/architecture'],
  dns: ['ims/dns-and-naming', 'network/service-addresses'],
  hosts: ['ims/dns-and-naming', 'network/service-addresses'],
  chrony: ['operations/troubleshooting'],
  monitoring: ['operations/observability', 'operations/alerts'],
  grafana: ['operations/observability'],
}

/** "kamailio 6.0.5 ..." source strings to the URL they start with, if any. */
export function upstreamLinks(sources: string[] | undefined): { url: string; label: string }[] {
  const out: { url: string; label: string }[] = []
  for (const s of sources ?? []) {
    const m = /^(https?:\/\/\S+)/.exec(s)
    if (!m) continue
    const url = m[1]
    const path = url.replace(/^https?:\/\//, '')
    const host = path.split('/')[0]
    // The file or archive name makes the readable label.
    const last = path.split('/').filter(Boolean).pop() ?? host
    out.push({ url, label: `${last} (${host.replace(/^raw\.githubusercontent\.com$/, 'github.com')})` })
  }
  return out
}
