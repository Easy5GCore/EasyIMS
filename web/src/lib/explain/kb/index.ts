// Every knowledge-base entry. Order matters only between entries with the
// same scope weight (see engine.ts): node-specific script lines come before
// module lines, so our own routing scripts explain themselves first.
import type { Entry } from "../types.ts";
import { sipEntries } from "./sip.ts";
import { sdpEntries } from "./sdp.ts";
import { diameterEntries } from "./diameter.ts";
import { n5Entries } from "./n5.ts";
import { smsEntries } from "./sms.ts";
import { pcscfScriptEntries } from "./script-pcscf.ts";
import { icscfScriptEntries } from "./script-icscf.ts";
import { scscfScriptEntries } from "./script-scscf.ts";
import { moduleEntries } from "./modules.ts";
import { otherLogEntries } from "./other-logs.ts";
import { logFieldEntries } from "./log-fields.ts";
import { mmtelEntries } from "./mmtel.ts";
import { accessEntries } from "./access.ts";

export const allEntries: Entry[] = [
  ...pcscfScriptEntries,
  ...icscfScriptEntries,
  ...scscfScriptEntries,
  ...moduleEntries,
  ...otherLogEntries,
  ...logFieldEntries,
  ...mmtelEntries,
  ...sipEntries,
  ...sdpEntries,
  ...diameterEntries,
  ...n5Entries,
  ...smsEntries,
  ...accessEntries,
];
