#!/usr/bin/env python3
"""Generates the EasyIMS Grafana dashboards (ADR-0019).

The JSON in internal/observability/dashboards is committed; edit this script
and run it to change the dashboards:

    python3 scripts/gen-dashboards.py internal/observability/dashboards

Then run go test ./internal/observability/: every metric a query uses must
be listed in internal/observability/testdata/metrics.txt.
"""
import json
import sys

OUT = sys.argv[1]
DS = {"type": "prometheus", "uid": "easyims-prometheus"}
RI = "$__rate_interval"

CMD = {  # Diameter command codes seen at the HSS
    "300": "UAR (Cx)", "301": "SAR (Cx)", "302": "LIR (Cx)", "303": "MAR (Cx)",
    "304": "RTR (Cx)", "305": "PPR (Cx)", "306": "UDR (Sh)", "307": "PUR (Sh)",
    "308": "SNR (Sh)", "309": "PNR (Sh)", "316": "ULR (S6a)", "317": "CLR (S6a)",
    "318": "AIR (S6a)", "321": "PUR (S6a)", "323": "NOR (S6a)", "324": "ECR (S13)",
    "272": "CCR (Gx)", "265": "AAR (Rx)", "258": "RAR", "275": "STR", "274": "ASR",
    "280": "DWR", "257": "CER",
}
APP = {"16777216": "Cx", "16777217": "Sh", "16777236": "Rx", "16777238": "Gx",
       "16777251": "S6a", "16777252": "S13", "4": "Gy/Ro", "0": "Base"}


def rename(mapping):
    return [{"matcher": {"id": "byName", "options": k},
             "properties": [{"id": "displayName", "value": v}]} for k, v in mapping.items()]


class Board:
    def __init__(self, uid, title, description, tags):
        self.d = {
            "uid": uid, "title": title, "description": description,
            "tags": ["easyims"] + tags, "timezone": "browser", "editable": False,
            "graphTooltip": 1, "schemaVersion": 39, "version": 1,
            "time": {"from": "now-6h", "to": "now"}, "refresh": "30s",
            "fiscalYearStartMonth": 0, "liveNow": False,
            "annotations": {"list": []},
            "links": [{"title": "EasyIMS dashboards", "type": "dashboards", "tags": ["easyims"],
                       "asDropdown": True, "includeVars": False, "keepTime": True,
                       "targetBlank": False, "icon": "external link", "tooltip": "", "url": ""}],
            "templating": {"list": []}, "panels": [],
        }
        self.id = 0
        self.x = 0
        self.y = 0
        self.rowh = 0

    def var(self, name, label, query, current):
        self.d["templating"]["list"].append({
            "name": name, "label": label, "type": "query", "datasource": DS,
            "query": {"query": query, "refId": "PrometheusVariableQueryEditor-VariableQuery", "qryType": 1},
            "definition": query, "refresh": 1, "sort": 1, "includeAll": False, "multi": False,
            "current": {"text": current, "value": current}, "options": [], "hide": 0, "regex": "",
        })

    def _place(self, w, h):
        if self.x + w > 24:
            self.y += self.rowh
            self.x, self.rowh = 0, 0
        pos = {"h": h, "w": w, "x": self.x, "y": self.y}
        self.x += w
        self.rowh = max(self.rowh, h)
        return pos

    def row(self, title):
        if self.x:
            self.y += self.rowh
        self.x, self.rowh = 0, 0
        self.id += 1
        self.d["panels"].append({"type": "row", "title": title, "collapsed": False, "id": self.id,
                                 "gridPos": {"h": 1, "w": 24, "x": 0, "y": self.y}, "panels": []})
        self.y += 1

    def _targets(self, targets, instant=False):
        out = []
        for i, t in enumerate(targets):
            expr, legend = t if isinstance(t, tuple) else (t, "")
            tt = {"refId": chr(65 + i), "datasource": DS, "expr": expr, "legendFormat": legend or "__auto",
                  "range": not instant, "instant": instant, "editorMode": "code"}
            out.append(tt)
        return out

    def ts(self, title, desc, targets, unit="short", w=12, h=8, stack=False, bars=False, minv=0, maxv=None,
           overrides=None, decimals=None):
        self.id += 1
        custom = {"drawStyle": "bars" if bars else "line", "lineWidth": 1, "fillOpacity": 80 if bars else 12,
                  "gradientMode": "none", "showPoints": "never", "spanNulls": False,
                  "lineInterpolation": "linear", "axisBorderShow": False, "axisPlacement": "auto",
                  "stacking": {"mode": "normal" if stack else "none", "group": "A"},
                  "thresholdsStyle": {"mode": "off"}}
        defaults = {"unit": unit, "custom": custom, "color": {"mode": "palette-classic"},
                    "thresholds": {"mode": "absolute", "steps": [{"color": "green", "value": None}]}}
        if minv is not None:
            defaults["min"] = minv
        if maxv is not None:
            defaults["max"] = maxv
        if decimals is not None:
            defaults["decimals"] = decimals
        self.d["panels"].append({
            "type": "timeseries", "title": title, "description": desc, "id": self.id, "datasource": DS,
            "gridPos": self._place(w, h),
            "fieldConfig": {"defaults": defaults, "overrides": overrides or []},
            "options": {"legend": {"displayMode": "list", "placement": "bottom", "showLegend": True, "calcs": []},
                        "tooltip": {"mode": "multi", "sort": "desc"}},
            "targets": self._targets(targets),
        })

    def stat(self, title, desc, expr, unit="short", w=4, h=4, mappings=None, steps=None, color="value",
             graph=False, decimals=None, legend=""):
        self.id += 1
        defaults = {"unit": unit, "noValue": "no data", "mappings": mappings or [],
                    "color": {"mode": "thresholds"},
                    "thresholds": {"mode": "absolute", "steps": steps or [{"color": "blue", "value": None}]}}
        if decimals is not None:
            defaults["decimals"] = decimals
        targets = expr if isinstance(expr, list) else [(expr, legend)]
        self.d["panels"].append({
            "type": "stat", "title": title, "description": desc, "id": self.id, "datasource": DS,
            "gridPos": self._place(w, h),
            "fieldConfig": {"defaults": defaults, "overrides": []},
            "options": {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "colorMode": color, "graphMode": "area" if graph else "none", "textMode": "auto",
                        "justifyMode": "auto", "orientation": "auto", "wideLayout": True,
                        "showPercentChange": False},
            "targets": self._targets(targets, instant=not graph),
        })

    def bargauge(self, title, desc, targets, unit="short", w=12, h=8, overrides=None):
        self.id += 1
        self.d["panels"].append({
            "type": "bargauge", "title": title, "description": desc, "id": self.id, "datasource": DS,
            "gridPos": self._place(w, h),
            "fieldConfig": {"defaults": {"unit": unit, "noValue": "none", "min": 0, "color": {"mode": "palette-classic"},
                                         "thresholds": {"mode": "absolute", "steps": [{"color": "green", "value": None}]}},
                            "overrides": overrides or []},
            "options": {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "orientation": "horizontal", "displayMode": "gradient", "showUnfilled": True,
                        "valueMode": "color", "namePlacement": "auto", "sizing": "auto", "minVizHeight": 16,
                        "minVizWidth": 8, "maxVizHeight": 300},
            "targets": self._targets(targets, instant=True),
        })

    def save(self, name):
        with open(f"{OUT}/{name}", "w") as f:
            json.dump(self.d, f, indent=2, ensure_ascii=False)
            f.write("\n")


UPMAP = [{"type": "value", "options": {"0": {"text": "DOWN", "color": "red", "index": 0},
                                       "1": {"text": "UP", "color": "green", "index": 1}}}]
UPSTEPS = [{"color": "red", "value": None}, {"color": "green", "value": 1}]
ACTIVEMAP = [{"type": "value", "options": {"0": {"text": "not active", "color": "red", "index": 0},
                                           "1": {"text": "active", "color": "green", "index": 1}}}]


def up(b, title, sel, desc):
    b.stat(title, desc, f"max(up{{{sel}}})", mappings=UPMAP, steps=UPSTEPS, color="background")


def kam(name, role):
    return f'kamailio_{name}{{role="{role}"}}'


def rate(m):
    return f"sum(rate({m}[{RI}]))"


def avg_ms(total, count, sel=""):
    # Average from a running total and a count, over the rate window.
    return f"sum(rate({total}{sel}[{RI}])) / sum(rate({count}{sel}[{RI}]))"


