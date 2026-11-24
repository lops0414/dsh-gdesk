// Regression test for the panel's frame-server port selection (the P0 fix:
// "a stale binary on the lowest port must not win").
//
//   node scripts/client-probe-test.mjs
//
// It loads plugin/client.js unchanged in Node with a stubbed fetch, so the
// shipped probeFrameServers()/frameBase() code is what gets exercised:
//   - dsh-app:// origin must still resolve to loopback (frameBase)
//   - the newest buildTime wins even when a lower port answers first
//   - legacy sidecars (no /vdesk/version) are still usable, ranked last
//   - multiple responders set mixed=true and list every instance

globalThis.__VDESK_TEST_HOOK__ = true;
// The DSH Desktop page origin; frameBase() must turn this into http://127.0.0.1.
globalThis.location = { protocol: 'dsh-app:', hostname: 'app' };

const steps = [];
const record = (name, ok, detail) => {
  steps.push({ name, ok, detail });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name} ${detail ?? ''}`);
};

const json = (body, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

const seen = [];
function makeFetch(table) {
  return async (url) => {
    seen.push(url);
    const port = Number(new URL(url).port);
    const path = new URL(url).pathname;
    const entry = table[port];
    if (!entry) throw new Error(`connection refused :${port}`);
    if (path === '/vdesk/version') {
      return entry.version ? json(entry.version) : json({ error: 'not found' }, 404);
    }
    if (path === '/vdesk/desktops') {
      return json({ desktops: entry.desktops });
    }
    return json({ error: 'not found' }, 404);
  };
}

const table = {
  8790: {
    // Old build answering on the first port: must lose to 8791.
    version: {
      ok: true, version: '0.2.0-go', commit: 'old0001', buildTime: 100,
      builtAt: '2026-01-01T00:00:00Z', pid: 11, port: 8790,
      instanceKey: 'old', desktops: ['dshv-a'], desktopCount: 1,
    },
    desktops: ['dshv-a'],
  },
  8791: {
    version: {
      ok: true, version: '0.2.0-go', commit: 'new0002', buildTime: 200,
      builtAt: '2026-02-02T00:00:00Z', pid: 22, port: 8791,
      instanceKey: 'plugin', desktops: ['dshv-a', 'dshv-b'], desktopCount: 2,
    },
    desktops: ['dshv-a', 'dshv-b'],
  },
  8792: {
    // Pre-handshake sidecar: no /vdesk/version, only the legacy list.
    version: null,
    desktops: ['dshv-c'],
  },
};

globalThis.fetch = makeFetch(table);
await import('../plugin/client.js');
const probe = globalThis.__vdeskProbeFrameServers;
if (typeof probe !== 'function') {
  console.error('FAIL hook missing: __vdeskProbeFrameServers not exposed');
  process.exit(1);
}

try {
  const r = await probe();
  record('frameBase.loopback', seen.length > 0 && seen.every((u) => u.startsWith('http://127.0.0.1:')),
    `${seen.length} requests, first=${seen[0]}`);
  record('probe.newest-wins', r !== null && r.port === 8791,
    `chosen=:${r?.port} commit=${r?.version?.commit}`);
  record('probe.desktops', r?.desktops?.join(',') === 'dshv-a,dshv-b', `${r?.desktops?.join(',')}`);
  record('probe.mixed', r?.mixed === true && r?.instances?.length === 3,
    `instances=${r?.instances?.map((i) => `${i.port}:${i.commit}`).join(' ')}`);
  const legacy = r?.instances?.find((i) => i.port === 8792);
  record('probe.legacy-ranked', legacy?.commit === 'unknown' && r.instances[2].port === 8792,
    `legacy=${legacy?.commit}`);

  // Only a pre-handshake sidecar: still usable, version is null.
  globalThis.fetch = makeFetch({ 8794: { version: null, desktops: ['dshv-only'] } });
  const r2 = await probe();
  record('probe.legacy-only', r2?.port === 8794 && r2?.version === null && r2?.mixed === false,
    `chosen=:${r2?.port} version=${r2?.version}`);

  // Nothing listening: the panel must report "no frame server", not throw.
  globalThis.fetch = makeFetch({});
  const r3 = await probe();
  record('probe.none', r3 === null, `result=${r3}`);
} catch (e) {
  record('fatal', false, String(e));
}

const passes = steps.filter((s) => s.ok).length;
console.log(`\n${passes}/${steps.length} checks passed`);
process.exitCode = passes === steps.length ? 0 : 1;
