import assert from 'node:assert/strict';
import test from 'node:test';
import schema from './telemetry-schema.json' with { type: 'json' };
import { handleTelemetry, sanitizeEvent, dataPoint, resolveEnv, isAcceptedVersion, MAX_TELEMETRY_EVENTS } from './telemetry.js';

const INSTALL = '3f1c2b9e-8a4d-4c1e-9f2a-6b7c8d9e0f1a';
const SESSION = '7e0f4a51-2b6c-4d8e-a1f3-0c9b8a7d6e5f';
const base = { schema: 1, session_id: SESSION, client: 'menubar', version: '0.5.45', channel: 'stable', os: 'darwin', arch: 'arm64', install_id: INSTALL };

test('stable terminal sends retain classification and only safe correlation IDs', () => {
  for (const client of ['ios', 'desktop', 'menubar']) {
    const event = sanitizeEvent({ ...base, client, event: 'operation_finished', op: 'message_send', message_kind: 'session', run_id: SESSION, email: 'private@example.com', text: 'private input' });
    assert.equal(event.message_kind, 'session');
    assert.equal(event.run_id, SESSION);
    assert.equal(event.email, undefined);
    assert.equal(event.text, undefined);
    assert.equal(sanitizeEvent({ ...event, run_id: 'private@example.com' }).run_id, undefined);
  }
});

function post(body) {
  return new Request('https://runfennec.com/api/telemetry', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '203.0.113.7' },
    body: typeof body === 'string' ? body : JSON.stringify(body),
  });
}

function recorder() {
  const points = [];
  const integrationPoints = [];
  return {
    points,
    integrationPoints,
    env: {
      TELEMETRY: { writeDataPoint: p => points.push(p) },
      TELEMETRY_INTEGRATION: { writeDataPoint: p => integrationPoints.push(p) },
    },
  };
}

test('stores only schema fields in the documented columns', async () => {
  const { points, env } = recorder();
  const res = await handleTelemetry(post({
    events: [{
      ...base,
      event: 'preparation_failed',
      step: 'install_agents',
      error: 'remote_command',
      exit_code: 1,
      retrying: true,
      attempts: 3,
      stderr: '/Users/alice/secret: permission denied',
      email: 'alice@example.com',
      runtime_id: '01a239a6-aec3-7df2-8b14-ebd2023b3047',
    }],
  }), env);
  assert.equal(res.status, 202);
  assert.deepEqual(await res.json(), { accepted: 1, dropped: 0 });
  assert.equal(points.length, 1);
  const [p] = points;
  assert.equal(p.indexes.length, 1);
  assert.match(p.indexes[0], /^[0-9a-f-]{36}$/);
  assert.notEqual(p.indexes[0], INSTALL);
  assert.deepEqual(p.blobs, ['preparation_failed', 'menubar', '0.5.45', 'stable', 'darwin', 'arm64', INSTALL, SESSION, '', '', 'remote_command', 'install_agents', '', '', '', '', '', '', '', '']);
  assert.deepEqual(p.doubles, [1, -1, -1, 1, 3, -1, 1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1]);
  const stored = JSON.stringify(p);
  for (const leak of ['alice', '203.0.113.7', '01a239a6', 'secret']) assert.equal(stored.includes(leak), false, leak);
});

test('free text cannot pass through an enum or version field', () => {
  const e = sanitizeEvent({ ...base, version: '0.5.38 /Users/bob', event: 'operation_finished', op: 'alice@example.com', outcome: 'ok', error: 'EOF at /tmp/x' });
  assert.equal(e.version, undefined);
  assert.equal(e.op, undefined);
  assert.equal(e.outcome, 'ok');
  assert.equal(e.error, undefined);
  assert.deepEqual(Object.keys(e).sort(), ['arch', 'channel', 'client', 'event', 'install_id', 'os', 'outcome', 'schema', 'session_id']);
});

test('drops unknown events and events without an install ID or client', async () => {
  const { points, env } = recorder();
  const res = await handleTelemetry(post({
    events: [
      { ...base, event: 'file_opened', path: '/etc/passwd' },
      { ...base, event: 'app_started', install_id: 'jordan@example.com' },
      { ...base, event: 'app_started', client: 'browser' },
      { ...base, event: 'app_started' },
    ],
  }), env);
  assert.deepEqual(await res.json(), { accepted: 1, dropped: 3 });
  assert.equal(points.length, 1);
  assert.equal(points[0].blobs[0], 'app_started');
});

