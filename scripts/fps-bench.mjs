// Frame-pipeline benchmark: drives the real Go sidecar and reports where the
// time goes (compose / encode / transport) plus achieved fps.
//
//   node scripts/fps-bench.mjs            # HTTP frame endpoint, 1280px, q70
//   BENCH_MODE=ws node scripts/fps-bench.mjs
//   BENCH_W=960 BENCH_Q=55 BENCH_N=60 node scripts/fps-bench.mjs
//
// Env: BENCH_MODE=http|ws, BENCH_W (long edge, default 1280), BENCH_Q (jpeg
// quality, default 70), BENCH_N (frames, default 40), BENCH_EXE (default the
// test GUI), BENCH_PORT (default 8794).
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const exe = join(root, 'plugin', 'bin', 'dshv-desktop.exe');
const testGui = join(root, 'build', 'dshv-testgui.exe');
const mode = process.env.BENCH_MODE || 'http';
const width = Number(process.env.BENCH_W || 1280);
const quality = Number(process.env.BENCH_Q || 70);
const frames = Number(process.env.BENCH_N || 40);
const port = Number(process.env.BENCH_PORT || 8794);
const appExe = process.env.BENCH_EXE || testGui;
const name = `dshv-bench-${Date.now() % 1e6}`;

const pct = (arr, p) => {
  if (!arr.length) return 0;
  const s = [...arr].sort((a, b) => a - b);
  return s[Math.min(s.length - 1, Math.floor((p / 100) * s.length))];
};
const avg = (arr) => (arr.length ? arr.reduce((a, b) => a + b, 0) / arr.length : 0);

const child = spawn(exe, ['--rpc', 'stdio', '--instance-key', 'bench',
  '--frame-host', '127.0.0.1', '--frame-port', String(port), '--frame-port-max', '8799'], {
  stdio: ['pipe', 'pipe', 'pipe'],
  windowsHide: true,
});
const pending = new Map();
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
child.stderr.on('data', (b) => {
  const s = String(b);
  if (process.env.BENCH_VERBOSE) process.stderr.write(s);
});
function call(method, params = {}, timeoutMs = 60000) {
  const id = ++seq;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`timeout ${method}`)); }, timeoutMs);
    pending.set(id, { resolve: (v) => { clearTimeout(timer); resolve(v); }, reject: (e) => { clearTimeout(timer); reject(e); } });
    child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
  });
}

async function resolvePort() {
  for (let p = port; p <= 8799; p++) {
    try {
      const r = await fetch(`http://127.0.0.1:${p}/vdesk/version`, { signal: AbortSignal.timeout(800) });
      if (!r.ok) continue;
      const j = await r.json();
      if (j.pid === child.pid) return p;
    } catch {}
  }
  throw new Error(`no frame server for pid ${child.pid}`);
}

function httpFrame(base) {
  const refresh = process.env.BENCH_REFRESH ? '&refresh=1' : '';
  return async () => {
    const t0 = performance.now();
    const r = await fetch(`${base}/vdesk/frame?desktop=${encodeURIComponent(name)}&channel=desktop&fmt=jpeg&q=${quality}&w=${width}${refresh}&t=${Date.now()}`, { cache: 'no-store' });
    if (!r.ok) throw new Error(`frame HTTP ${r.status}`);
    const buf = await r.arrayBuffer();
    return {
      ms: performance.now() - t0,
      bytes: buf.byteLength,
      compose: Number(r.headers.get('x-compose-ms') || 0),
      encode: Number(r.headers.get('x-encode-ms') || 0),
      total: Number(r.headers.get('x-total-ms') || 0),
      windows: Number(r.headers.get('x-windows') || 0),
    };
  };
}

