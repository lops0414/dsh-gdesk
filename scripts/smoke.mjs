// End-to-end smoke test for the packaged plugin sidecar.
// Spawns plugin/bin/dshv-desktop.exe exactly like the JS host shell does,
// drives it over line-delimited JSON-RPC, and exercises the HTTP frame data
// plane used by the Web panel (frame fetch + panel-coordinate click).
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { existsSync, mkdirSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const exe = join(root, 'plugin', 'bin', 'dshv-desktop.exe');
const testGui = join(root, 'build', 'dshv-testgui.exe');
const outDir = join(root, '.selftest', 'node-smoke');
mkdirSync(outDir, { recursive: true });
if (!existsSync(exe)) throw new Error(`missing sidecar: ${exe}`);
if (!existsSync(testGui)) throw new Error(`missing testgui: ${testGui}`);

const port = 8790;
const child = spawn(exe, ['--rpc', 'stdio', '--instance-key', 'smoke', '--frame-host', '127.0.0.1',
  '--frame-port', String(port), '--frame-port-max', '8799'], {
  stdio: ['pipe', 'pipe', 'pipe'],
  windowsHide: true,
});const pending = new Map();
let seq = 0;
createInterface({ input: child.stdout }).on('line', (line) => {
  const t = line.trim();
  if (!t) return;
  let msg;
  try { msg = JSON.parse(t); } catch { return; }
  const p = pending.get(msg.id);
  if (!p) return;
  pending.delete(msg.id);
  msg.error ? p.reject(new Error(JSON.stringify(msg.error))) : p.resolve(msg.result);
});
child.stderr.on('data', (b) => process.stderr.write(String(b)));

function call(method, params = {}, timeoutMs = 60000) {
  const id = ++seq;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      pending.delete(id);
      reject(new Error(`timeout ${method}`));
    }, timeoutMs);
    pending.set(id, {
      resolve: (v) => { clearTimeout(timer); resolve(v); },
      reject: (e) => { clearTimeout(timer); reject(e); },
    });
    child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
  });
}

const steps = [];
const record = (name, ok, detail) => {
  steps.push({ name, ok, detail });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name} ${detail ?? ''}`);
};

// HTTP checks must hit THIS sidecar. Another instance (the plugin's own sidecar
// usually owns 8790) would otherwise answer, and its session cache would keep
// our test desktop's handle open so desktop.close could never succeed.
async function resolvePort() {
  for (let p = port; p <= 8799; p++) {
    try {
      const r = await fetch(`http://127.0.0.1:${p}/vdesk/version`, {
        cache: 'no-store',
        signal: AbortSignal.timeout(1000),
      });
      if (!r.ok) continue;
      const j = await r.json();
      if (j.pid === child.pid) return p;
    } catch {
      /* next port */
    }
  }
  throw new Error(`no frame server owned by pid ${child.pid}`);
}

const name = `dshv-node-${Date.now() % 1e6}`;
let created = false;
try {
  // No global desktop.sweep here: it would kill every dshv-* desktop, including
  // a demo the user is watching. Tests use unique names and close their own
  // desktop; orphan cleanup belongs to `dshv-desktop.exe --sweep`.
  const create = await call('desktop.create', { name, exe: testGui, withShell: false });
  created = true;
  record('desktop.create', create.windowReady === true,
    `pid=${create.pid} hwnd=${create.hwnd}`);

  const shot = join(outDir, '01.png');
  const cap = await call('capture.shot', { desktop: name, out: shot, fmt: 'png' }, 120000);
  record('capture.shot', existsSync(shot) && cap.width > 0 && cap.black === false,
    `${cap.width}x${cap.height} channel=${cap.channel}`);

  const typed = await call('input.type', { desktop: name, text: 'hello 世界 from node' });
  const read = await call('input.read_text', { desktop: name });
  record('input.type+read_text', read.text === 'hello 世界 from node',
    `method=${typed.method} source=${read.source}`);

  const zoomPath = join(outDir, '02-zoom.png');
  const zoom = await call('capture.zoom', {
    desktop: name, out: zoomPath, region: [100, 100, 320, 200], scale: 2,
  });
  record('capture.zoom', zoom.width === 640 && zoom.height === 400,
    `${zoom.width}x${zoom.height}`);

  const framePort = await resolvePort();
  const frameUrl = `http://127.0.0.1:${framePort}/vdesk/frame?desktop=${encodeURIComponent(name)}&channel=desktop`;
  const frame = await fetch(frameUrl);
  const fw = parseInt(frame.headers.get('x-frame-width') || '0', 10);
  const fh = parseInt(frame.headers.get('x-frame-height') || '0', 10);
  const sw = parseInt(frame.headers.get('x-source-width') || '0', 10);
  const sh = parseInt(frame.headers.get('x-source-height') || '0', 10);
  writeFileSync(join(outDir, '03-frame.png'), Buffer.from(await frame.arrayBuffer()));
  record('panel.frame', frame.status === 200 && fw > 0 && fh > 0,
    `status=${frame.status} port=${framePort} frame=${fw}x${fh} src=${sw}x${sh}`);

  const before = (await call('input.read_text', { desktop: name })).text;
  const clickResp = await fetch(`http://127.0.0.1:${framePort}/vdesk/input`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      desktop: name, kind: 'click',
      x: Math.round((680 * fw) / sw), y: Math.round((610 * fh) / sh),
      frameWidth: fw, frameHeight: fh, srcWidth: sw, srcHeight: sh,
    }),
  });
  const clickJson = await clickResp.json();
  await new Promise((r) => setTimeout(r, 400));
  const after = (await call('input.read_text', { desktop: name })).text;
  record('panel.click', after.length > before.length,
    `method=${clickJson.method} ${before.length}->${after.length}`);

  const procs = await call('desktop.processes', { desktop: name });
  record('desktop.processes', procs.ok === true && procs.processes.length > 0,
    `windows=${procs.processes.length}`);

  const closed = await call('desktop.close', { name });
  created = false;
  const list = await call('desktop.list');
  record('desktop.close', closed.closed === true && !list.desktops.includes(name),
    `orphans=${list.count}`);

  const passes = steps.filter((s) => s.ok).length;
  writeFileSync(join(outDir, 'report.json'), JSON.stringify({ ok: passes === steps.length, steps }, null, 2));
  console.log(`\n${passes}/${steps.length} checks passed`);
  process.exitCode = passes === steps.length ? 0 : 1;
} catch (e) {
  record('fatal', false, String(e));
  process.exitCode = 1;
} finally {
  if (created) {
    await call('desktop.close', { name }).catch(() => {});
  }
  await new Promise((resolve) => {
    const timer = setTimeout(() => {
      try { child.kill(); } catch {}
      resolve();
    }, 2500);
    child.once('exit', () => {
      clearTimeout(timer);
      resolve();
    });
    try { child.stdin.end(); } catch { resolve(); }
  });
}