test('accepts a single event object', async () => {
  const { points, env } = recorder();
  const res = await handleTelemetry(post({ ...base, event: 'operation_finished', op: 'project_create', outcome: 'ok', first: true, duration_ms: 812.4 }), env);
  assert.equal(res.status, 202);
  assert.deepEqual(points[0].blobs.slice(8, 10), ['project_create', 'ok']);
  assert.deepEqual(points[0].doubles, [1, 812, -1, -1, -1, 1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1]);
});

test('owner correlation and occurrence time are validated without raw diagnostics', () => {
  const now = Date.now();
  const event = sanitizeEvent({ ...base, event: 'owner_run_finished', project_id: INSTALL,
    message_id: SESSION, run_id: INSTALL, occurred_at_ms: now, outcome: 'canceled', error: 'canceled',
    calls_started: 1, calls_completed: 0, body: 'private prompt', service_log: 'private error' });
  const point = dataPoint(event);
  assert.deepEqual(point.blobs.slice(16, 19), [INSTALL, SESSION, INSTALL]);
  assert.deepEqual(point.doubles.slice(7, 10), [now, 1, 0]);
  assert.ok(!JSON.stringify(point).includes('private'));
  const invalid = sanitizeEvent({ ...base, event: 'owner_wake', project_id: 'secret-project',
    message_id: 'person@example.test', run_id: '../path', occurred_at_ms: now + 172800000 });
  assert.equal(invalid.project_id, undefined);
  assert.equal(invalid.message_id, undefined);
  assert.equal(invalid.run_id, undefined);
  assert.equal(invalid.occurred_at_ms, undefined);
  assert.equal(schema.columns.blobs.length, 20);
});

test('rejects wrong methods, bad JSON and oversized batches', async () => {
  assert.equal((await handleTelemetry(new Request('https://runfennec.com/api/telemetry'), {})).status, 405);
  assert.equal((await handleTelemetry(post('{'), {})).status, 400);
  const many = Array.from({ length: MAX_TELEMETRY_EVENTS + 1 }, () => ({ ...base, event: 'app_started' }));
  assert.equal((await handleTelemetry(post({ events: many }), {})).status, 413);
  assert.equal((await handleTelemetry(post('x'.repeat(20000)), {})).status, 413);
});

test('schema columns cover every event field exactly once', () => {
  const stored = new Set([...schema.columns.blobs, ...schema.columns.doubles]);
  assert.equal(stored.size, schema.columns.blobs.length + schema.columns.doubles.length);
  assert.equal(schema.columns.index1, 'random');
  for (const field of Object.keys(schema.common)) assert.ok(stored.has(field), field);
  for (const [field, values] of Object.entries(schema.enums)) {
    // Short lower-case labels only. The updater's stuck reasons keep their
    // hyphens (not-bundle, read-only…); production accepts them since FEN-1013.
    for (const v of values) assert.match(v, /^[a-z0-9_-]{1,32}$/, `${field}=${v}`);
  }
  for (const name of Object.keys(schema.events)) assert.match(name, /^[a-z]+(_[a-z]+)+$/, name);
  for (const [name, spec] of Object.entries(schema.events)) {
    const mappings = [spec.columns ?? {}, ...Object.values(spec.op_columns ?? {})];
    for (const op of Object.keys(spec.op_columns ?? {})) assert.ok(schema.enums.op.includes(op), op);
    for (const [slot, field] of mappings.flatMap(mapping => Object.entries(mapping))) {
      assert.ok(stored.has(slot), `${name}.${slot}`);
      assert.ok(schema.columns.doubles.includes(slot) ? ['number', 'bool', 'timestamp'].includes(spec.fields[field]) : (spec.fields[field]?.startsWith('enum:') || spec.fields[field] === 'release_version'), `${name}.${field}`);
      assert.ok(!Object.hasOwn(schema.common, slot), `${name}.${slot} overrides identity`);
    }
    const fieldsInSlot = slot => [...new Set([slot, ...mappings.map(mapping => mapping[slot]).filter(Boolean)])];
    const blobFields = schema.columns.blobs.flatMap(fieldsInSlot);
    const doubleFields = schema.columns.doubles.flatMap(fieldsInSlot);
    for (const [field, kind] of Object.entries(spec.fields)) {
      assert.equal([...blobFields, ...doubleFields].filter(value => value === field).length, 1, `${name}.${field}`);
      const column = doubleFields.includes(field) ? 'double' : 'blob';
      assert.equal(column, kind === 'number' || kind === 'bool' || kind === 'timestamp' ? 'double' : 'blob', `${name}.${field}`);
      if (kind.startsWith('enum:')) assert.ok(schema.enums[kind.slice(5)], kind);
    }
  }
  assert.ok(schema.columns.blobs.length <= 20 && schema.columns.doubles.length <= 20);
  assert.equal(dataPoint({ event: 'app_started', install_id: INSTALL }).blobs.length, schema.columns.blobs.length);
});