ROLES = [("pcscf", "P-CSCF"), ("icscf", "I-CSCF"), ("scscf", "S-CSCF")]
CLASSES = ["2xx", "3xx", "4xx", "5xx", "6xx"]
CLASS_COLORS = {"2xx": "green", "3xx": "blue", "4xx": "orange", "5xx": "red", "6xx": "purple"}


def class_overrides():
    return [{"matcher": {"id": "byName", "options": c},
             "properties": [{"id": "color", "value": {"mode": "fixed", "fixedColor": col}}]}
            for c, col in CLASS_COLORS.items()]


# ---------------------------------------------------------------- overview
b = Board("easyims-overview", "IMS overview",
          "Registrations, calls, SIP responses, Diameter, media, HSS and host at a glance. "
          "Every figure comes from the IMS functions' own metrics, scraped by the local Prometheus.",
          ["ims", "overview"])
b.row("Service health")
up(b, "P-CSCF", 'job="kamailio",role="pcscf"', "Prometheus can read the P-CSCF's statistics (Kamailio xhttp_prom).")
up(b, "I-CSCF", 'job="kamailio",role="icscf"', "Prometheus can read the I-CSCF's statistics (Kamailio xhttp_prom).")
up(b, "S-CSCF", 'job="kamailio",role="scscf"', "Prometheus can read the S-CSCF's statistics (Kamailio xhttp_prom).")
up(b, "HSS", 'job="pyhss"', "Prometheus can read the pyHSS metric service (pyhss-metric.service).")
up(b, "Media", 'job="rtpengine"', "Prometheus can read rtpengine's /metrics.")
up(b, "Host", 'job="node"', "Prometheus can read the host metrics (node exporter).")
b.row("Now")
b.stat("Registered IMPUs", "Public user identities registered at the S-CSCF (ims_usrloc_scscf active_impus).",
       "sum(kamailio_ims_usrloc_scscf_active_impus)")
b.stat("Registered contacts", "Contacts bound to registered IMPUs at the S-CSCF (ims_usrloc_scscf active_contacts).",
       "sum(kamailio_ims_usrloc_scscf_active_contacts)")
b.stat("P-CSCF contacts", "UE contacts registered through the P-CSCF (ims_usrloc_pcscf registered_contacts).",
       "sum(kamailio_ims_usrloc_pcscf_registered_contacts)")
b.stat("Active calls (P-CSCF dialogs)",
       "Confirmed dialogs at the P-CSCF (ims_dialog). A call between two UEs on this IMS has one dialog per UE leg, so it counts twice.",
       'sum(kamailio_dialog_ng_active{role="pcscf"})')
b.stat("Media sessions", "Calls rtpengine is relaying media for (rtpengine_sessions, own).",
       'sum(rtpengine_sessions{type="own"})')
b.stat("INVITE answer ratio (1 h)",
       "2xx answers to INVITE received by the P-CSCF divided by INVITEs it received, over the last hour. "
       "Re-INVITEs and both legs of local calls are included, so read it as a trend.",
       'sum(increase(kamailio_core_rcv_replies_2xx_invite{role="pcscf"}[1h])) / sum(increase(kamailio_core_rcv_requests_invite{role="pcscf"}[1h]))',
       unit="percentunit", decimals=1,
       steps=[{"color": "red", "value": None}, {"color": "orange", "value": 0.5}, {"color": "green", "value": 0.8}])
b.row("Registrations")
b.ts("Registrations", "Registered identities and contacts at the S-CSCF and the P-CSCF.", [
    ("sum(kamailio_ims_usrloc_scscf_active_impus)", "S-CSCF IMPUs"),
    ("sum(kamailio_ims_usrloc_scscf_active_contacts)", "S-CSCF contacts"),
    ("sum(kamailio_ims_usrloc_pcscf_registered_impus)", "P-CSCF IMPUs"),
    ("sum(kamailio_ims_usrloc_pcscf_registered_contacts)", "P-CSCF contacts"),
])
b.ts("REGISTER traffic", "REGISTER requests received by the P-CSCF, and registrations the S-CSCF accepted or rejected.", [
    (rate(kam("core_rcv_requests_register", "pcscf")), "REGISTER received (P-CSCF)"),
    (rate("kamailio_ims_registrar_scscf_accepted_regs"), "accepted (S-CSCF)"),
    (rate("kamailio_ims_registrar_scscf_rejected_regs"), "rejected (S-CSCF)"),
], unit="reqps")
b.row("Calls")
b.ts("Dialogs", "Confirmed and early dialogs (ims_dialog) at the P-CSCF and the S-CSCF.", [
    ("sum by (role) (kamailio_dialog_ng_active)", "{{role}} confirmed"),
    ("sum by (role) (kamailio_dialog_ng_early)", "{{role}} early"),
])
b.ts("Call attempts and answers (P-CSCF)",
     "INVITEs received by the P-CSCF, and the final replies to INVITE it received: 2xx answers and 4xx–6xx failures.", [
    (rate(kam("core_rcv_requests_invite", "pcscf")), "INVITE received"),
    (rate(kam("core_rcv_replies_2xx_invite", "pcscf")), "2xx answers"),
    (f'sum(rate(kamailio_core_rcv_replies_4xx_invite{{role="pcscf"}}[{RI}])) + sum(rate(kamailio_core_rcv_replies_5xx_invite{{role="pcscf"}}[{RI}])) + sum(rate(kamailio_core_rcv_replies_6xx_invite{{role="pcscf"}}[{RI}]))', "4xx–6xx failures"),
], unit="reqps")
b.row("SIP final responses by class")
for role, name in ROLES:
    b.ts(name, f"Transactions the {name} completed, by final response class (tmx). Stateless replies are on the CSCF dashboard.",
         [(f'sum(rate(kamailio_tmx_{c}_transactions{{role="{role}"}}[{RI}]))', c) for c in CLASSES],
         unit="reqps", w=8, stack=True, bars=True, overrides=class_overrides())
