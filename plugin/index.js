/**
 * dsh-vdesktop-go — Host half.
 *
 * Zero desktop logic lives here: this module only spawns the Go sidecar,
 * registers the 12 `vdesk_*` tools and forwards every call over line-delimited
 * JSON-RPC. All Win32 work (desktops, capture, input, sweeping, frame data
 * plane) is implemented in Go.
 */
import { spawn } from 'node:child_process';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';

export const name = 'dsh-vdesktop-go';
export const inject = ['tools'];

const here = (p) => fileURLToPath(new URL(p, import.meta.url));

const defaultConfig = {
  sidecarPath: here('./bin/dshv-desktop.exe'),
  sidecarArgs: ['--rpc', 'stdio'],
  // One sidecar per instance key: a second one with the same key exits 75
  // instead of racing the first for ports/desktops. Give a second DSH profile
  // its own key to run both.
  instanceKey: 'plugin',
  callTimeoutMs: 60000,
  frameHost: '127.0.0.1',
  framePort: 8790,
  framePortMax: 8799,
};

class StdioRpc {
  constructor(opts) {
    this.opts = opts;
    this.proc = null;
    this.pending = new Map();
    this.seq = 0;
    this.starting = null;
  }

  get alive() {
    return !!this.proc && this.proc.exitCode === null && !this.proc.killed;
  }

  async start() {
    if (this.alive) return;
    if (this.starting) return this.starting;
    this.starting = new Promise((resolve, reject) => {
      const args = [
        ...this.opts.args,
        '--instance-key', String(this.opts.instanceKey ?? 'plugin'),
        '--frame-host', String(this.opts.frameHost),
        '--frame-port', String(this.opts.framePort),
        '--frame-port-max', String(this.opts.framePortMax),
      ];
      const proc = spawn(this.opts.command, args, {
        env: { ...process.env },
        windowsHide: true,
        stdio: ['pipe', 'pipe', 'pipe'],
      });
      this.proc = proc;
      proc.once('error', (e) => {
        this.starting = null;
        reject(e);
      });
      proc.once('spawn', () => {
        this.starting = null;
        resolve();
      });
      proc.once('exit', (code, signal) => {
        this.proc = null;
        const hint = code === 75
          ? ' (single-instance conflict: another dshv-desktop holds this instanceKey; close it or set a distinct instanceKey)'
          : '';
        for (const [id, p] of this.pending) {
          clearTimeout(p.timer);
          p.reject(new Error(`sidecar exited code=${code} signal=${signal}${hint}`));
          this.pending.delete(id);
        }
      });
      const rl = createInterface({ input: proc.stdout });
      rl.on('line', (line) => {
        const trimmed = line.trim();
        if (!trimmed) return;
        let msg;
        try {
          msg = JSON.parse(trimmed);
        } catch {
          return;
        }
        if (typeof msg.id !== 'number') return;
        const p = this.pending.get(msg.id);
        if (!p) return;
        this.pending.delete(msg.id);
        clearTimeout(p.timer);
        if (msg.error) {
          p.reject(new Error(`${msg.error.code ?? ''} ${msg.error.message ?? 'rpc error'}`));
        } else {
          p.resolve(msg.result);
        }
      });
      proc.stderr.on('data', (b) => {
        const text = String(b).trim();
        if (text) console.error('[dsh-vdesktop-go]', text);
      });
    });
    return this.starting;
  }

  async call(method, params, timeoutMs) {
    if (!this.alive) await this.start();
    const id = ++this.seq;
    const wait = timeoutMs ?? this.opts.callTimeoutMs;
    const payload = JSON.stringify({ jsonrpc: '2.0', id, method, params: params ?? {} }) + '\n';
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`rpc timeout: ${method} after ${wait}ms`));
      }, wait);
      this.pending.set(id, { resolve, reject, timer });
      this.proc.stdin.write(payload, (err) => {
        if (err) {
          this.pending.delete(id);
          clearTimeout(timer);
          reject(err);
        }
      });
    });
  }

  async stop() {
    if (!this.proc) return;
    const proc = this.proc;
    try {
      proc.stdin.end();
    } catch {}
    await new Promise((resolve) => {
      const t = setTimeout(() => {
        try {
          proc.kill();
        } catch {}
        resolve();
      }, 2000);
      proc.once('exit', () => {
        clearTimeout(t);
        resolve();
      });
    });
    this.proc = null;
  }
}