test('keeps a lower-case account ID and drops anything else', () => {
  const user = '0192f3a4-5b6c-7d8e-9f01-23456789abcd';
  const e = sanitizeEvent({ ...base, event: 'app_started', user_id: user });
  assert.equal(e.user_id, user);
  assert.equal(dataPoint(e).blobs[schema.columns.blobs.indexOf('user_id')], user);
  for (const bad of ['alice@example.com', user.toUpperCase(), 'u-123', 42]) {
    assert.equal(sanitizeEvent({ ...base, event: 'app_started', user_id: bad }).user_id, undefined, String(bad));
  }
  assert.equal(dataPoint(sanitizeEvent({ ...base, event: 'app_started' })).blobs[schema.columns.blobs.indexOf('user_id')], '');
});

test('routes integration events to TELEMETRY_INTEGRATION without using a blob column', async () => {
  const { points, integrationPoints, env } = recorder();
  const res = await handleTelemetry(post({
    events: [
      { ...base, event: 'app_started', env: 'integration' },
      { ...base, event: 'app_started', env: 'prod' },
      { ...base, event: 'app_started' },
    ],
  }), env);
  assert.equal(res.status, 202);
  assert.deepEqual(await res.json(), { accepted: 3, dropped: 0 });
  assert.equal(integrationPoints.length, 1);
  assert.equal(points.length, 2);
  assert.equal(integrationPoints[0].blobs.length, 20);
  assert.equal(integrationPoints[0].blobs.includes('integration'), false);

  // Batch-level env and X-Fennec-Env header also route to integration.
  const batchRes = await handleTelemetry(post({ env: 'integration', events: [{ ...base, event: 'app_started' }] }), env);
  assert.equal(batchRes.status, 202);
  assert.equal(integrationPoints.length, 2);

  const headerReq = new Request('https://runfennec.com/api/telemetry', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-fennec-env': 'integration' },
    body: JSON.stringify({ events: [{ ...base, event: 'app_started' }] }),
  });
  const headerRes = await handleTelemetry(headerReq, env);
  assert.equal(headerRes.status, 202);
  assert.equal(integrationPoints.length, 3);

  // Test worker without TELEMETRY_INTEGRATION falls back to TELEMETRY.
  const testOnly = [];
  await handleTelemetry(post({ events: [{ ...base, event: 'app_started', env: 'integration' }] }), {
    TELEMETRY: { writeDataPoint: p => testOnly.push(p) },
  });
  assert.equal(testOnly.length, 1);
  assert.equal(resolveEnv({ env: 'integration' }, null, null), 'integration');
  assert.equal(resolveEnv({ env: 'unknown' }, null, null), 'prod');
});

test('accepts preparation_step with existing step enum and strips unknown fields', () => {
  const e = sanitizeEvent({
    ...base,
    event: 'preparation_step',
    step: 'installing_session_service',
    duration_ms: 4120,
    attempts: 2,
    runtime_id: 'secret-runtime',
  });
  assert.equal(e.event, 'preparation_step');
  assert.equal(e.step, 'installing_session_service');
  assert.equal(e.duration_ms, 4120);
  assert.equal(e.attempts, 2);
  assert.equal(e.runtime_id, undefined);
  assert.equal(e.install_id, undefined);
  assert.equal(e.session_id, undefined);
  for (const name of ['preparation_step', 'preparation_usable']) {
    const anonymous = sanitizeEvent({ ...base, event: name, install_id: undefined, user_id: INSTALL, run_id: SESSION, duration_ms: 123 });
    assert.equal(anonymous.event, name);
    assert.equal(anonymous.duration_ms, 123);
    for (const field of ['install_id', 'session_id', 'user_id', 'project_id', 'message_id', 'run_id']) assert.equal(anonymous[field], undefined);
  }
  const p = dataPoint(e);
  assert.equal(p.blobs[schema.columns.blobs.indexOf('event')], 'preparation_step');
  assert.equal(p.blobs[schema.columns.blobs.indexOf('step')], 'installing_session_service');
  assert.equal(p.doubles[schema.columns.doubles.indexOf('duration_ms')], 4120);
  assert.equal(p.doubles[schema.columns.doubles.indexOf('attempts')], 2);
});

