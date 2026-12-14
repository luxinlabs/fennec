// POST /api/telemetry: Fennec's usage events (FEN-785).
//
// This file is public on purpose, so anyone can check what is collected.
// Only the events and fields listed in telemetry-schema.json are kept;
// everything else in a request is dropped before it is stored. Every string
// must be one of the listed values or a checked ID (no free text, so no file
// paths, prompts, emails, names or error messages can get through), and the
// request's IP address, headers and location are never stored. Since schema 2,
// events sent while signed in carry the Fennec account ID (user_id, a UUID);
// signed-out events carry only the random install ID. docs/telemetry.md
// explains each field.
//
// Events are written to Workers Analytics Engine (binding TELEMETRY for prod,
// TELEMETRY_INTEGRATION for integration), which keeps them for three months.

import schema from './telemetry-schema.json' with { type: 'json' };

export const MAX_TELEMETRY_BYTES = 16384;
export const MAX_TELEMETRY_EVENTS = 20;

const RELEASE_VERSION = /^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,10}$/;
const UPDATE_CHECK_FIELDS = new Set(['target_version', 'update_source', 'update_stage', 'update_reason']);

const VERSION = /^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,10}(-(dev|nightly)(\.[0-9A-Za-z]{1,16}){0,3})?$/;
// Minimum accepted sender version (FEN-1147):
// Pre-0.5.45 builds had client retry/polling storms (fixed by FEN-1026
// 1e39b7c3, FEN-1027 405e0aeb, FEN-1029 9f569d67, FEN-1042 4a8d121c) that
// flooded Analytics Engine. Older builds are dropped at ingestion (still
// returning HTTP 202 so old clients do not retry):
// - Standard semver (Mac/Desktop/CLI/Cloud, stable/nightly/dev): >= 0.5.45.
// - Local dev builds (0.3.<MMDDHHMM>-dev, TZ=Asia/Singapore from
//   scripts/build-macos.sh): v0.5.45 (4ece5940) was committed at
//   2026-12-06 03:52:57 UTC+8, so accept stamps >= 12060353 (Dec 6 03:53+)
//   and Jan-Nov stamps (1010000..11302359, since telemetry began Dec 3, 2026);
//   drop early-Dec 2026 stamps (12010000..12060352) and malformed stamps.
// - iOS builds (client === 'ios', 0.1.<patch> until 1.0): 0.1.127 (1bbc42e2,
//   2026-12-06 22:23 UTC+8) is the first build after v0.5.45; drop <= 0.1.126.
// - Missing or unparseable version: dropped.
const VERSION_PARTS = /^([0-9]{1,4})\.([0-9]{1,4})\.([0-9]{1,10})(?:-(dev|nightly)(?:\.[0-9A-Za-z]{1,16}){0,3})?$/;
const MIN_MAJOR = 0;
const MIN_MINOR = 5;
const MIN_PATCH = 45;
const MIN_IOS_PATCH = 127;
const DEV_DEC_START_STAMP = 12010000;
const DEV_DEC_CUTOFF_STAMP = 12060353;
const DEV_YEAR_MIN_STAMP = 1010000;

export function isAcceptedVersion(version, client) {
  if (typeof version !== 'string' || !version) return false;
  const match = VERSION_PARTS.exec(version);
  if (!match) return false;
  const major = Number(match[1]);
  const minor = Number(match[2]);
  const patch = Number(match[3]);
  const pre = match[4];
  if (major > MIN_MAJOR) return true;
  if (major === MIN_MAJOR && minor > MIN_MINOR) return true;
  if (major === MIN_MAJOR && minor === MIN_MINOR) return patch >= MIN_PATCH;
  if (major === 0 && minor === 3 && pre === 'dev') {
    if (patch >= DEV_DEC_CUTOFF_STAMP) return true;
    return patch >= DEV_YEAR_MIN_STAMP && patch < DEV_DEC_START_STAMP;
  }
  if (client === 'ios' && major === 0 && minor === 1) {
    return patch >= MIN_IOS_PATCH;
  }
  return false;
}
// Runta account IDs are UUIDs of any version; only the lower-case form is kept.
const ACCOUNT_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const RANDOM_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const MAX_NUMBER = 1e9;

function noStore(status, body) {
  return new Response(body, { status, headers: { 'cache-control': 'no-store', 'content-type': 'application/json' } });
}

function member(name, value) {
  return typeof value === 'string' && schema.enums[name].includes(value) ? value : undefined;
}

function number(value) {
  return typeof value === 'number' && Number.isFinite(value) && Math.abs(value) <= MAX_NUMBER ? Math.round(value) : undefined;
}