b.row("Diameter")
b.ts("Cx answers received", "Answers the I-CSCF (UAA, LIA) and the S-CSCF (MAA, SAA) received from the HSS.", [
    (rate("kamailio_ims_icscf_uar_replies_received"), "UAA (I-CSCF)"),
    (rate("kamailio_ims_icscf_lir_replies_received"), "LIA (I-CSCF)"),
    (rate("kamailio_ims_auth_mar_replies_received"), "MAA (S-CSCF)"),
    (rate("kamailio_ims_registrar_scscf_sar_replies_received"), "SAA (S-CSCF)"),
], unit="reqps", w=8)
b.ts("Cx response time", "Average time from request to answer over the rate window (milliseconds, as Kamailio measures it).", [
    (avg_ms("kamailio_ims_icscf_uar_replies_response_time", "kamailio_ims_icscf_uar_replies_received"), "UAR"),
    (avg_ms("kamailio_ims_icscf_lir_replies_response_time", "kamailio_ims_icscf_lir_replies_received"), "LIR"),
    (avg_ms("kamailio_ims_auth_mar_replies_response_time", "kamailio_ims_auth_mar_replies_received"), "MAR"),
    (avg_ms("kamailio_ims_registrar_scscf_sar_replies_response_time", "kamailio_ims_registrar_scscf_sar_replies_received"), "SAR"),
], unit="ms", w=8)
b.ts("Diameter timeouts", "Requests that got no answer in time: Cx (UAR, LIR, MAR, SAR), Rx (AAR) and every Diameter request per CSCF (cdp).", [
    (f"sum(increase(kamailio_ims_icscf_uar_timeouts[{RI}])) + sum(increase(kamailio_ims_icscf_lir_timeouts[{RI}]))", "UAR+LIR"),
    (f"sum(increase(kamailio_ims_auth_mar_timeouts[{RI}])) + sum(increase(kamailio_ims_registrar_scscf_sar_timeouts[{RI}]))", "MAR+SAR"),
    (f"sum(increase(kamailio_ims_qos_registration_aar_timeouts[{RI}])) + sum(increase(kamailio_ims_qos_media_aar_timeouts[{RI}]))", "AAR (Rx)"),
    (f"sum by (role) (increase(kamailio_cdp_timeout[{RI}]))", "all, {{role}}"),
], w=8, bars=True)
b.ts("Rx requests (P-CSCF to PCRF)", "AARs the P-CSCF sent for registrations and for call media, and how many failed.", [
    (rate("kamailio_ims_qos_registration_aars"), "registration AARs"),
    (rate("kamailio_ims_qos_media_aars"), "media AARs"),
    (rate("kamailio_ims_qos_failed_registration_aars"), "failed registration AARs"),
    (rate("kamailio_ims_qos_failed_media_aars"), "failed media AARs"),
], unit="reqps", w=8)
b.ts("Rx response time", "Average AAR response time over the rate window (milliseconds).", [
    (avg_ms("kamailio_ims_qos_registration_aar_response_time", "kamailio_ims_qos_registration_aar_replies_received"), "registration AAR"),
    (avg_ms("kamailio_ims_qos_media_aar_response_time", "kamailio_ims_qos_media_aar_replies_received"), "media AAR"),
], unit="ms", w=8)
b.ts("Rx sessions", "Rx sessions open at the PCRF: one per registration and one per call's media.", [
    ("sum(kamailio_ims_qos_active_registration_rx_sessions)", "registration"),
    ("sum(kamailio_ims_qos_active_media_rx_sessions)", "media"),
], w=8)
b.row("Media")
b.ts("Media sessions", "Calls rtpengine relays media for.", [('sum(rtpengine_sessions{type="own"})', "sessions")], w=6)
b.ts("MOS", "Average MOS of the samples taken in the window. rtpengine computes MOS from RTCP, so it needs RTCP from both sides of a call.", [
    (f"sum(increase(rtpengine_mos_total[{RI}])) / sum(increase(rtpengine_mos_samples_total[{RI}]))", "MOS"),
], unit="none", w=6, minv=1, maxv=5, decimals=2)
b.ts("Jitter", "Average jitter reported in RTCP receiver reports (milliseconds).", [
    (f"sum(increase(rtpengine_jitter_total[{RI}])) / sum(increase(rtpengine_jitter_samples_total[{RI}]))", "jitter"),
], unit="ms", w=6)
b.ts("Packet loss", "Average fraction lost reported in RTCP receiver reports (percent).", [
    (f"sum(increase(rtpengine_packetloss_total[{RI}])) / sum(increase(rtpengine_packetloss_samples_total[{RI}]))", "loss"),
], unit="percent", w=6)
b.row("HSS")
b.ts("HSS requests by command", "Diameter requests pyHSS answered, by command.", [
    (f"sum by (diameter_cmd_code) (rate(prom_diam_request_count_application_id_total[{RI}]))", "{{diameter_cmd_code}}"),
], unit="reqps", overrides=rename(CMD))
b.ts("HSS request errors", "Requests pyHSS failed to answer because of an error while handling them, by command.", [
    (f"sum by (diameter_cmd_code) (rate(prom_diam_response_count_application_id_fail_total[{RI}]))", "{{diameter_cmd_code}}"),
], unit="reqps", overrides=rename(CMD))
b.row("Host")
b.ts("CPU", "CPU time in use, all cores.", [
    (f'100 * (1 - avg(rate(node_cpu_seconds_total{{mode="idle"}}[{RI}])))', "CPU busy"),
], unit="percent", w=6, maxv=100)
b.ts("Memory", "Memory in use (total minus available).", [
    ("100 * (1 - sum(node_memory_MemAvailable_bytes) / sum(node_memory_MemTotal_bytes))", "memory used"),
], unit="percent", w=6, maxv=100)
b.ts("Disk space", "Space used on each file system.", [
    ('100 * (1 - node_filesystem_avail_bytes{fstype!~"tmpfs|ramfs|squashfs|overlay"} / node_filesystem_size_bytes{fstype!~"tmpfs|ramfs|squashfs|overlay"})', "{{mountpoint}}"),
], unit="percent", w=6, maxv=100)
b.ts("Network", "Traffic on each network interface (bits per second, received above the axis, sent below).", [
    (f'sum by (device) (rate(node_network_receive_bytes_total{{device!~"lo|veth.*|docker.*|br-.*"}}[{RI}])) * 8', "{{device}} in"),
    (f'-sum by (device) (rate(node_network_transmit_bytes_total{{device!~"lo|veth.*|docker.*|br-.*"}}[{RI}])) * 8', "{{device}} out"),
], unit="bps", w=6, minv=None)
b.save("ims-overview.json")

# ---------------------------------------------------------------- CSCFs
b = Board("easyims-cscf", "IMS: CSCFs",
          "One Kamailio CSCF in detail: SIP traffic, responses, transactions, TCP, memory and Diameter. Pick the CSCF at the top.",
          ["ims", "kamailio"])
b.var("role", "CSCF", "label_values(kamailio_core_rcv_requests, role)", "pcscf")
R = 'role="$role"'
b.row("$role")
up(b, "Statistics endpoint", f'job="kamailio",{R}', "Prometheus can read this CSCF's statistics (Kamailio xhttp_prom).")
b.stat("Uptime", "Time since this Kamailio instance started.", f"max(kamailio_uptime{{{R}}})", unit="s")
b.stat("Transactions in progress", "SIP transactions in progress (tmx active_transactions).", f"sum(kamailio_tmx_active_transactions{{{R}}})")
b.stat("Dialogs", "Confirmed dialogs (ims_dialog; the P-CSCF and the S-CSCF only).", f"sum(kamailio_dialog_ng_active{{{R}}})")
b.stat("TCP connections", "Open TCP connections.", f"sum(kamailio_tcp_current_opened_connections{{{R}}})")
b.stat("Shared memory used", "Shared memory in use, of the total Kamailio was started with.",
       f"sum(kamailio_shmem_real_used_size{{{R}}}) / sum(kamailio_shmem_total_size{{{R}}})", unit="percentunit", decimals=1,
       steps=[{"color": "green", "value": None}, {"color": "orange", "value": 0.7}, {"color": "red", "value": 0.9}])
b.row("SIP traffic")
methods = ["invite", "ack", "bye", "cancel", "register", "subscribe", "notify", "message", "options", "prack", "update", "info", "publish", "refer"]
b.ts("Requests received by method", "SIP requests this CSCF received, by method.",
     [(f"sum(rate(kamailio_core_rcv_requests_{m}{{{R}}}[{RI}]))", m.upper()) for m in methods], unit="reqps")
b.ts("Replies received by class", "SIP replies this CSCF received, by class.",
     [(f"sum(rate(kamailio_core_rcv_replies_{c}{{{R}}}[{RI}]))", c) for c in ["1xx"] + CLASSES],
     unit="reqps", stack=True, overrides=class_overrides())
b.ts("Final responses (stateful) by class", "Transactions this CSCF completed, by final response class (tmx).",
     [(f"sum(rate(kamailio_tmx_{c}_transactions{{{R}}}[{RI}]))", c) for c in CLASSES],
     unit="reqps", stack=True, bars=True, overrides=class_overrides())
b.ts("Stateless replies by class", "Replies this CSCF sent statelessly (sl), by class.",
     [(f"sum(rate(kamailio_sl_{c}_replies{{{R}}}[{RI}]))", c) for c in ["1xx", "2xx", "3xx", "4xx", "5xx", "6xx"]],
     unit="reqps", stack=True, bars=True, overrides=class_overrides())
codes = ["401", "403", "404", "408", "480", "481", "486", "487", "488"]
b.ts("Failure replies received by code", "Common 4xx replies this CSCF received.",
     [(f"sum(rate(kamailio_core_rcv_replies_{c}{{{R}}}[{RI}]))", c) for c in codes], unit="reqps")