test('accepts desktop fresh-data channel_open_fresh and project_switch_fresh with cache_hit/cache_miss', () => {
  for (const [op, step, outcome, error] of [
    ['channel_open_fresh', 'cache_hit', 'ok', undefined],
    ['project_switch_fresh', 'cache_miss', 'timeout', 'timeout'],
  ]) {
    const raw = {
      ...base,
      client: 'desktop',
      event: 'operation_finished',
      op,
      step,
      outcome,
      duration_ms: 345,
      ...(error ? { error } : {}),
      project_name: 'secret-project',
    };
    const e = sanitizeEvent(raw);
    assert.equal(e.op, op);
    assert.equal(e.step, step);
    assert.equal(e.outcome, outcome);
    assert.equal(e.error, error);
    assert.equal(e.duration_ms, 345);
    assert.equal(e.project_name, undefined);
    const p = dataPoint(e);
    assert.equal(p.blobs[schema.columns.blobs.indexOf('op')], op);
    assert.equal(p.blobs[schema.columns.blobs.indexOf('step')], step);
    assert.equal(p.doubles[schema.columns.doubles.indexOf('duration_ms')], 345);
  }
});

test('happy-path funnel events keep only their kind and counts (FEN-1115)', () => {
  const location = sanitizeEvent({ ...base, event: 'operation_finished', op: 'agent_location', step: 'cloud', outcome: 'ok', duration_ms: 12, agent: 'claude' });
  assert.equal(location.op, 'agent_location');
  assert.equal(location.step, 'cloud');
  assert.equal(location.agent, undefined);
  for (const step of ['interactive', 'background', 'thread']) {
    const started = sanitizeEvent({ ...base, client: 'cloud', os: 'linux', event: 'cloud_session_started', step, cwd: '/home/alice', title: 'secret' });
    assert.equal(started.step, step);
    assert.equal(started.cwd, undefined);
    assert.equal(started.title, undefined);
  }
  const active = sanitizeEvent({ ...base, client: 'cloud', os: 'linux', event: 'cloud_sessions_active', step: 'interactive', in_flight: 3 });
  assert.equal(active.in_flight, 3);
  assert.equal(sanitizeEvent({ ...base, event: 'cloud_session_started', step: '/home/alice' }).step, undefined);
});