function wsFrame(base) {
  const refresh = process.env.BENCH_REFRESH ? '&refresh=1' : '';
  const wsUrl = base.replace('http://', 'ws://') + `/vdesk/stream?desktop=${encodeURIComponent(name)}&fmt=jpeg&q=${quality}&w=${width}${refresh}`;
  const ws = new WebSocket(wsUrl);
  ws.binaryType = 'arraybuffer';
  const queue = [];
  let notify = null;
  let closed = false;
  ws.onmessage = (ev) => {
    const data = ev.data instanceof ArrayBuffer
      ? ev.data
      : (ev.data && ev.data.buffer instanceof ArrayBuffer ? ev.data.buffer : null);
    if (!data) {
      console.error('ws unexpected payload', ev.data && ev.data.constructor && ev.data.constructor.name);
      return;
    }
    queue.push(data);
    if (notify) { const n = notify; notify = null; n(queue.shift()); }
  };
  ws.onclose = () => { closed = true; if (notify) { const n = notify; notify = null; n(); } };
  const next = () => new Promise((resolve, reject) => {
    if (queue.length) return resolve(queue.shift());
    if (closed) return reject(new Error('stream closed'));
    notify = resolve;
  });
  // Header layout mirrors internal/stream: magic 'V''D', ver, w, h, srcW, srcH,
  // cursorX, cursorY, flags, totalMs, composeMs, encodeMs, payload length.
  const parse = (buf) => {
    const dv = new DataView(buf);
    let o = 0;
    const magic = String.fromCharCode(dv.getUint8(o), dv.getUint8(o + 1)); o += 2;
    const ver = dv.getUint8(o); o += 1;
    const w = dv.getUint16(o, true); o += 2;
    const h = dv.getUint16(o, true); o += 2;
    const srcW = dv.getUint16(o, true); o += 2;
    const srcH = dv.getUint16(o, true); o += 2;
    const cx = dv.getInt16(o, true); o += 2;
    const cy = dv.getInt16(o, true); o += 2;
    const flags = dv.getUint8(o); o += 1;
    const totalMs = dv.getUint16(o, true); o += 2;
    const composeMs = dv.getUint16(o, true); o += 2;
    const encodeMs = dv.getUint16(o, true); o += 2;
    return { magic, ver, w, h, srcW, srcH, cx, cy, flags, totalMs, composeMs, encodeMs, header: o };
  };
  return async () => {
    const buf = await next();
    const t0 = performance.now();
    const meta = parse(buf);
    const jpeg = buf.slice(meta.header);
    if (typeof createImageBitmap === 'function') {
      await createImageBitmap(new Blob([jpeg], { type: 'image/jpeg' }));
    }
    return {
      ms: performance.now() - t0,
      bytes: jpeg.byteLength,
      compose: meta.composeMs,
      encode: meta.encodeMs,
      total: meta.totalMs,
      windows: 0,
    };
  };
}

let created = false;
try {
  const c = await call('desktop.create', { name, exe: appExe, withShell: false });
  created = true;
  await new Promise((r) => setTimeout(r, 1200));
  const bound = await resolvePort();
  const base = `http://127.0.0.1:${bound}`;
  const grab = mode === 'ws' ? wsFrame(base) : httpFrame(base);

  for (let i = 0; i < 5; i++) await grab();
  const samples = [];
  const wall0 = performance.now();
  for (let i = 0; i < frames; i++) {
    if (process.env.BENCH_CHANGE) {
      // Force a repaint each frame: clicking the test GUI appends a line, so
      // the canvas really changes and the dirty-capture path is exercised.
      await call('input.click', { desktop: name, x: 680, y: 610 }).catch(() => {});
    }
    samples.push(await grab());
  }
  const wall = performance.now() - wall0;

  const fmt = (arr, f = 1) => arr.map((v) => v.toFixed(f)).join('/');
  console.log(`mode=${mode} size=${width} q=${quality} frames=${frames} desktop=${name}`);
  console.log(`fps=${(frames / (wall / 1000)).toFixed(1)}  wall=${wall.toFixed(0)}ms`);
  console.log(`client_ms avg/p50/p95/max = ${fmt([avg(samples.map((s) => s.ms)), pct(samples.map((s) => s.ms), 50), pct(samples.map((s) => s.ms), 95), Math.max(...samples.map((s) => s.ms))])}`);
  console.log(`server total_ms  avg/p95   = ${fmt([avg(samples.map((s) => s.total)), pct(samples.map((s) => s.total), 95)])}`);
  console.log(`compose_ms       avg/p95   = ${fmt([avg(samples.map((s) => s.compose)), pct(samples.map((s) => s.compose), 95)])}`);
  console.log(`encode_ms        avg/p95   = ${fmt([avg(samples.map((s) => s.encode)), pct(samples.map((s) => s.encode), 95)])}`);
  console.log(`windows=${samples[0].windows} bytes avg=${Math.round(avg(samples.map((s) => s.bytes)))}`);
  console.log(JSON.stringify({ mode, width, quality, frames, fps: frames / (wall / 1000), samples }));
} catch (e) {
  console.error('FAIL', e);
  process.exitCode = 1;
} finally {
  if (created) await call('desktop.close', { name }).catch(() => {});
  await new Promise((resolve) => {
    const t = setTimeout(() => { try { child.kill(); } catch {} resolve(); }, 2000);
    child.once('exit', () => { clearTimeout(t); resolve(); });
    try { child.stdin.end(); } catch { resolve(); }
  });
}