b.ts("Errors and drops", "Requests and replies dropped or refused, malformed messages, and DNS failures.", [
    (f"sum(rate(kamailio_core_drop_requests{{{R}}}[{RI}]))", "dropped requests"),
    (f"sum(rate(kamailio_core_drop_replies{{{R}}}[{RI}]))", "dropped replies"),
    (f"sum(rate(kamailio_core_err_requests{{{R}}}[{RI}]))", "request errors"),
    (f"sum(rate(kamailio_core_err_replies{{{R}}}[{RI}]))", "reply errors"),
    (f"sum(rate(kamailio_core_bad_msg_hdr{{{R}}}[{RI}]))", "bad headers"),
    (f"sum(rate(kamailio_core_unsupported_methods{{{R}}}[{RI}]))", "unsupported methods"),
    (f"sum(rate(kamailio_sl_failures{{{R}}}[{RI}]))", "stateless send failures"),
    (f"sum(rate(kamailio_dns_failed_dns_request{{{R}}}[{RI}]))", "failed DNS lookups"),
], unit="reqps")
b.row("Transactions, TCP and memory")
b.ts("Transactions", "SIP transactions in progress and in memory (tmx).", [
    (f"sum(kamailio_tmx_active_transactions{{{R}}})", "active"),
    (f"sum(kamailio_tmx_inuse_transactions{{{R}}})", "in use"),
], w=8)
b.ts("TCP", "Open TCP connections, and connection failures per second.", [
    (f"sum(kamailio_tcp_current_opened_connections{{{R}}})", "open connections"),
    (f"sum(rate(kamailio_tcp_connect_failed{{{R}}}[{RI}]))", "connect failures/s"),
    (f"sum(rate(kamailio_tcp_con_reset{{{R}}}[{RI}]))", "resets/s"),
    (f"sum(rate(kamailio_tcp_con_timeout{{{R}}}[{RI}]))", "timeouts/s"),
    (f"sum(rate(kamailio_tcp_send_timeout{{{R}}}[{RI}]))", "send timeouts/s"),
], w=8)
b.ts("Shared memory", "Kamailio shared memory.", [
    (f"sum(kamailio_shmem_real_used_size{{{R}}})", "used"),
    (f"sum(kamailio_shmem_max_used_size{{{R}}})", "peak"),
    (f"sum(kamailio_shmem_total_size{{{R}}})", "total"),
], unit="bytes", w=8)
b.row("Diameter (cdp)")
b.ts("Diameter answers", "Diameter answers this CSCF received, and requests that timed out.", [
    (f"sum(rate(kamailio_cdp_replies_received{{{R}}}[{RI}]))", "answers"),
    (f"sum(rate(kamailio_cdp_timeout{{{R}}}[{RI}]))", "timeouts"),
], unit="reqps", w=8)
b.ts("Diameter response time", "Average answer time over the rate window (milliseconds).", [
    (avg_ms("kamailio_cdp_replies_response_time", "kamailio_cdp_replies_received", f"{{{R}}}"), "average"),
], unit="ms", w=8)
b.ts("Diameter queue", "Diameter messages waiting to be processed.", [
    (f"sum(kamailio_cdp_queuelength{{{R}}})", "queue"),
], w=8)
b.save("ims-cscf.json")

# ---------------------------------------------------------------- media
b = Board("easyims-media", "IMS: Media (rtpengine)",
          "rtpengine: sessions, packets, ports and voice quality from RTCP. Quality figures need RTCP to flow through rtpengine.",
          ["ims", "rtpengine", "media"])
b.row("Now")
up(b, "rtpengine", 'job="rtpengine"', "Prometheus can read rtpengine's /metrics.")
b.stat("Sessions", "Calls rtpengine relays media for.", 'sum(rtpengine_sessions{type="own"})')
b.stat("Ports in use", "Media ports in use, of the configured range.",
       "sum(rtpengine_ports_used) / sum(rtpengine_ports)", unit="percentunit", decimals=1,
       steps=[{"color": "green", "value": None}, {"color": "orange", "value": 0.7}, {"color": "red", "value": 0.9}])
b.stat("Average call length", "Average duration of the calls rtpengine has finished.", "max(rtpengine_call_duration_avg)", unit="s")
b.stat("MOS (1 h)", "Average MOS over the last hour (needs RTCP from both sides of a call).",
       "sum(increase(rtpengine_mos_total[1h])) / sum(increase(rtpengine_mos_samples_total[1h]))", unit="none", decimals=2,
       steps=[{"color": "red", "value": None}, {"color": "orange", "value": 3.5}, {"color": "green", "value": 4}])
b.stat("Uptime", "Time since rtpengine started.", "max(rtpengine_uptime_seconds)", unit="s")
b.row("Sessions and packets")
b.ts("Sessions", "Sessions rtpengine owns, and sessions it learned about from other rtpengine instances.", [
    ("sum by (type) (rtpengine_sessions)", "{{type}}"),
], w=8)
b.ts("Media streams", "Streams by where they are forwarded: userspace, in-kernel, or mixed.", [
    ("sum by (type) (rtpengine_mediastreams)", "{{type}}"),
], w=8)
b.ts("Closed sessions", "Sessions closed in the window, by reason.", [
    (f"sum by (reason) (increase(rtpengine_closed_sessions_total[{RI}]))", "{{reason}}"),
], w=8, bars=True, stack=True)
b.ts("Packets relayed", "RTP/RTCP packets relayed per second, in userspace and in the kernel.", [
    (f"sum by (type) (rate(rtpengine_packets_total[{RI}]))", "{{type}}"),
], unit="pps", w=8)
b.ts("Throughput", "Media relayed (bits per second).", [
    (f"sum by (type) (rate(rtpengine_bytes_total[{RI}])) * 8", "{{type}}"),
], unit="bps", w=8)
b.ts("Packet errors", "Packets rtpengine could not relay.", [
    (f"sum by (type) (rate(rtpengine_packet_errors_total[{RI}]))", "{{type}}"),
], unit="pps", w=8)
b.row("Voice quality (from RTCP)")
b.ts("MOS", "Average MOS of the samples in the window.", [
    (f"sum(increase(rtpengine_mos_total[{RI}])) / sum(increase(rtpengine_mos_samples_total[{RI}]))", "all interfaces"),
    (f"sum by (name) (increase(rtpengine_interface_mos_total[{RI}])) / sum by (name) (increase(rtpengine_interface_mos_samples_total[{RI}]))", "interface {{name}}"),
], unit="none", w=6, minv=1, maxv=5, decimals=2)
b.ts("Jitter", "Average jitter from RTCP receiver reports (milliseconds).", [
    (f"sum(increase(rtpengine_jitter_total[{RI}])) / sum(increase(rtpengine_jitter_samples_total[{RI}]))", "jitter"),
], unit="ms", w=6)
b.ts("Packet loss", "Average fraction lost from RTCP receiver reports (percent).", [
    (f"sum(increase(rtpengine_packetloss_total[{RI}])) / sum(increase(rtpengine_packetloss_samples_total[{RI}]))", "loss"),
], unit="percent", w=6)
b.ts("Round-trip time", "Average end-to-end round-trip time from RTCP (rtpengine reports microseconds).", [
    (f"sum(increase(rtpengine_rtt_e2e_total[{RI}])) / sum(increase(rtpengine_rtt_e2e_samples_total[{RI}])) / 1000", "end to end"),
], unit="ms", w=6)
b.row("Control (ng protocol) and ports")
b.ts("Control requests", "ng commands from the P-CSCF, by command.", [
    (f"sum by (request) (rate(rtpengine_requests_total[{RI}]))", "{{request}}"),
], unit="reqps", w=8)
b.ts("Control errors", "ng commands that failed.", [
    (f"sum by (proxy) (rate(rtpengine_errors_total[{RI}]))", "{{proxy}}"),
], unit="reqps", w=8)
b.ts("Media ports", "Media ports in use and free, per interface.", [
    ("sum by (name) (rtpengine_ports_used)", "{{name}} used"),
    ("sum by (name) (rtpengine_ports_free)", "{{name}} free"),
], w=8)
b.save("ims-media.json")

# ---------------------------------------------------------------- HSS / Diameter
b = Board("easyims-diameter", "IMS: HSS and Diameter",
          "pyHSS (Cx, Sh) and the CSCFs' Diameter: Cx from the I-CSCF and the S-CSCF, Rx from the P-CSCF.",
          ["ims", "hss", "diameter"])
b.row("HSS (pyHSS)")
up(b, "HSS metrics", 'job="pyhss"', "Prometheus can read the pyHSS metric service (pyhss-metric.service).")
b.stat("Requests/s", "Diameter requests pyHSS is answering.",
       f"sum(rate(prom_diam_request_count_application_id_total[{RI}]))", unit="reqps", graph=True)
b.stat("Request errors/s", "Requests pyHSS failed to answer because of an error while handling them.",
       f"sum(rate(prom_diam_response_count_application_id_fail_total[{RI}]))", unit="reqps", graph=True,
       steps=[{"color": "green", "value": None}, {"color": "orange", "value": 0.01}])
b.stat("Authentication events (24 h)", "Unknown users, resyncs and disabled users pyHSS saw in the last day.",
       "sum(increase(prom_diam_auth_event_count_total[24h]))", decimals=0)
