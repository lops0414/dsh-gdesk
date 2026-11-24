// Manual acceptance: launch Notepad on a virtual desktop, type 100 Chinese
// characters, read them back and capture screenshots.
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const exe = process.env.SIDECAR || join(root, 'plugin', 'bin', 'dshv-desktop.exe');
const outDir = join(root, '.selftest', 'notepad');
mkdirSync(outDir, { recursive: true });
const port = 8792;
const name = `dshv-notepad-${Date.now() % 1e6}`;
const text = '虚拟桌面文本输入测试'.repeat(20).slice(0, 100);

const child = spawn(exe, ['--rpc', 'stdio', '--instance-key', 'notepad', '--frame-host', '127.0.0.1',
  '--frame-port', String(port), '--frame-port-max', '8799'], {
  stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true,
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
child.stderr.on('data', (b) => process.stderr.write(String(b)));

function call(method, params = {}, timeoutMs = 60000) {
  const id = ++seq;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`timeout ${method}`)); }, timeoutMs);
    pending.set(id, { resolve: (v) => { clearTimeout(timer); resolve(v); }, reject: (e) => { clearTimeout(timer); reject(e); } });
    child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
  });
}

const report = { desktop: name, requestedChars: [...text].length, steps: [] };
const step = (name, ok, detail) => {
  report.steps.push({ name, ok, detail });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name} ${detail ?? ''}`);
};

let created = false;
try {
  // No global sweep: it would destroy the demo desktop the user may be
  // watching. This test creates and closes its own dshv-notepad-* desktop.
  const c = await call('desktop.create', { name, exe: 'C:\\Windows\\System32\\notepad.exe', withShell: false });
  created = true;
  report.pid = c.pid;
  report.hwnd = c.hwnd;
  step('desktop.create', c.windowReady === true, `pid=${c.pid} hwnd=${c.hwnd} class=${c.windowClass ?? ''}`);

  const inspect = await call('debug.windows', { desktop: name });
  report.windows = inspect.windows;
  console.log('WINDOWS', JSON.stringify(inspect.windows, null, 2));

  const typed = await call('input.type', { desktop: name, text });
  const read = await call('input.read_text', { desktop: name });
  const got = read.text ?? '';
  report.typed = text;
  report.readback = got;
  report.method = typed.method;
  report.source = read.source;
  step('type 100 chars', [...got].filter((ch) => ch !== '\r').length === 100,
    `method=${typed.method} source=${read.source} got=${[...got].filter((ch) => ch !== '\r').length}`);

  const shotDesktop = join(outDir, 'notepad-desktop.png');
  const cap1 = await call('capture.shot', { desktop: name, out: shotDesktop, fmt: 'png', channel: 'desktop' }, 120000);
  step('screenshot desktop', existsSync(shotDesktop) && cap1.black === false && cap1.width > 0,
    `${cap1.width}x${cap1.height} bytes=${cap1.bytes}`);

  const shotPw = join(outDir, 'notepad-window.png');
  const cap2 = await call('capture.shot', { desktop: name, out: shotPw, fmt: 'png', channel: 'printwindow' }, 120000);
  step('screenshot printwindow', existsSync(shotPw) && cap2.black === false, `${cap2.width}x${cap2.height}`);

  const procs = await call('desktop.processes', { desktop: name });
  report.processes = procs.processes;
  step('processes', Array.isArray(procs.processes) && procs.processes.length > 0,
    (procs.processes || []).map((p) => `${p.class}:${p.title}`).join(' | '));

  const closed = await call('desktop.close', { name });
  created = false;
  step('desktop.close', closed.closed === true, JSON.stringify(closed));
} catch (e) {
  step('fatal', false, String(e));
} finally {
  if (created) await call('desktop.close', { name }).catch(() => {});
  writeFileSync(join(outDir, 'report.json'), JSON.stringify(report, null, 2));
  await new Promise((resolve) => {
    const timer = setTimeout(() => { try { child.kill(); } catch {} resolve(); }, 2500);
    child.once('exit', () => { clearTimeout(timer); resolve(); });
    try { child.stdin.end(); } catch { resolve(); }
  });
}