test('drops pre-0.5.45 versions at ingestion while keeping 0.5.45+, post-0.5.45 dev builds, and iOS 0.1.127+ (FEN-1147)', async () => {
  for (const [version, client] of [
    ['0.5.45', 'menubar'],
    ['0.5.46', 'cloud'],
    ['0.5.46-dev', 'menubar'],
    ['0.5.100', 'desktop'],
    ['0.6.0', 'menubar'],
    ['1.0.0', 'ios'],
    ['0.3.12060353-dev', 'menubar'],
    ['0.3.12070741-dev', 'menubar'],
    ['0.3.1010000-dev', 'menubar'],
    ['0.3.11302359-dev', 'menubar'],
    ['0.1.127', 'ios'],
    ['0.1.128', 'ios'],
    ['0.1.1000', 'ios'],
  ]) {
    assert.equal(isAcceptedVersion(version, client), true, `expected accept ${client} ${version}`);
  }
  for (const [version, client] of [
    ['', 'menubar'],
    [undefined, 'menubar'],
    ['0.5.44', 'menubar'],
    ['0.5.42', 'cloud'],
    ['0.5.41', 'menubar'],
    ['0.5.40', 'menubar'],
    ['0.5.43-dev', 'desktop'],
    ['0.5.41-dev.fen902probe', 'cli'],
    ['0.4.99', 'menubar'],
    ['0.3.12060352-dev', 'menubar'],
    ['0.3.12060314-dev', 'menubar'],
    ['0.3.12040247-dev', 'menubar'],
    ['0.3.12050308-dev', 'menubar'],
    ['0.3.12010000-dev', 'menubar'],
    ['0.3.999999-dev', 'menubar'],
    ['0.1.126', 'ios'],
    ['0.1.127', 'menubar'],
    ['0.0.1-dev', 'cli'],
  ]) {
    assert.equal(isAcceptedVersion(version, client), false, `expected drop ${client} ${version}`);
  }
  const { points, env } = recorder();
  const res = await handleTelemetry(post({
    events: [
      { ...base, version: '0.5.40', event: 'app_started' },
      { ...base, version: '0.3.12040247-dev', channel: 'dev', event: 'app_started' },
      { ...base, client: 'ios', os: 'ios', version: '0.1.126', event: 'app_started' },
      { ...base, version: undefined, event: 'app_started' },
      { ...base, version: '0.5.45', event: 'app_started' },
      { ...base, version: '0.3.12060353-dev', channel: 'dev', event: 'app_started' },
      { ...base, client: 'ios', os: 'ios', version: '0.1.127', event: 'app_started' },
    ],
  }), env);
  assert.equal(res.status, 202);
  assert.deepEqual(await res.json(), { accepted: 3, dropped: 4 });
  assert.deepEqual(points.map(p => p.blobs[2]), ['0.5.45', '0.3.12060353-dev', '0.1.127']);
});

test('relay outage correlation and per-round setup steps keep only schema fields (FEN-1221)', () => {
  const OUTAGE = 'a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d';
  const disc = sanitizeEvent({ ...base, event: 'relay_disconnected', step: 'probe_failed', duration_ms: 600000, attempts: 1, run_id: OUTAGE, host: 'Mac.local' });
  assert.equal(disc.run_id, OUTAGE);
  assert.equal(disc.host, undefined);
  const step = sanitizeEvent({ ...base, event: 'relay_reconnect_step', step: 'relay_probe', outcome: 'failed', error: 'refused', duration_ms: 4120, attempts: 2, run_id: OUTAGE, stderr: '192.0.2.1 refused' });
  assert.equal(step.step, 'relay_probe');
  assert.equal(step.outcome, 'failed');
  assert.equal(step.error, 'refused');
  assert.equal(step.attempts, 2);
  assert.equal(step.run_id, OUTAGE);
  assert.equal(step.stderr, undefined);
  const rec = sanitizeEvent({ ...base, event: 'relay_reconnected', step: 'probe_failed', duration_ms: 556838, attempts: 1, calls_started: 8, run_id: OUTAGE });
  assert.equal(rec.calls_started, 8);
  assert.equal(rec.run_id, OUTAGE);
  const p = dataPoint(rec);
  assert.equal(p.blobs[schema.columns.blobs.indexOf('run_id')], OUTAGE);
  assert.equal(p.doubles[schema.columns.doubles.indexOf('calls_started')], 8);
});