b.ts("Requests by command", "Diameter requests pyHSS answered, by command.", [
    (f"sum by (diameter_cmd_code) (rate(prom_diam_request_count_application_id_total[{RI}]))", "{{diameter_cmd_code}}"),
], unit="reqps", overrides=rename(CMD))
b.ts("Requests by application", "Diameter requests pyHSS answered, by application.", [
    (f"sum by (diameter_application_id) (rate(prom_diam_request_count_application_id_total[{RI}]))", "{{diameter_application_id}}"),
], unit="reqps", overrides=rename(APP))
b.ts("Answered requests by command", "Requests pyHSS answered without an error.", [
    (f"sum by (diameter_cmd_code) (rate(prom_diam_response_count_application_id_successful_total[{RI}]))", "{{diameter_cmd_code}}"),
], unit="reqps", overrides=rename(CMD))
b.ts("Request errors by command", "Requests pyHSS failed to answer because of an error while handling them.", [
    (f"sum by (diameter_cmd_code) (rate(prom_diam_response_count_application_id_fail_total[{RI}]))", "{{diameter_cmd_code}}"),
], unit="reqps", overrides=rename(CMD))
b.bargauge("Authentication events (time range)", "Authentication events pyHSS logged in the selected time range, by event.", [
    ("sum by (event) (increase(prom_diam_auth_event_count_total[$__range]))", "{{event}}"),
], w=24, h=6)
b.row("Cx at the CSCFs")
b.ts("Cx answers", "Answers the I-CSCF (UAA, LIA) and the S-CSCF (MAA, SAA) received.", [
    (rate("kamailio_ims_icscf_uar_replies_received"), "UAA"),
    (rate("kamailio_ims_icscf_lir_replies_received"), "LIA"),
    (rate("kamailio_ims_auth_mar_replies_received"), "MAA"),
    (rate("kamailio_ims_registrar_scscf_sar_replies_received"), "SAA"),
], unit="reqps", w=8)
b.ts("Cx response time", "Average answer time over the rate window (milliseconds).", [
    (avg_ms("kamailio_ims_icscf_uar_replies_response_time", "kamailio_ims_icscf_uar_replies_received"), "UAR"),
    (avg_ms("kamailio_ims_icscf_lir_replies_response_time", "kamailio_ims_icscf_lir_replies_received"), "LIR"),
    (avg_ms("kamailio_ims_auth_mar_replies_response_time", "kamailio_ims_auth_mar_replies_received"), "MAR"),
    (avg_ms("kamailio_ims_registrar_scscf_sar_replies_response_time", "kamailio_ims_registrar_scscf_sar_replies_received"), "SAR"),
], unit="ms", w=8)
b.ts("Cx timeouts", "Cx requests that got no answer in time.", [
    (f"sum(increase(kamailio_ims_icscf_uar_timeouts[{RI}]))", "UAR"),
    (f"sum(increase(kamailio_ims_icscf_lir_timeouts[{RI}]))", "LIR"),
    (f"sum(increase(kamailio_ims_auth_mar_timeouts[{RI}]))", "MAR"),
    (f"sum(increase(kamailio_ims_registrar_scscf_sar_timeouts[{RI}]))", "SAR"),
], w=8, bars=True, stack=True)
b.row("Rx at the P-CSCF")
b.ts("AARs", "AA-Requests the P-CSCF sent to the PCRF, and their outcome.", [
    (rate("kamailio_ims_qos_registration_aars"), "registration"),
    (rate("kamailio_ims_qos_successful_registration_aars"), "registration, successful"),
    (rate("kamailio_ims_qos_failed_registration_aars"), "registration, failed"),
    (rate("kamailio_ims_qos_media_aars"), "media"),
    (rate("kamailio_ims_qos_successful_media_aars"), "media, successful"),
    (rate("kamailio_ims_qos_failed_media_aars"), "media, failed"),
], unit="reqps", w=8)
b.ts("AAR response time and timeouts", "Average AAR answer time (milliseconds) and AARs that timed out.", [
    (avg_ms("kamailio_ims_qos_registration_aar_response_time", "kamailio_ims_qos_registration_aar_replies_received"), "registration AAR time"),
    (avg_ms("kamailio_ims_qos_media_aar_response_time", "kamailio_ims_qos_media_aar_replies_received"), "media AAR time"),
    (f"sum(increase(kamailio_ims_qos_registration_aar_timeouts[{RI}])) + sum(increase(kamailio_ims_qos_media_aar_timeouts[{RI}]))", "timeouts"),
], unit="ms", w=8, overrides=[{"matcher": {"id": "byName", "options": "timeouts"},
                               "properties": [{"id": "unit", "value": "short"}, {"id": "custom.axisPlacement", "value": "right"},
                                              {"id": "custom.drawStyle", "value": "bars"}]}])
b.ts("Rx sessions and aborts", "Open Rx sessions, and Abort-Session-Requests the PCRF sent.", [
    ("sum(kamailio_ims_qos_active_registration_rx_sessions)", "registration sessions"),
    ("sum(kamailio_ims_qos_active_media_rx_sessions)", "media sessions"),
    (f"sum(increase(kamailio_ims_qos_asrs[{RI}]))", "ASRs"),
], w=8)
b.row("Diameter stack (cdp) per CSCF")
b.ts("Answers per CSCF", "Diameter answers each CSCF received.", [
    (f"sum by (role) (rate(kamailio_cdp_replies_received[{RI}]))", "{{role}}"),
], unit="reqps", w=8)
b.ts("Response time per CSCF", "Average Diameter answer time per CSCF (milliseconds).", [
    (f"sum by (role) (rate(kamailio_cdp_replies_response_time[{RI}])) / sum by (role) (rate(kamailio_cdp_replies_received[{RI}]))", "{{role}}"),
], unit="ms", w=8)
b.ts("Timeouts and queue per CSCF", "Diameter timeouts and queued messages per CSCF.", [
    (f"sum by (role) (increase(kamailio_cdp_timeout[{RI}]))", "{{role}} timeouts"),
    ("sum by (role) (kamailio_cdp_queuelength)", "{{role}} queue"),
], w=8)
b.save("ims-diameter.json")

# ---------------------------------------------------------------- PSTN breakout
TRUNK = 'resource=~"carrier-.+"'
STATEMAP = [{"type": "value", "options": {"0": {"text": "unknown", "color": "orange", "index": 0},
                                          "1": {"text": "OFFLINE", "color": "red", "index": 1},
                                          "2": {"text": "online", "color": "green", "index": 2}}}]
REGMAP = [{"type": "value", "options": {"0": {"text": "unregistered", "color": "orange", "index": 0},
                                        "1": {"text": "registered", "color": "green", "index": 1},
                                        "2": {"text": "REJECTED", "color": "red", "index": 2}}}]
b = Board("easyims-pstn", "IMS: PSTN breakout",
          "The PSTN gateway (Asterisk): calls and channels, and each carrier trunk's state, registration and load. "
          "Trunks are the carrier-<id> endpoints of PSTN Breakout; ims is the gateway's side towards the IMS.",
          ["pstn", "asterisk"])
b.row("Gateway")
up(b, "Gateway metrics", 'job="asterisk"', "Prometheus can read the PSTN gateway's metrics (Asterisk res_prometheus).")
b.stat("Gateway service", "Whether asterisk.service is active (node exporter systemd collector).",
       'max(node_systemd_unit_state{name="asterisk.service",state="active"})', mappings=ACTIVEMAP, steps=UPSTEPS,
       color="background")
b.stat("Calls now", "Calls in progress through the gateway (each has an IMS and a carrier leg).", "sum(asterisk_calls_count)")
b.stat("Channels now", "Channels (call legs) open in the gateway.", "sum(asterisk_channels_count)")
b.stat("Calls in range", "Calls the gateway handled in the dashboard's time range: PSTN calls both ways and short codes.",
       "sum(increase(asterisk_calls_sum[$__range]))", decimals=0)