const output = {
  schema: { type: 'object' },
  render: (_args, value) => [{ type: 'text', text: JSON.stringify(value ?? null) }],
};

function tool(def) {
  return { ...def, output };
}

function buildTools(supervisor) {
  return [
    tool({
      name: 'vdesk_desktop_create',
      description: 'Create an isolated desktop and launch a GUI application on it; returns the desktop handle, PID and top-level HWND.',
      parameters: {
        type: 'object',
        properties: {
          name: { type: 'string', description: 'Desktop name; the dshv- prefix is recommended, e.g. dshv-e2e' },
          exe: { type: 'string', description: 'Full executable path, e.g. C:\\Windows\\System32\\notepad.exe' },
          args: { type: 'string', description: 'Optional command line arguments as one string' },
        },
        required: ['name', 'exe'],
      },
      execute: async (p) => supervisor.call('desktop.create', p),
    }),
    tool({
      name: 'vdesk_desktop_close',
      description: 'Close the named virtual desktop and terminate the processes running on it.',
      parameters: {
        type: 'object',
        properties: { name: { type: 'string', description: 'Desktop name to close' } },
        required: ['name'],
      },
      execute: async (p) => supervisor.call('desktop.close', p),
    }),
    tool({
      name: 'vdesk_desktop_list',
      description: 'List every dshv-* virtual desktop.',
      parameters: { type: 'object', properties: {} },
      execute: async () => supervisor.call('desktop.list', {}),
    }),
    tool({
      name: 'vdesk_screenshot',
      description: 'Capture the named virtual desktop to the out path and return the image file information.',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          out: { type: 'string', description: 'Output image path (jpg recommended)' },
          fmt: { type: 'string', description: 'jpeg or png, default png' },
          quality: { type: 'number', description: 'JPEG quality 1-100, default 80' },
        },
        required: ['desktop', 'out'],
      },
      execute: async (p) => supervisor.call('capture.shot', p, 120000),
    }),
    tool({
      name: 'vdesk_type',
      description: 'Write text into the target window on a virtual desktop (Edit child via WM_SETTEXT, otherwise per-character WM_CHAR).',
      parameters: {
        type: 'object',
        properties: { desktop: { type: 'string' }, text: { type: 'string' } },
        required: ['desktop', 'text'],
      },
      execute: async (p) => supervisor.call('input.type', p),
    }),
    tool({
      name: 'vdesk_click',
      description: 'Send a mouse click to the target window on a virtual desktop (desktop physical pixels, PostMessage client coordinates).',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          x: { type: 'number' },
          y: { type: 'number' },
          button: { type: 'string', description: 'left or right, default left' },
        },
        required: ['desktop', 'x', 'y'],
      },
      execute: async (p) => supervisor.call('input.click', p),
    }),
    tool({
      name: 'vdesk_read_text',
      description: 'Read the target window text on a virtual desktop (Edit child preferred).',
      parameters: {
        type: 'object',
        properties: { desktop: { type: 'string' } },
        required: ['desktop'],
      },
      execute: async (p) => supervisor.call('input.read_text', p),
    }),
    tool({
      name: 'vdesk_save_file',
      description: 'Read the target window text and write it to the given file path.',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          path: { type: 'string', description: 'Destination file path, e.g. D:\\test.txt' },
        },
        required: ['desktop', 'path'],
      },
      execute: async (p) => supervisor.call('save.file', p),
    }),
    tool({
      name: 'vdesk_orphan_sweep',
      description: 'Close every orphan dshv-* virtual desktop.',
      parameters: { type: 'object', properties: {} },
      execute: async () => supervisor.call('desktop.sweep', {}),
    }),
    tool({
      name: 'vdesk_keyboard',
      description: 'Keyboard action: type text; press a single key (Enter/F5/F12); hotkey a combination (ctrl+s, ctrl+shift+i).',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          action: { type: 'string', description: 'type, press or hotkey' },
          text: { type: 'string', description: 'type only' },
          key: { type: 'string', description: 'press only, e.g. enter/escape/f5/f12' },
          keys: { type: 'array', items: { type: 'string' }, description: 'hotkey only, e.g. ["ctrl","s"]' },
          repeat: { type: 'number' },
          perCharDelayMs: { type: 'number' },
        },
        required: ['desktop', 'action'],
      },
      execute: async (p) => supervisor.call('input.keyboard', p, 30000),
    }),
    tool({
      name: 'vdesk_mouse',
      description: 'Mouse action: move/click/double_click/right_click/middle_click/drag/scroll. Coordinates are desktop physical pixels.',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          action: { type: 'string' },
          x: { type: 'number' },
          y: { type: 'number' },
          x2: { type: 'number', description: 'drag end x' },
          y2: { type: 'number', description: 'drag end y' },
          steps: { type: 'number' },
          delta: { type: 'number', description: 'scroll delta, positive is up' },
        },
        required: ['desktop', 'action'],
      },
      execute: async (p) => supervisor.call('input.mouse', p, 30000),
    }),
    tool({
      name: 'vdesk_zoom',
      description: 'Capture a desktop region at 1x-4x and write it to disk. region=[x,y,w,h] in desktop physical pixels.',
      parameters: {
        type: 'object',
        properties: {
          desktop: { type: 'string' },
          out: { type: 'string', description: 'Output file path (png recommended)' },
          region: { type: 'array', items: { type: 'number' }, description: '[x,y,w,h]' },
          scale: { type: 'number', description: '1.0-4.0, default 2.0' },
          fmt: { type: 'string', description: 'png or jpeg, default png' },
        },
        required: ['desktop', 'out', 'region'],
      },
      execute: async (p) => supervisor.call('capture.zoom', p, 30000),
    }),
  ];
}