test('the model wait keeps its stage words and counts in reused columns (FEN-1346)', () => {
  const user = '0192f3a4-5b6c-7d8e-9f01-23456789abcd';
  const blob = (point, slot) => point.blobs[schema.columns.blobs.indexOf(slot)];
  const double = (point, slot) => point.doubles[schema.columns.doubles.indexOf(slot)];
  const failed = sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'model_wait', action: 'failed', agent: 'codex', error: 'timeout', rpc_code: 'model_unavailable', duration_ms: 30001, attempts: 60, calls_completed: 58, calls_with_usage: 0, provider_state: 'fetch_pending', native_sync: 'written', model: 'codex/gpt-test', account: 'alice@example.com' });
  assert.equal(failed.model, undefined);
  assert.equal(failed.account, undefined);
  const point = dataPoint(failed);
  assert.equal(blob(point, 'step'), 'model_wait');
  assert.equal(blob(point, 'outcome'), 'failed');
  assert.equal(blob(point, 'method'), 'codex');
  assert.equal(blob(point, 'error'), 'timeout');
  assert.equal(blob(point, 'surface'), 'model_unavailable');
  assert.equal(blob(point, 'op'), 'fetch_pending');
  assert.equal(blob(point, 'message_kind'), 'written');
  assert.equal(double(point, 'duration_ms'), 30001);
  assert.equal(double(point, 'attempts'), 60);
  assert.equal(double(point, 'calls_completed'), 58);
  assert.equal(double(point, 'calls_with_usage'), 0);
  assert.equal(double(point, 'last_completion_ms'), -1);

  const listed = dataPoint(sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'model_wait', action: 'success', agent: 'codex', duration_ms: 2100, attempts: 5, calls_completed: 5, calls_with_usage: 1, last_completion_ms: 2100, provider_state: 'listed', native_sync: 'queued' }));
  assert.equal(double(listed, 'last_completion_ms'), 2100);
  assert.equal(blob(listed, 'op'), 'listed');
  assert.equal(blob(listed, 'surface'), '');

  // Every word the sender can use is in the schema, and nothing else is kept.
  for (const state of ['unprobed', 'probe_failed', 'cached', 'listed', 'fetching', 'fetch_pending', 'list_error', 'empty', 'no_models', 'off', 'signed_out', 'excluded', 'file_error', 'missing']) {
    assert.equal(sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'model_wait', action: 'failed', provider_state: state }).provider_state, state);
  }
  for (const sync of ['written', 'skipped', 'in_sync', 'deferred', 'failed', 'no_link', 'unavailable', 'queued', 'not_allowed', 'empty', 'idle', 'none', 'not_running']) {
    assert.equal(sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'model_wait', action: 'failed', native_sync: sync }).native_sync, sync);
  }
  const free = sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'model_wait', action: 'failed', provider_state: 'chatgpt alice@example.com', native_sync: '/Users/alice/.codex/auth.json' });
  assert.equal(free.provider_state, undefined);
  assert.equal(free.native_sync, undefined);
  assert.equal(blob(dataPoint(free), 'op'), '');
  assert.equal(blob(dataPoint(free), 'message_kind'), '');
  // An op or message kind sent on this event is not stored in the reused columns.
  const other = dataPoint(sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'agent_enable', action: 'failed', op: 'login', message_kind: 'session' }));
  assert.equal(blob(other, 'op'), '');
  assert.equal(blob(other, 'message_kind'), '');
});

test('failure events keep the fixed RPC code and credential state in reused columns (FEN-1319)', () => {
  const user = '0192f3a4-5b6c-7d8e-9f01-23456789abcd';
  const blob = (point, slot) => point.blobs[schema.columns.blobs.indexOf(slot)];
  const enable = sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'agent_enable', action: 'failed', agent: 'codex', error: 'model', rpc_code: 'model_unavailable', detail: 'Sign-in imported, but /Users/alice' });
  assert.equal(enable.error, 'model');
  assert.equal(enable.rpc_code, 'model_unavailable');
  assert.equal(enable.detail, undefined);
  assert.equal(blob(dataPoint(enable), 'surface'), 'model_unavailable');
  assert.equal(blob(dataPoint(enable), 'route'), '');

  const imported = sanitizeEvent({ ...base, user_id: user, event: 'onboarding_action', step: 'credential_import', action: 'failed', agent: 'pi', error: 'auth', rpc_code: 'credentials_required', credential_state: 'not_signed_in' });
  assert.equal(blob(dataPoint(imported), 'surface'), 'credentials_required');
  assert.equal(blob(dataPoint(imported), 'route'), 'not_signed_in');
  assert.equal(blob(dataPoint(imported), 'method'), 'pi');

  const location = sanitizeEvent({ ...base, event: 'operation_finished', op: 'agent_location', step: 'cloud', outcome: 'failed', error: 'auth', rpc_code: 'credentials_required' });
  assert.equal(blob(dataPoint(location), 'surface'), 'credentials_required');

  const prepared = sanitizeEvent({ ...base, event: 'preparation_failed', step: 'sync_accounts', error: 'unknown', rpc_code: 'operation_failed', retrying: true, attempts: 1 });
  assert.equal(blob(dataPoint(prepared), 'surface'), 'operation_failed');

  const sync = sanitizeEvent({ ...base, event: 'credential_import', outcome: 'failed', error: 'timeout', rpc_code: 'operation_outcome_unknown', credential_state: 'signed_in' });
  assert.equal(blob(dataPoint(sync), 'surface'), 'operation_outcome_unknown');
  assert.equal(blob(dataPoint(sync), 'route'), 'signed_in');

  // Anything outside the lists is dropped, never stored as text.
  const free = sanitizeEvent({ ...base, event: 'preparation_failed', step: 'sync_accounts', error: 'unknown', rpc_code: 'exit 1 at /Users/alice/.codex/auth.json', credential_state: 'alice@example.com' });
  assert.equal(free.rpc_code, undefined);
  assert.equal(free.credential_state, undefined);
  assert.equal(blob(dataPoint(free), 'surface'), '');
  // A route sent on an event that stores credential_state there is not kept.
  assert.equal(blob(dataPoint(sanitizeEvent({ ...base, event: 'credential_import', outcome: 'ok', route: 'runtime', surface: 'panel' })), 'route'), '');
});