b.stat("Uptime", "Time since the gateway started.", "max(asterisk_core_uptime_seconds)", unit="s")
b.ts("Calls and channels", "Calls, channels and bridges in the gateway.", [
    ("sum(asterisk_calls_count)", "calls"), ("sum(asterisk_channels_count)", "channels"),
    ("sum(asterisk_bridges_count)", "bridges"),
], w=12)
b.ts("Call rate", "New calls per minute through the gateway.", [
    (f"sum(rate(asterisk_calls_sum[{RI}])) * 60", "calls / min"),
], w=12, decimals=1)
b.row("Carrier trunks")
b.stat("Trunk state", "Each trunk's endpoint state. With keepalives (qualify) on, OFFLINE means the carrier stopped answering "
       "OPTIONS; with them off a trunk always shows online.",
       [(f"max by (resource) (asterisk_endpoints_state{{{TRUNK}}})", "{{resource}}")],
       mappings=STATEMAP, steps=UPSTEPS, color="background", w=12, h=5)
b.stat("Trunk registration", "Registration of each trunk that registers (registration authentication); "
       "IP-authenticated trunks don't appear.",
       [("max by (domain, username) (asterisk_pjsip_outbound_registration_status)", "{{domain}}")],
       mappings=REGMAP, steps=UPSTEPS, color="background", w=12, h=5)
b.ts("Channels per trunk", "Channels each carrier trunk carries; compare with the trunk's channel limit in PSTN Breakout.", [
    (f"sum by (resource) (asterisk_endpoints_channels_count{{{TRUNK}}})", "{{resource}}"),
], w=12, stack=True)
b.ts("IMS side", "Channels between the gateway and the IMS (calls to and from subscribers, short codes included), and "
     "the IMS endpoint's state (2: online).", [
    ('sum(asterisk_endpoints_channels_count{resource="ims"})', "channels"),
    ('max(asterisk_endpoints_state{resource="ims"})', "state"),
], w=12)
b.save("ims-pstn.json")

# ---------------------------------------------------------------- SMS
IFACES = {"matcher": {"id": "byName", "options": "sip3gpp"}}
b = Board("easyims-sms", "IMS: SMS",
          "SMS over IMS through the built-in SMSC (VectorCore SMSC): messages in and out per interface, the "
          "store-and-forward queue and retries, delivery reports. sip3gpp is SMS over IMS (ISC from the S-CSCF), "
          "smpp is applications and EasyIMS's test messages, internal is status reports the SMSC generates.",
          ["sms", "smsc"])
b.row("SMSC")
up(b, "SMSC metrics", 'job="smsc"', "Prometheus can read the SMSC's metrics (its API port).")
b.stat("SMSC service", "Whether vectorcore-smsc.service is active (node exporter systemd collector).",
       'max(node_systemd_unit_state{name="vectorcore-smsc.service",state="active"})', mappings=ACTIVEMAP, steps=UPSTEPS,
       color="background")
b.stat("Waiting now", "Messages in the store-and-forward queue: the recipient is not registered or did not answer.",
       "sum(smsc_store_forward_queued)", steps=[{"color": "green", "value": None}, {"color": "orange", "value": 1},
                                                {"color": "red", "value": 100}])
b.stat("Received in range", "Messages the SMSC accepted in the dashboard's time range, all interfaces.",
       "sum(increase(smsc_messages_in_total[$__range]))", decimals=0)
b.stat("Delivered in range", "Messages the SMSC handed on in the dashboard's time range (an MT MESSAGE the UE accepted, "
       "or a hand-off over SMPP).", "sum(increase(smsc_messages_out_total[$__range]))", decimals=0)
b.stat("Expired", "Messages that waited longer than the queue lifetime and were dropped (since the SMSC started).",
       "sum(smsc_store_forward_expired)", steps=[{"color": "green", "value": None}, {"color": "orange", "value": 1}])
b.ts("Messages in", "Messages accepted per second, by the interface they came in on.", [
    (f"sum by (interface) (rate(smsc_messages_in_total[{RI}]))", "{{interface}}"),
], unit="cps", w=12)
b.ts("Messages out", "Messages delivered per second, by the interface they left on.", [
    (f"sum by (interface) (rate(smsc_messages_out_total[{RI}]))", "{{interface}}"),
], unit="cps", w=12)
b.ts("Queue", "Messages waiting, and retry attempts in each interval. A queue that only grows means recipients "
     "never register, or MT delivery fails: see the SMS page's queue for the reason.", [
    ("sum(smsc_store_forward_queued)", "waiting"),
    (f"sum(increase(smsc_store_forward_retried_total[{RI}]))", "retries"),
], w=12)
b.ts("Delivery reports", "Delivery reports per second by interface and result (DELIVRD, FAILED, EXPIRED, UNDELIV).", [
    (f"sum by (interface, status) (rate(smsc_delivery_reports_total[{RI}]))", "{{interface}} {{status}}"),
], unit="cps", w=12)
b.ts("SMPP sessions", "SMPP sessions bound to the SMSC (EasyIMS's test messages bind only while sending).", [
    ("sum(smsc_smpp_sessions_connected)", "sessions"),
], w=12, h=6)
b.save("ims-sms.json")

# ---------------------------------------------------------------- MMTel
TAS = 'role="tas"'
b = Board("easyims-mmtel", "IMS: MMTel services",
          "The MMTel TAS (kamailio-tas) and easyims-mmtel: call decisions per service, forwarding and barring "
          "outcomes, decision latency, phones' Ut (XCAP) traffic and authentication, and conferences. Empty while "
          "MMTel is off.",
          ["mmtel", "tas", "ut", "conference"])
b.row("Services")
up(b, "TAS", 'job="kamailio",' + TAS, "Prometheus can read the TAS's statistics (Kamailio xhttp_prom).")
up(b, "easyims-mmtel", 'job="mmtel"', "Prometheus can read easyims-mmtel's metrics.")
b.stat("Subscribers with services", "Subscribers that have a supplementary-service document.",
       "max(easyims_mmtel_documents)", decimals=0)
b.stat("Phones registered for Ut", "Registered phone addresses that may use Ut without a password.",
       "max(easyims_mmtel_ut_bindings)", decimals=0)
b.stat("Decisions in range", "Calls the TAS asked easyims-mmtel about in the dashboard's time range.",
       "sum(increase(easyims_mmtel_decisions_total[$__range]))", decimals=0)
b.stat("Decision errors in range", "Decisions that failed; those calls continued without supplementary services.",
       "sum(increase(easyims_mmtel_decide_errors_total[$__range]))", decimals=0,
       steps=[{"color": "green", "value": None}, {"color": "red", "value": 1}])
b.ts("Decisions by action", "What the TAS did with calls: continue unchanged, divert (forward), reject "
     "(barring, anonymous rejection, Do Not Disturb), conference.", [
    (f"sum by (action) (rate(easyims_mmtel_decisions_total[{RI}])) * 60", "{{action}}"),
], w=12, stack=True, decimals=1)
b.ts("Decisions by service", "Calls per minute where a service applied (CFU, CFNL, CDIV armed for busy or no answer, "
     "OCB, ICB, ACR, DND, OIR); calls no service touched are left out.", [
    (f'sum by (service) (rate(easyims_mmtel_decisions_total{{service!="none"}}[{RI}])) * 60', "{{service}}"),
], w=12, stack=True, decimals=1)
b.ts("Decision time", "Average time easyims-mmtel takes per decision. Calls wait for it; the TAS gives up after the "
     "decision timeout (800 ms by default).", [
    (avg_ms("easyims_mmtel_decide_seconds_sum", "easyims_mmtel_decide_seconds_count") + " * 1000", "average"),
], unit="ms", w=12)
b.ts("Active services", "Subscribers with each service active (forwarding rules, barring, DND).", [
    ("max by (service) (easyims_mmtel_services_active)", "{{service}}"),
], w=12)
b.row("TAS signalling")
b.ts("Requests from the S-CSCF", "INVITEs and third-party REGISTERs the iFCs send to the TAS, per second.", [
    (rate(kam("core_rcv_requests_invite", "tas")), "INVITE"),
    (rate(kam("core_rcv_requests_register", "tas")), "REGISTER"),
], w=12)
b.ts("Third-party registrations", "REGISTER copies easyims-mmtel processed, by kind (register, deregister, unreadable).", [
    (f"sum by (kind) (rate(easyims_mmtel_registrations_total[{RI}])) * 60", "{{kind}}"),
], w=12, decimals=1)
b.ts("Dialled feature codes", "Change codes subscribers dialled (*72 and a number, *78 …) per minute, by feature and "
     "result: changed, unchanged (already so), refused (malformed, service not provided, target not allowed), "
     "error. Empty while feature codes are off.", [
    (f"sum by (feature, result) (rate(easyims_mmtel_feature_codes_total[{RI}])) * 60", "{{feature}} {{result}}"),
], w=24, stack=True, decimals=1)
b.row("Ut (XCAP)")
b.ts("Ut requests", "Phones' Ut requests per minute by HTTP status.", [
    (f"sum by (code) (rate(easyims_mmtel_ut_requests_total[{RI}])) * 60", "{{code}}"),
], w=12, stack=True, decimals=1)
b.ts("Ut authentication", "How Ut requests were let in (registered address, password, trusted pool) or refused.", [
    (f"sum by (method, result) (rate(easyims_mmtel_ut_auth_total[{RI}])) * 60", "{{method}} {{result}}"),
], w=12, decimals=1)
b.ts("Changes from phones", "Services phones changed over Ut, per minute.", [
    (f"sum by (service) (rate(easyims_mmtel_ut_changes_total[{RI}])) * 60", "{{service}}"),
], w=12, stack=True, decimals=1)
b.ts("Changes refused", "Ut changes refused, by XCAP error (for example a service the subscriber does not have, "
     "a forbidden target).", [
    (f"sum by (reason) (rate(easyims_mmtel_ut_rejected_total[{RI}])) * 60", "{{reason}}"),
], w=12, stack=True, decimals=1)
b.row("Conferences")
b.stat("Focus reachable", "1 while easyims-mmtel reaches the conference focus (asterisk-conference) over ARI. "
       "Empty while conferences are off.",
       "max(easyims_mmtel_conference_up)", decimals=0,
       steps=[{"color": "red", "value": None}, {"color": "green", "value": 1}])