// sanitizeEvent returns the event reduced to the fields the schema allows, or
// undefined when the event cannot be kept at all.
export function sanitizeEvent(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const spec = typeof raw.event === 'string' && Object.hasOwn(schema.events, raw.event) ? schema.events[raw.event] : undefined;
  if (!spec) return undefined;
  const event = {
    event: raw.event,
    client: member('client', raw.client),
    channel: member('channel', raw.channel),
    os: member('os', raw.os),
    arch: member('arch', raw.arch),
    version: typeof raw.version === 'string' && VERSION.test(raw.version) ? raw.version : undefined,
    install_id: typeof raw.install_id === 'string' && RANDOM_ID.test(raw.install_id) ? raw.install_id : undefined,
    session_id: typeof raw.session_id === 'string' && RANDOM_ID.test(raw.session_id) ? raw.session_id : undefined,
    user_id: typeof raw.user_id === 'string' && ACCOUNT_ID.test(raw.user_id) ? raw.user_id : undefined,
    schema: Number.isInteger(raw.schema) && raw.schema > 0 && raw.schema <= 1000 ? raw.schema : undefined,
    instrumentation: raw.instrumentation === 1 ? 1 : undefined,
    occurred_at_ms: Number.isSafeInteger(raw.occurred_at_ms) && raw.occurred_at_ms > 0 && raw.occurred_at_ms <= Date.now() + 86400000 ? raw.occurred_at_ms : undefined,
  };
  for (const field of ['project_id', 'message_id', 'run_id']) {
    if (typeof raw[field] === 'string' && RANDOM_ID.test(raw[field])) event[field] = raw[field];
  }
  if (spec.anonymous) {
    for (const field of ['install_id', 'session_id', 'user_id', 'project_id', 'message_id', 'run_id']) delete event[field];
  }
  if (!event.client || (!spec.anonymous && !event.install_id)) return undefined;
  if (event.event === 'signed_in_snapshot' || event.event === 'agent_location_snapshot') {
    if (event.channel !== 'stable' || !event.user_id || !['menubar', 'cli'].includes(event.client)) return undefined;
    if (event.event === 'agent_location_snapshot' && !['local', 'cloud'].includes(raw.step)) return undefined;
  }
  for (const [field, kind] of Object.entries(spec.fields)) {
    // These column aliases belong only to update_check, not other operations.
    if (UPDATE_CHECK_FIELDS.has(field) && raw.op !== 'update_check') continue;
    let value;
    if (kind === 'number') value = number(raw[field]);
    else if (kind === 'timestamp') value = Number.isSafeInteger(raw[field]) && raw[field] > 0 && raw[field] <= Date.now() + 86400000 ? raw[field] : undefined;
    else if (kind === 'release_version') value = typeof raw[field] === 'string' && raw[field].match(RELEASE_VERSION)?.[0] === raw[field] ? raw[field] : undefined;
    else if (kind === 'bool') value = typeof raw[field] === 'boolean' ? raw[field] : undefined;
    else if (kind.startsWith('enum:')) value = member(kind.slice(5), raw[field]);
    if (value !== undefined) event[field] = value;
  }
  if (spec.required?.some(field => event[field] === undefined)) return undefined;
  for (const key of Object.keys(event)) if (event[key] === undefined) delete event[key];
  return event;
}

// dataPoint lays an event out in the Analytics Engine columns that
// telemetry-schema.json lists under columns.
export function dataPoint(event) {
  const { columns } = schema;
  const spec = schema.events[event.event];
  const aliases = { ...spec?.columns, ...spec?.op_columns?.[event.op] };
  const double = value => (value === undefined ? -1 : typeof value === 'boolean' ? Number(value) : value);
  return {
    // A fresh index per event: Analytics Engine samples writes that share an
    // index, which would drop some of one install's events.
    indexes: [crypto.randomUUID()],
    blobs: columns.blobs.map(field => event[aliases[field] ?? field] ?? event[field] ?? ''),
    doubles: columns.doubles.map(field => double(event[aliases[field] ?? field] ?? event[field])),
  };
}

// resolveEnv picks the target Runta backend environment ('prod' or 'integration')
// from the event, batch envelope, or X-Fennec-Env header. Unknown or absent
// values default to 'prod' so older clients keep writing to fennec_telemetry.
export function resolveEnv(rawEvent, parsedBody, request) {
  const candidate = rawEvent?.env ?? parsedBody?.env ?? request?.headers?.get('x-fennec-env');
  const value = typeof candidate === 'string' ? candidate.trim().toLowerCase() : '';
  if (value === 'integration' || value === 'int') return 'integration';
  return 'prod';
}

export async function handleTelemetry(request, env) {
  if (request.method !== 'POST') {
    return new Response('Method not allowed\n', { status: 405, headers: { allow: 'POST', 'cache-control': 'no-store' } });
  }
  const declared = Number(request.headers.get('content-length') || 0);
  if (declared > MAX_TELEMETRY_BYTES) return noStore(413, '{"error":"too_large"}');
  const raw = await request.text();
  if (raw.length > MAX_TELEMETRY_BYTES) return noStore(413, '{"error":"too_large"}');
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return noStore(400, '{"error":"invalid_json"}');
  }
  const list = parsed && Array.isArray(parsed.events) ? parsed.events : [parsed];
  if (list.length > MAX_TELEMETRY_EVENTS) return noStore(413, '{"error":"too_many_events"}');
  let accepted = 0;
  for (const item of list) {
    const event = sanitizeEvent(item);
    if (!event || !isAcceptedVersion(event.version, event.client)) continue;
    const targetEnv = resolveEnv(item, parsed, request);
    const dataset = targetEnv === 'integration' && env && env.TELEMETRY_INTEGRATION
      ? env.TELEMETRY_INTEGRATION
      : env && env.TELEMETRY;
    if (dataset) dataset.writeDataPoint(dataPoint(event));
    accepted++;
  }
  return noStore(202, JSON.stringify({ accepted, dropped: list.length - accepted }));
}