export function apply(ctx, raw = {}) {
  const cfg = { ...defaultConfig, ...(raw ?? {}) };
  const rpc = new StdioRpc({
    command: cfg.sidecarPath,
    args: cfg.sidecarArgs,
    instanceKey: cfg.instanceKey,
    callTimeoutMs: cfg.callTimeoutMs,
    frameHost: cfg.frameHost,
    framePort: cfg.framePort,
    framePortMax: cfg.framePortMax,
  });
  const supervisor = {
    call: (method, params, timeoutMs) => rpc.call(method, params, timeoutMs),
  };

  // computerUse is optional: only touch it when the service is present.
  try {
    if (ctx.computerUse && typeof ctx.computerUse.register === 'function') {
      ctx.computerUse.register('vdesktop');
    }
  } catch (e) {
    ctx.logger?.warn?.('[dsh-vdesktop-go] computerUse slot skipped: ' + String(e));
  }

  if (!ctx.tools || typeof ctx.tools.register !== 'function') {
    throw new Error('ctx.tools.register unavailable');
  }
  for (const t of buildTools(supervisor)) ctx.tools.register(t);

  // Boot sweep: clear orphan dshv-* desktops left by a previous run.
  void rpc.call('desktop.sweep', {}).catch(() => {});

  ctx.on?.('dispose', async () => {
    await rpc.stop();
  });

  ctx.logger?.info?.(`[dsh-vdesktop-go] sidecar=${cfg.sidecarPath} instance=${cfg.instanceKey} frame=${cfg.frameHost}:${cfg.framePort}`);
}