b.stat("Conferences now", "Conferences in progress.", "max(easyims_mmtel_conferences)", decimals=0)
b.stat("People in conferences", "Participants connected to a conference now.",
       "max(easyims_mmtel_conference_participants)", decimals=0)
b.stat("Created in range", "Conferences phones created through the factory URI in the dashboard's time range.",
       "sum(increase(easyims_mmtel_conferences_created_total[$__range]))", decimals=0)
b.ts("Conferences and participants", "Conferences in progress, the people in them, and phones subscribed to "
     "the conference event package (who is in the call).", [
    ("max(easyims_mmtel_conferences)", "conferences"),
    ("max(easyims_mmtel_conference_participants)", "participants"),
    ("max(easyims_mmtel_conference_subscriptions)", "subscriptions"),
], w=12, decimals=0)
b.ts("People added", "Participants the focus called for a phone's REFER, per minute, by outcome (answered, busy, "
     "declined, no_answer, unavailable, full, bad_target, error), and calls dialling a conference URI "
     "(joined, full, unknown).", [
    (f"sum by (result) (rate(easyims_mmtel_conference_invites_total[{RI}])) * 60", "invite {{result}}"),
    (f"sum by (result) (rate(easyims_mmtel_conference_joins_total[{RI}])) * 60", "dial-in {{result}}"),
    (f"sum(rate(easyims_mmtel_conference_removals_total[{RI}])) * 60", "removed"),
], w=12, stack=True, decimals=1)
b.ts("Conference events listener", "Requests to easyims-mmtel's conference listener (SUBSCRIBE, REFER outside the "
     "call) by method and answer, and the NOTIFYs it sends, per minute.", [
    (f"sum by (method, code) (rate(easyims_mmtel_conference_events_total[{RI}])) * 60", "{{method}} {{code}}"),
    (f"sum by (event) (rate(easyims_mmtel_conference_notifies_total[{RI}])) * 60", "NOTIFY {{event}}"),
], w=24, decimals=1)
b.save("ims-mmtel.json")

# ---------------------------------------------------------------- host
NETX = 'device!~"lo|veth.*|docker.*|br-.*"'
FSX = 'fstype!~"tmpfs|ramfs|squashfs|overlay"'
b = Board("easyims-host", "IMS: Host and data stores",
          "The appliance itself: CPU, memory, disks, network, the IMS services' systemd state, MariaDB, Redis and Prometheus.",
          ["host", "mariadb", "redis"])
b.row("Host")
up(b, "Host metrics", 'job="node"', "Prometheus can read the host metrics (node exporter).")
b.stat("CPU busy", "CPU in use, all cores.", f'100 * (1 - avg(rate(node_cpu_seconds_total{{mode="idle"}}[{RI}])))',
       unit="percent", graph=True, steps=[{"color": "green", "value": None}, {"color": "orange", "value": 70}, {"color": "red", "value": 90}])
b.stat("Memory used", "Memory in use (total minus available).",
       "100 * (1 - sum(node_memory_MemAvailable_bytes) / sum(node_memory_MemTotal_bytes))", unit="percent", graph=True,
       steps=[{"color": "green", "value": None}, {"color": "orange", "value": 80}, {"color": "red", "value": 95}])
b.stat("Root file system", "Space used on /.",
       f'100 * (1 - sum(node_filesystem_avail_bytes{{mountpoint="/",{FSX}}}) / sum(node_filesystem_size_bytes{{mountpoint="/",{FSX}}}))',
       unit="percent", steps=[{"color": "green", "value": None}, {"color": "orange", "value": 80}, {"color": "red", "value": 90}])
b.stat("Clock synchronised", "Whether the kernel clock is synchronised (NTP).", "max(node_timex_sync_status)",
       mappings=[{"type": "value", "options": {"0": {"text": "NO", "color": "red", "index": 0},
                                              "1": {"text": "YES", "color": "green", "index": 1}}}],
       steps=UPSTEPS, color="background")
b.stat("Uptime", "Time since the host booted.", "time() - max(node_boot_time_seconds)", unit="s")
b.ts("CPU by mode", "CPU time by mode, all cores.", [
    (f"sum by (mode) (rate(node_cpu_seconds_total{{mode!=\"idle\"}}[{RI}])) / scalar(count(count by (cpu) (node_cpu_seconds_total)))", "{{mode}}"),
], unit="percentunit", w=8, stack=True)
b.ts("Load", "Load averages.", [
    ("max(node_load1)", "1 min"), ("max(node_load5)", "5 min"), ("max(node_load15)", "15 min"),
], w=8)
b.ts("Memory", "Memory in use and available, and swap in use.", [
    ("sum(node_memory_MemTotal_bytes) - sum(node_memory_MemAvailable_bytes)", "used"),
    ("sum(node_memory_MemAvailable_bytes)", "available"),
    ("sum(node_memory_SwapTotal_bytes) - sum(node_memory_SwapFree_bytes)", "swap used"),
], unit="bytes", w=8)
b.ts("File systems", "Space used on each file system.", [
    (f"100 * (1 - node_filesystem_avail_bytes{{{FSX}}} / node_filesystem_size_bytes{{{FSX}}})", "{{mountpoint}}"),
], unit="percent", w=8, maxv=100)
b.ts("Disk I/O", "Bytes read and written per second, per disk.", [
    (f"sum by (device) (rate(node_disk_read_bytes_total[{RI}]))", "{{device}} read"),
    (f"-sum by (device) (rate(node_disk_written_bytes_total[{RI}]))", "{{device}} written"),
], unit="Bps", w=8, minv=None)
b.ts("Disk busy", "Share of time each disk was busy.", [
    (f"sum by (device) (rate(node_disk_io_time_seconds_total[{RI}]))", "{{device}}"),
], unit="percentunit", w=8)
b.ts("Network traffic", "Bits per second per interface (received above the axis, sent below).", [
    (f"sum by (device) (rate(node_network_receive_bytes_total{{{NETX}}}[{RI}])) * 8", "{{device}} in"),
    (f"-sum by (device) (rate(node_network_transmit_bytes_total{{{NETX}}}[{RI}])) * 8", "{{device}} out"),
], unit="bps", w=8, minv=None)
b.ts("Network errors and drops", "Receive errors and drops per interface.", [
    (f"sum by (device) (rate(node_network_receive_errs_total{{{NETX}}}[{RI}]))", "{{device}} errors"),
    (f"sum by (device) (rate(node_network_receive_drop_total{{{NETX}}}[{RI}]))", "{{device}} drops"),
], unit="pps", w=8)
b.ts("UDP errors", "UDP datagrams the kernel could not deliver: SIP and RTP over UDP are lost here when sockets fall behind.", [
    (f"sum(rate(node_netstat_Udp_InErrors[{RI}]))", "input errors"),
    (f"sum(rate(node_netstat_Udp_RcvbufErrors[{RI}]))", "receive buffer full"),
], unit="pps", w=8)
b.row("IMS services (systemd)")
b.stat("Services", "Whether each IMS service is active (node exporter systemd collector).",
       [('max by (name) (node_systemd_unit_state{state="active"})', "{{name}}")],
       mappings=ACTIVEMAP, steps=UPSTEPS, color="background", w=24, h=6)
