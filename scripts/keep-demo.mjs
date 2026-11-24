// Keep a demo desktop alive for the DSH panel: Notepad + 100 Chinese chars.
// The panel connects to the plugin's frame server (8790), which enumerates all
// desktops in the window station, so this helper's desktop is visible there.
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const exe = join(root, 'plugin', 'bin', 'dshv-desktop.exe');
const name = process.env.DEMO_NAME || 'dshv-demo';
const port = Number(process.env.DEMO_PORT || 8793);
const text = '虚拟桌面文本输入测试'.repeat(10); // 100 chars

const child = spawn(exe, ['--rpc', 'stdio', '--instance-key', 'demo', '--frame-host', '127.0.0.1',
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

const list = await call('desktop.list');
if (list.desktops?.includes(name)) {
  await call('desktop.close', { name });
}
const created = await call('desktop.create', { name, exe: 'C:\\Windows\\System32\\notepad.exe' });
const typed = await call('input.type', { desktop: name, text });
const read = await call('input.read_text', { desktop: name });
console.log(JSON.stringify({
  ready: true, desktop: name, pid: created.pid, hwnd: created.hwnd,
  chars: [...(read.text || '')].filter((c) => c !== '\r').length,
  method: typed.method, source: read.source,
}));

process.on('SIGTERM', async () => {
  await call('desktop.close', { name }).catch(() => {});
  process.exit(0);
});
setInterval(() => {}, 1 << 30);