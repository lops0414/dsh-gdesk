// Acceptance test for the single-instance lock and the /vdesk/version
// handshake (handoff doc P0-1: multiple sidecars on 8790..8799, the panel
// could connect to a stale binary).
//
//   node scripts/instance-test.mjs
//
// Checks:
//   1. a sidecar acquires its instance key and answers /vdesk/version
//   2. a second sidecar with the SAME key + --require-single-instance waits
//      ~3s, then exits 75 without binding a port
//   2b. the same conflict WITHOUT the flag keeps serving (advisory default:
//      remove_bundle leaves the previous sidecar alive)
//   3. a sidecar with a DIFFERENT key coexists (both versions answer)
//   4. closing the first releases the lock: a new one can take the same key
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const exe = process.env.SIDECAR || join(root, 'plugin', 'bin', 'dshv-desktop.exe');
const outDir = join(root, '.selftest', 'instance');
mkdirSync(outDir, { recursive: true });
if (!existsSync(exe)) throw new Error(`missing sidecar: ${exe}`);

const steps = [];
const record = (name, ok, detail) => {
  steps.push({ name, ok, detail });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name} ${detail ?? ''}`);
};

function start(key, port, extra = []) {
  const proc = spawn(exe, [
    '--rpc', 'stdio',
    '--instance-key', key,
    '--frame-host', '127.0.0.1',
    '--frame-port', String(port),
    '--frame-port-max', '8799',
    ...extra,
  ], { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
  const pending = new Map();
  let seq = 0;
  let stderr = '';
  createInterface({ input: proc.stdout }).on('line', (line) => {
    const t = line.trim();
    if (!t) return;
    let msg;
    try { msg = JSON.parse(t); } catch { return; }
    const p = pending.get(msg.id);
    if (!p) return;
    pending.delete(msg.id);
    msg.error ? p.reject(new Error(JSON.stringify(msg.error))) : p.resolve(msg.result);
  });
  proc.stderr.on('data', (b) => { stderr += String(b); });
  const call = (method, params = {}, timeoutMs = 15000) => {
    const id = ++seq;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => { pending.delete(id); reject(new Error(`timeout ${method}`)); }, timeoutMs);
      pending.set(id, {
        resolve: (v) => { clearTimeout(timer); resolve(v); },
        reject: (e) => { clearTimeout(timer); reject(e); },
      });
      proc.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
    });
  };
  const exited = new Promise((resolve) => proc.once('exit', (code) => resolve(code)));
  return { proc, call, exited, stderr: () => stderr };
}

async function version(port) {
  const res = await fetch(`http://127.0.0.1:${port}/vdesk/version`, { cache: 'no-store' });
  if (!res.ok) throw new Error(`version HTTP ${res.status}`);
  return { json: await res.json(), headers: res.headers };
}

async function waitVersion(port, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  let last;
  while (Date.now() < deadline) {
    try {
      return await version(port);
    } catch (e) {
      last = e;
      await new Promise((r) => setTimeout(r, 150));
    }
  }
  throw last ?? new Error(`no /vdesk/version on ${port}`);
}

async function closeSidecar(s) {
  try { s.proc.stdin.end(); } catch {}
  await Promise.race([s.exited, new Promise((r) => setTimeout(r, 4000))]);
  try { s.proc.kill(); } catch {}
}

const KEY = 'instance-test-a';
const PORT_A = 8796;
const PORT_B = 8797;
let a = null;
let b2 = null;
let c = null;
let d = null;
try {
  // --- 1. first sidecar takes the key and reports its build -----------------
  a = start(KEY, PORT_A);
  const va = await waitVersion(PORT_A);
  const vj = va.json;
  record('version.endpoint', vj.ok === true && Array.isArray(vj.desktops),
    `port=${vj.port} pid=${vj.pid} key=${vj.instanceKey} commit=${vj.commit} buildTime=${vj.buildTime}`);
  record('version.pid-match', vj.pid === a.proc.pid,
    `version.pid=${vj.pid} spawned=${a.proc.pid}`);
  record('version.build-identity', typeof vj.commit === 'string' && vj.commit.length > 0 && Number(vj.buildTime) > 0,
    `commit=${vj.commit} builtAt=${vj.builtAt} go=${vj.goVersion}`);
  record('version.headers', va.headers.get('x-build') === vj.commit &&
    va.headers.get('x-version') === vj.version && va.headers.get('x-instance-key') === KEY,
    `X-Build=${va.headers.get('x-build')} X-Version=${va.headers.get('x-version')}`);

  // --- 2. same key in strict mode: the newcomer must bail out --------------
  const b = start(KEY, PORT_B, ['--require-single-instance']);
  const t0 = Date.now();
  const codeB = await Promise.race([b.exited, new Promise((r) => setTimeout(() => r('timeout'), 15000))]);
  const waitedMs = Date.now() - t0;
  record('instance.conflict-exit', codeB === 75 && waitedMs >= 2500,
    `exit=${codeB} waitedMs=${waitedMs} stderr=${JSON.stringify(b.stderr().trim().split('\n').pop() || '')}`);
  record('instance.conflict-no-port', await version(PORT_B).then(() => false).catch(() => true),
    `port ${PORT_B} untouched`);

  // --- 2b. same key in the default (advisory) mode: keeps serving ----------
  // `plugin_manager remove_bundle` does not dispose the active plugin fiber, so
  // a surviving sidecar must not block the newly installed plugin.
  const b2run = start(KEY, PORT_B);
  b2 = b2run;
  const vb2 = await waitVersion(PORT_B);
  record('instance.advisory-default', vb2.json.ok === true && vb2.json.pid !== vj.pid,
    `serving anyway: pid=${vb2.json.pid} key=${vb2.json.instanceKey}`);
  await closeSidecar(b2run);
  b2 = null;

  // --- 3. different key: both serve, versions differ by pid -----------------
  c = start('instance-test-b', PORT_B);
  const vc = await waitVersion(PORT_B);
  record('instance.coexist', vj.pid !== vc.json.pid && vc.json.instanceKey === 'instance-test-b',
    `pids=${vj.pid},${vc.json.pid} keys=${vj.instanceKey},${vc.json.instanceKey}`);
  record('instance.same-build', vj.buildTime === vc.json.buildTime && vj.commit === vc.json.commit,
    `buildTime=${vj.buildTime} commit=${vj.commit}`);

  // --- 4. releasing key A lets a new sidecar take it ------------------------
  await closeSidecar(a);
  a = null;
  d = start(KEY, PORT_A);
  const vd = await waitVersion(PORT_A);
  record('instance.lock-released', vd.json.ok === true && vd.json.instanceKey === KEY,
    `new pid=${vd.json.pid}`);
} catch (e) {
  record('fatal', false, String(e));
} finally {
  for (const s of [a, b2, c, d]) {
    if (s) await closeSidecar(s);
  }
  const passes = steps.filter((s) => s.ok).length;
  writeFileSync(join(outDir, 'report.json'), JSON.stringify({ ok: passes === steps.length, steps }, null, 2));
  console.log(`\n${passes}/${steps.length} checks passed`);
  process.exitCode = passes === steps.length ? 0 : 1;
}