test('update transfer fields survive ingestion without changing other operation columns', async () => {
  for (const event of ['operation_finished', 'update_state']) {
    const { points, env } = recorder();
    const response = await handleTelemetry(post({ ...base, event, op: 'update_download', step: 'verify',
      download_method: 'fallback', fallback_reason: 'range_ignored', download_parts: 1,
      download_bytes: 12345, package_bytes: 12344, download_ms: 123, duration_ms: 456 }), env);
    assert.deepEqual(await response.json(), { accepted: 1, dropped: 0 });
    assert.equal(points[0].blobs[14], 'fallback');
    assert.equal(points[0].blobs[12], 'range_ignored');
    assert.deepEqual(points[0].doubles.slice(8, 11), [1, 12345, 12344]);
    assert.equal(points[0].doubles[15], 123);
  }
  const login = dataPoint(sanitizeEvent({ ...base, event: 'operation_finished', op: 'login', method: 'apple', route: 'sign_in' }));
  assert.equal(login.blobs[14], 'apple');
  assert.equal(login.blobs[12], 'sign_in');
  const invalid = sanitizeEvent({ ...base, event: 'update_state', download_method: 'https://private.example', fallback_reason: '/private/file' });
  assert.equal(invalid.download_method, undefined);
  assert.equal(invalid.fallback_reason, undefined);
});

test('update check retains bounded metadata diagnostics without changing other operations', () => {
  const raw = { ...base, event: 'operation_finished', op: 'update_check', outcome: 'failed', error: 'metadata',
    target_version: '0.5.63', update_source: 'r2', update_stage: 'checksum', update_reason: 'missing_digest',
    url: 'https://private.example', path: '/Users/private', error_text: 'private error' };
  const event = sanitizeEvent(raw);
  const point = dataPoint(event);
  assert.equal(event.error, 'metadata');
  assert.equal(point.blobs[12], 'r2');
  assert.equal(point.blobs[19], '0.5.63');
  assert.equal(point.blobs[11], 'checksum');
  assert.equal(point.blobs[14], 'missing_digest');
  const correlated = dataPoint(sanitizeEvent({ ...raw, project_id: INSTALL, message_id: SESSION, run_id: INSTALL }));
  assert.deepEqual(correlated.blobs.slice(16, 19), [INSTALL, SESSION, INSTALL]);
  const oldCheck = dataPoint(sanitizeEvent({ ...base, event: 'operation_finished', op: 'update_check', step: 'checking' }));
  assert.equal(oldCheck.blobs[11], 'checking');
  for (const field of ['url', 'path', 'error_text']) assert.equal(event[field], undefined);
  for (const value of ['0.5.63-dev.private', '0.5.63+private', '0.5.63\n', 'https://private.example', '/Users/private', '99999.5.63']) {
    assert.equal(sanitizeEvent({ ...raw, target_version: value }).target_version, undefined);
  }
  for (const field of ['update_source', 'update_stage', 'update_reason']) {
    assert.equal(sanitizeEvent({ ...raw, [field]: '/Users/private' })[field], undefined);
  }
  const other = sanitizeEvent({ ...raw, op: 'message_send', project_id: INSTALL, message_id: SESSION, run_id: INSTALL, message_kind: 'session' });
  for (const field of ['target_version', 'update_source', 'update_stage', 'update_reason']) assert.equal(other[field], undefined);
  assert.deepEqual(dataPoint(other).blobs.slice(16, 20), [INSTALL, SESSION, INSTALL, 'session']);
});