b.row("MariaDB")
up(b, "MariaDB", 'job="mariadb"', "Prometheus can read the MariaDB exporter.")
b.stat("MariaDB reachable", "The exporter can sign in to MariaDB.", "max(mysql_up)", mappings=UPMAP, steps=UPSTEPS, color="background")
b.ts("Connections", "Connected and running threads, and the connection limit.", [
    ("sum(mysql_global_status_threads_connected)", "connected"),
    ("sum(mysql_global_status_threads_running)", "running"),
    ("sum(mysql_global_variables_max_connections)", "limit"),
], w=8, h=8)
b.ts("Queries", "Statements per second, and slow queries.", [
    (f"sum(rate(mysql_global_status_queries[{RI}]))", "queries"),
    (f"sum(rate(mysql_global_status_slow_queries[{RI}]))", "slow queries"),
], unit="qps", w=8, h=8)
b.ts("Connection failures", "Failed sign-ins and aborted connections.", [
    (f"sum(rate(mysql_global_status_aborted_connects[{RI}]))", "aborted connects"),
    (f"sum by (error) (rate(mysql_global_status_connection_errors_total[{RI}]))", "{{error}}"),
], w=8, h=8)
b.row("Redis")
up(b, "Redis", 'job="redis"', "Prometheus can read the Redis exporter.")
b.stat("Redis reachable", "The exporter can reach Redis.", "max(redis_up)", mappings=UPMAP, steps=UPSTEPS, color="background")
b.ts("Clients", "Connected and blocked clients.", [
    ("sum(redis_connected_clients)", "connected"), ("sum(redis_blocked_clients)", "blocked"),
], w=8, h=8)
b.ts("Commands", "Commands processed per second.", [
    (f"sum(rate(redis_commands_processed_total[{RI}]))", "commands"),
], unit="ops", w=8, h=8)
b.ts("Memory", "Memory Redis uses.", [("sum(redis_memory_used_bytes)", "used")], unit="bytes", w=8, h=8)
b.row("Prometheus")
b.ts("Series in memory", "Time series in Prometheus's head block.", [("sum(prometheus_tsdb_head_series)", "series")], w=8)
b.ts("Storage", "Size of the persisted blocks, and the size limit (0: no limit).", [
    ("sum(prometheus_tsdb_storage_blocks_bytes)", "blocks"),
    ("sum(prometheus_tsdb_retention_limit_bytes)", "limit"),
], unit="bytes", w=8)
b.ts("Scrape duration", "How long each target took to scrape.", [
    ("max by (job, role) (scrape_duration_seconds)", "{{job}} {{role}}"),
], unit="s", w=8)
b.save("ims-host.json")

# ---------------------------------------------------------------- routing
# prometheus-frr-exporter; scraped only while dynamic routing is on.
BGPSTATE = [{"type": "value", "options": {"0": {"text": "DOWN", "color": "red", "index": 0},
                                          "1": {"text": "ESTABLISHED", "color": "green", "index": 1},
                                          "2": {"text": "ADMIN DOWN", "color": "orange", "index": 2}}}]
OSPFSTATE = [{"type": "value", "options": {
    "1": {"text": "DOWN", "color": "red", "index": 0}, "2": {"text": "INIT", "color": "orange", "index": 1},
    "3": {"text": "2-WAY", "color": "blue", "index": 2}, "4": {"text": "EXSTART", "color": "orange", "index": 3},
    "5": {"text": "EXCHANGE", "color": "orange", "index": 4}, "6": {"text": "LOADING", "color": "orange", "index": 5},
    "7": {"text": "FULL", "color": "green", "index": 6}}}]
PEER = "{{peer}} {{peer_desc}}"
b = Board("easyims-routing", "IMS: Dynamic routing",
          "OSPF and BGP through FRR (Network, Dynamic routing): neighbor states, prefixes sent and received, BFD and "
          "the route table. Empty while dynamic routing is off.",
          ["routing", "frr", "bgp", "ospf"])
b.row("FRR")
up(b, "FRR exporter", 'job="frr"', "Prometheus can read prometheus-frr-exporter. No data means dynamic routing is off.")
b.stat("FRR running", "The exporter can reach FRR's daemons.", "max(frr_status_up)", mappings=UPMAP, steps=UPSTEPS,
       color="background")
b.stat("BGP sessions up", "Neighbors in state Established, of all configured BGP neighbors.",
       [("count(frr_bgp_peer_state == 1) or vector(0)", "established"), ("count(frr_bgp_peer_state)", "configured")])
b.stat("OSPF neighbors Full", "OSPF adjacencies in state Full.", "count(frr_ospf_neighbor_state == 7) or vector(0)")
b.stat("BFD sessions up", "BFD sessions up, of all BFD sessions.",
       [("sum(frr_bfd_peer_state) or vector(0)", "up"), ("max(frr_bfd_peer_count)", "sessions")])
b.stat("Routes in the kernel", "Routes zebra installed in the kernel (FIB), IPv4 and IPv6.",
       "sum(frr_route_total_fib)")
b.row("BGP")
b.stat("Neighbor state", "Each BGP neighbor's session state.",
       [("max by (peer, peer_desc) (frr_bgp_peer_state)", PEER)],
       mappings=BGPSTATE, steps=UPSTEPS, color="background", w=24, h=5)
b.ts("Prefixes received and accepted", "Routes each neighbor sends, and how many passed the import policy and the "
     "management guard. A gap between the two is the filter at work.", [
    ("max by (peer, peer_desc) (frr_bgp_peer_prefixes_received_count_total)", "received " + PEER),
    ("max by (peer, peer_desc) (frr_bgp_peer_prefixes_accepted_count_total)", "accepted " + PEER),
], w=12)
b.ts("Prefixes advertised", "Routes EasyIMS sends each neighbor (its service addresses).", [
    ("max by (peer, peer_desc) (frr_bgp_peer_prefixes_advertised_count_total)", PEER),
], w=12)
b.ts("Session uptime", "Time since each session was established; a drop to zero is a reset.", [
    ("max by (peer, peer_desc) (frr_bgp_peer_uptime_seconds)", PEER),
], unit="s", w=12)
b.ts("BGP messages", "Messages per second from and to each neighbor (keepalives, updates).", [
    (f"sum by (peer, peer_desc) (rate(frr_bgp_peer_message_received_total[{RI}]))", "in " + PEER),
    (f"-sum by (peer, peer_desc) (rate(frr_bgp_peer_message_sent_total[{RI}]))", "out " + PEER),
], unit="ops", w=12, minv=None)
b.row("OSPF")
b.stat("Neighbor state", "Each OSPF neighbor's adjacency state (Full is up).",
       [("max by (neighbor, iface) (frr_ospf_neighbor_state)", "{{neighbor}} on {{iface}}")],
       mappings=OSPFSTATE, steps=[{"color": "red", "value": None}, {"color": "green", "value": 7}],
       color="background", w=24, h=5)
b.ts("Adjacencies", "Neighbors seen and adjacencies formed per interface.", [
    ("max by (area, iface) (frr_ospf_neighbors)", "seen {{iface}} area {{area}}"),
    ("max by (area, iface) (frr_ospf_neighbor_adjacencies)", "formed {{iface}} area {{area}}"),
], w=12)
b.ts("LSAs", "Link-state advertisements in each area's database.", [
    ("max by (area) (frr_ospf_area_lsa_number)", "area {{area}}"),
], w=12)
b.row("BFD and routes")
b.stat("BFD peers", "Each BFD session's state.", [("max by (peer, iface) (frr_bfd_peer_state)", "{{peer}} on {{iface}}")],
       mappings=UPMAP, steps=UPSTEPS, color="background", w=12, h=5)
b.ts("Route table", "Routes zebra knows (RIB) and installed (FIB), per address family.", [
    ("max by (afi) (frr_route_total)", "RIB {{afi}}"),
    ("max by (afi) (frr_route_total_fib)", "FIB {{afi}}"),
], w=12)
b.save("ims-routing.json")
