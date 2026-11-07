/**
 * dsh-vdesktop-go — Client half.
 *
 * This file is UI only: it renders the frame canvas, maps pointer positions to
 * frame coordinates and sends them to the Go frame data plane. It contains no
 * desktop logic and never touches Win32.
 */
(function () {
  'use strict';

  const PORTS = Array.from({ length: 10 }, (_, i) => 8790 + i);
  const POLL_MS = 200;
  const START_MENU_X = 48;
  const START_MENU_Y = 1030;

  async function probeFrameServer() {
    for (const port of PORTS) {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), 1500);
      try {
        const r = await fetch(`${location.protocol}//${location.hostname}:${port}/vdesk/desktops`, {
          cache: 'no-store',
          signal: ctrl.signal,
        });
        if (!r.ok) continue;
        const j = await r.json();
        return { port, desktops: Array.isArray(j.desktops) ? j.desktops : [] };
      } catch {
        /* try next port */
      } finally {
        clearTimeout(timer);
      }
    }
    return null;
  }

  class VDesktopPanel {
    constructor(root, opts) {
      this.root = root;
      this.desktop = opts.desktop;
      this.frameUrl = opts.frameUrl;
      this.inputUrl = opts.inputUrl;
      this.scaleMode = opts.scaleMode || 'contain';
      this.running = false;
      this.bitmap = null;
      this.frameW = 0;
      this.frameH = 0;
      this.srcW = 0;
      this.srcH = 0;
      this.cursorX = -1;
      this.cursorY = -1;
      this.cursorVisible = false;
      this.lastOkTs = 0;
      this._busy = false;
      this._build();
    }

    _el(tag, css, text) {
      const el = document.createElement(tag);
      if (css) el.style.cssText = css;
      if (text != null) el.textContent = text;
      return el;
    }

    _build() {
      this.root.innerHTML = '';
      this.root.style.cssText = 'position:relative;display:flex;flex-direction:column;width:100%;height:100%;background:#111;overflow:hidden';

      const header = this._el('div', 'display:flex;gap:6px;align-items:center;padding:4px 6px;background:#1b1b1b;border-bottom:1px solid #333;color:#ddd;font:12px system-ui;flex:0 0 auto');
      this.select = this._el('select', 'background:#222;color:#ddd;border:1px solid #444;border-radius:3px;padding:2px 4px');
      this.select.onchange = () => {
        this.desktop = this.select.value;
        this.status('桌面 ' + this.desktop);
      };
      this.refreshBtn = this._el('button', 'background:#333;color:#eee;border:1px solid #444;border-radius:3px;padding:2px 8px;cursor:pointer', '⟳');
      this.refreshBtn.title = '刷新桌面列表';
      this.refreshBtn.onclick = () => this.refreshDesktops();
      this.spacer = this._el('span', 'flex:1');
      this.closeBtn = this._el('button', 'background:#333;color:#eee;border:1px solid #444;border-radius:3px;padding:2px 8px;cursor:pointer', '关闭桌面');
      this.closeBtn.onclick = () => this.closeDesktop();
      header.append(this.select, this.refreshBtn, this.spacer, this.closeBtn);

      const stage = this._el('div', 'position:relative;flex:1 1 auto;min-height:0;overflow:hidden');
      this.canvas = this._el('canvas', 'position:absolute;inset:0;width:100%;height:100%;display:block;cursor:crosshair');
      this.canvas.addEventListener('click', (ev) => this._onClick(ev));
      stage.appendChild(this.canvas);
      this.stage = stage;

      this.startMenu = this._el('div', 'position:absolute;left:8px;bottom:8px;width:260px;max-height:70%;overflow:auto;background:#1c1c1c;border:1px solid #444;border-radius:4px;box-shadow:0 6px 20px rgba(0,0,0,.6);display:none;z-index:5;padding:4px');
      stage.appendChild(this.startMenu);

      this.statusBar = this._el('div', 'display:flex;gap:10px;align-items:center;padding:2px 8px;background:#161616;border-top:1px solid #2a2a2a;color:#888;font:11px system-ui;flex:0 0 auto');
      this.frameStatus = this._el('span', '', '帧 —');
      this.inputStatus = this._el('span', '', '');
      this.lagDot = this._el('span', 'width:8px;height:8px;border-radius:50%;background:#666;display:inline-block');
      this.statusBar.append(this.frameStatus, this.inputStatus, this.spacer.cloneNode(false), this.lagDot);

      const bar = this._el('div', 'display:flex;gap:6px;align-items:center;padding:6px 8px;background:#1a1a1a;border-top:1px solid #2a2a2a;flex:0 0 auto');
      this.input = this._el('input', 'flex:1 1 auto;min-width:0;background:#0f0f0f;color:#e0e0e0;border:1px solid #333;border-radius:3px;padding:4px 8px;font:13px system-ui;outline:none');
      this.input.type = 'text';
      this.input.placeholder = '输入到虚拟桌面（Enter 发送）';
      this.input.addEventListener('keydown', (e) => {
        e.stopPropagation();
        if (e.key === 'Enter') {
          e.preventDefault();
          this.sendInput();
        }
      });
      this.input.addEventListener('pointerdown', (e) => e.stopPropagation());
      this.appendBox = this._el('input', 'margin:0;cursor:pointer');
      this.appendBox.type = 'checkbox';
      this.appendBox.checked = true;
      const appendLabel = this._el('label', 'display:flex;align-items:center;gap:4px;color:#b0b0b0;font:12px system-ui;cursor:pointer');
      appendLabel.append(this.appendBox, this._el('span', '', '追加'));
      this.sendBtn = this._el('button', 'background:#2a4d7a;color:#fff;border:none;border-radius:3px;padding:4px 12px;cursor:pointer;font:13px system-ui', '发送');
      this.sendBtn.onclick = () => this.sendInput();
      bar.append(this.input, appendLabel, this.sendBtn);

      this.root.append(header, stage, this.statusBar, bar);
      this.ctx = this.canvas.getContext('2d');
      this._ro = new ResizeObserver(() => this._redraw());
      this._ro.observe(stage);
      this._lagTimer = setInterval(() => {
        const fresh = this.lastOkTs && Date.now() - this.lastOkTs < 5000;
        this.lagDot.style.background = fresh ? '#4caf50' : '#666';
        this.lagDot.title = fresh ? '画面实时' : '画面可能滞后（DWM 冻结限制）';
      }, 1000);
    }

    status(msg) {
      this.frameStatus.textContent = msg;
    }

    async refreshDesktops() {
      try {
        const base = this.frameUrl.replace('/vdesk/frame', '');
        const r = await fetch(base + '/vdesk/desktops', { cache: 'no-store' });
        const j = await r.json();
        const list = Array.isArray(j.desktops) ? j.desktops : [];
        this.select.innerHTML = '';
        for (const d of list) {
          const opt = document.createElement('option');
          opt.value = d;
          opt.textContent = d;
          this.select.appendChild(opt);
        }
        if (list.length && !list.includes(this.desktop)) this.desktop = list[0];
        this.select.value = this.desktop;
        this.status(list.length ? '桌面 ' + this.desktop : '（无虚拟桌面）');
      } catch (e) {
        this.status('桌面列表错误 ' + String(e).slice(0, 40));
      }
    }

    start() {
      if (this.running) return;
      this.running = true;
      void this.refreshDesktops();
      void this._loop();
    }

    stop() {
      this.running = false;
    }

    destroy() {
      this.stop();
      if (this._ro) this._ro.disconnect();
      if (this._lagTimer) clearInterval(this._lagTimer);
      if (this.bitmap && this.bitmap.close) this.bitmap.close();
      this.bitmap = null;
      this.root.innerHTML = '';
    }

    async _loop() {
      while (this.running) {
        const t0 = performance.now();
        await this._fetchOne();
        const dt = performance.now() - t0;
        await new Promise((r) => setTimeout(r, Math.max(0, POLL_MS - dt)));
      }
    }

    async _fetchOne() {
      if (this._busy) return;
      this._busy = true;
      try {
        const url = `${this.frameUrl}?desktop=${encodeURIComponent(this.desktop)}&channel=desktop&t=${Date.now()}`;
        const resp = await fetch(url, { cache: 'no-store' });
        if (resp.status === 204) {
          this.status('204 视觉不可用');
          this._markUnavailable();
          return;
        }
        if (!resp.ok) {
          this.status(`帧错误 HTTP ${resp.status}`);
          this._markUnavailable();
          return;
        }
        this.frameW = parseInt(resp.headers.get('X-Frame-Width') || '0', 10);
        this.frameH = parseInt(resp.headers.get('X-Frame-Height') || '0', 10);
        this.srcW = parseInt(resp.headers.get('X-Source-Width') || String(this.frameW), 10);
        this.srcH = parseInt(resp.headers.get('X-Source-Height') || String(this.frameH), 10);
        const cx = resp.headers.get('X-Cursor-X');
        const cy = resp.headers.get('X-Cursor-Y');
        if (cx !== null && cy !== null) {
          this.cursorX = parseInt(cx, 10);
          this.cursorY = parseInt(cy, 10);
          this.cursorVisible = resp.headers.get('X-Cursor-Visible') === '1';
        } else {
          this.cursorVisible = false;
        }
        const blob = await resp.blob();
        const bmp = await this._decode(blob);
        if (this.bitmap && this.bitmap.close) this.bitmap.close();
        this.bitmap = bmp;
        this.lastOkTs = Date.now();
        this.status(`帧 OK ${this.frameW}x${this.frameH}`);
        this._draw();
      } catch (e) {
        this.status('帧错误（网络）' + String(e).slice(0, 30));
      } finally {
        this._busy = false;
      }
    }

    async _decode(blob) {
      if (typeof createImageBitmap === 'function') return createImageBitmap(blob);
      return new Promise((resolve, reject) => {
        const img = new Image();
        const url = URL.createObjectURL(blob);
        img.onload = () => {
          URL.revokeObjectURL(url);
          resolve(img);
        };
        img.onerror = (e) => {
          URL.revokeObjectURL(url);
          reject(e);
        };
        img.src = url;
      });
    }

    _syncCanvas() {
      const dpr = window.devicePixelRatio || 1;
      const cw = this.stage.clientWidth | 0;
      const ch = this.stage.clientHeight | 0;
      if (cw <= 0 || ch <= 0) return;
      const w = Math.max(1, Math.round(cw * dpr));
      const h = Math.max(1, Math.round(ch * dpr));
      if (this.canvas.width !== w) this.canvas.width = w;
      if (this.canvas.height !== h) this.canvas.height = h;
      this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    }

    _scaleOffset() {
      const dpr = window.devicePixelRatio || 1;
      const Wc = this.canvas.width / dpr;
      const Hc = this.canvas.height / dpr;
      const Wd = this.frameW || 1;
      const Hd = this.frameH || 1;
      if (this.scaleMode === 'cover') {
        const s = Math.max(Wc / Wd, Hc / Hd);
        return { scale: s, ox: (Wc - Wd * s) / 2, oy: (Hc - Hd * s) / 2 };
      }
      const s = Math.min(Wc / Wd, Hc / Hd);
      return { scale: s, ox: (Wc - Wd * s) / 2, oy: (Hc - Hd * s) / 2 };
    }

    _draw() {
      this._syncCanvas();
      const dpr = window.devicePixelRatio || 1;
      const Wc = this.canvas.width / dpr;
      const Hc = this.canvas.height / dpr;
      this.ctx.fillStyle = '#000';
      this.ctx.fillRect(0, 0, Wc, Hc);
      if (!this.bitmap) return;
      const { scale, ox, oy } = this._scaleOffset();
      this.ctx.imageSmoothingEnabled = true;
      this.ctx.drawImage(this.bitmap, ox, oy, this.frameW * scale, this.frameH * scale);
      this._cursor(scale, ox, oy);
    }

    _cursor(scale, ox, oy) {
      if (!this.cursorVisible || this.cursorX < 0 || this.cursorY < 0) return;
      if (!this.srcW || !this.srcH || !this.frameW || !this.frameH) return;
      const px = (this.cursorX * this.frameW / this.srcW) * scale + ox;
      const py = (this.cursorY * this.frameH / this.srcH) * scale + oy;
      const ctx = this.ctx;
      ctx.save();
      ctx.shadowColor = 'rgba(255,120,0,0.95)';
      ctx.shadowBlur = 14;
      ctx.beginPath();
      ctx.arc(px, py, 10, 0, Math.PI * 2);
      ctx.strokeStyle = 'rgba(255,180,40,0.95)';
      ctx.lineWidth = 3;
      ctx.stroke();
      ctx.shadowBlur = 0;
      ctx.strokeStyle = 'rgba(255,255,255,0.95)';
      ctx.lineWidth = 1.5;
      ctx.beginPath();
      ctx.moveTo(px - 14, py);
      ctx.lineTo(px + 14, py);
      ctx.moveTo(px, py - 14);
      ctx.lineTo(px, py + 14);
      ctx.stroke();
      ctx.fillStyle = 'rgba(255,80,20,0.95)';
      ctx.beginPath();
      ctx.arc(px, py, 4, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    }

    _markUnavailable() {
      this.bitmap = null;
      this._syncCanvas();
      const dpr = window.devicePixelRatio || 1;
      this.ctx.clearRect(0, 0, this.canvas.width / dpr, this.canvas.height / dpr);
      this.ctx.fillStyle = '#111';
      this.ctx.fillRect(0, 0, this.canvas.width / dpr, this.canvas.height / dpr);
      this.ctx.fillStyle = '#888';
      this.ctx.font = '14px system-ui';
      this.ctx.fillText('会话视觉不可用（DWM/桌面冻结）', 12, 24);
    }

    _redraw() {
      if (this.bitmap) this._draw();
    }

    _onClick(ev) {
      if (!this.frameW || !this.frameH) return;
      const rect = this.canvas.getBoundingClientRect();
      const { scale, ox, oy } = this._scaleOffset();
      let fx = (ev.clientX - rect.left - ox) / scale;
      let fy = (ev.clientY - rect.top - oy) / scale;
      fx = Math.max(0, Math.min(this.frameW - 1, fx));
      fy = Math.max(0, Math.min(this.frameH - 1, fy));
      this.cursorX = Math.round(fx * (this.srcW || this.frameW) / (this.frameW || 1));
      this.cursorY = Math.round(fy * (this.srcH || this.frameH) / (this.frameH || 1));
      this.cursorVisible = true;
      this._redraw();

      const sx = fx * (this.srcW || this.frameW) / (this.frameW || 1);
      const sy = fy * (this.srcH || this.frameH) / (this.frameH || 1);
      if (sx < START_MENU_X && sy >= START_MENU_Y) {
        this._toggleStartMenu();
        return;
      }
      if (this.startMenu.style.display === 'block') this.startMenu.style.display = 'none';

      const payload = {
        desktop: this.desktop,
        kind: 'click',
        x: Math.round(fx),
        y: Math.round(fy),
        frameWidth: this.frameW,
        frameHeight: this.frameH,
        srcWidth: this.srcW,
        srcHeight: this.srcH,
      };
      if (ev.button === 2) payload.button = 'right';
      fetch(this.inputUrl, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      }).catch(() => {});
    }

    async sendInput() {
      const text = this.input.value;
      if (!text) return;
      this.input.value = '';
      let payload = text;
      if (this.appendBox.checked) {
        try {
          const rr = await fetch(this.inputUrl, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ desktop: this.desktop, kind: 'read_text' }),
          });
          const rj = await rr.json().catch(() => ({}));
          if (rj && rj.ok && rj.source === 'child_edit' && rj.text) {
            payload = rj.text + '\r\n' + text;
          }
        } catch {
          payload = text;
        }
      }
      try {
        const r = await fetch(this.inputUrl, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ desktop: this.desktop, kind: 'type', text: payload }),
        });
        const j = await r.json().catch(() => ({}));
        if (!r.ok || !j.ok) {
          this.inputStatus.textContent = `输入失败 HTTP ${r.status}`;
        } else {
          this.inputStatus.textContent = `输入 OK (${text.length} 字符)`;
          setTimeout(() => {
            this.inputStatus.textContent = '';
          }, 3000);
        }
      } catch (e) {
        this.inputStatus.textContent = '输入错误 ' + String(e).slice(0, 30);
      }
    }

    _toggleStartMenu() {
      if (this.startMenu.style.display === 'block') {
        this.startMenu.style.display = 'none';
        return;
      }
      this.startMenu.style.display = 'block';
      void this._refreshProcessMenu();
    }

    _menuItem(label, onClick) {
      const b = this._el('div', 'padding:6px 10px;cursor:pointer;border-radius:3px;color:#ddd;font:12px system-ui');
      b.textContent = label;
      b.onmouseenter = () => (b.style.background = '#2f5f9f');
      b.onmouseleave = () => (b.style.background = '');
      b.onclick = (ev) => {
        ev.stopPropagation();
        onClick();
      };
      return b;
    }

    async _refreshProcessMenu() {
      this.startMenu.innerHTML = '';
      const head = (t) => this._el('div', 'padding:4px 10px;color:#888;font:10px system-ui;letter-spacing:.5px', t);
      this.startMenu.appendChild(head('运行中程序'));
      const list = this._el('div', 'padding:4px 10px;color:#aaa;font:11px system-ui', '（加载中…）');
      this.startMenu.appendChild(list);
      this.startMenu.appendChild(head('常用程序'));
      const launchers = [
        ['记事本', 'C:\\Windows\\System32\\notepad.exe'],
        ['资源管理器', 'C:\\Windows\\explorer.exe'],
        ['命令提示符', 'C:\\Windows\\System32\\cmd.exe'],
      ];
      for (const [label, exe] of launchers) {
        this.startMenu.appendChild(this._menuItem(label, () => this._launch(exe)));
      }
      this.startMenu.appendChild(head('操作'));
      this.startMenu.appendChild(this._menuItem('关闭此虚拟桌面', () => this.closeDesktop()));

      try {
        const url = this.frameUrl.replace('/vdesk/frame', '/vdesk/processes') + '?desktop=' + encodeURIComponent(this.desktop) + '&t=' + Date.now();
        const r = await fetch(url, { cache: 'no-store' });
        const j = await r.json();
        const procs = Array.isArray(j.processes) ? j.processes : [];
        list.innerHTML = '';
        if (!procs.length) {
          list.textContent = '（无）';
          return;
        }
        for (const p of procs) {
          const row = this._el('div', 'display:flex;justify-content:space-between;align-items:center;gap:8px;padding:6px 10px;cursor:pointer;border-radius:3px;color:#ddd;font:12px system-ui');
          const name = this._el('span', 'flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap');
          name.textContent = (p.title || p.class || '(无标题)') + (p.iconic ? ' [最小化]' : '');
          const x = this._el('span', 'padding:2px 6px;border-radius:3px;color:#ccc;font-weight:bold;cursor:pointer', '×');
          x.onclick = (ev) => {
            ev.stopPropagation();
            this._closeWindow(p.hwnd);
          };
          row.append(name, x);
          row.onmouseenter = () => (row.style.background = '#2f5f9f');
          row.onmouseleave = () => (row.style.background = '');
          row.onclick = () => this._activate(p.hwnd);
          list.appendChild(row);
        }
      } catch (e) {
        list.textContent = '（错误 ' + String(e).slice(0, 40) + '）';
      }
    }

    async _post(path, body) {
      const base = this.frameUrl.replace('/vdesk/frame', '');
      return fetch(base + path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ desktop: this.desktop, ...(body || {}) }),
      });
    }

    async _launch(exe) {
      try {
        await this._post('/vdesk/launch', { exe });
        this.startMenu.style.display = 'none';
      } catch {}
    }

    async _activate(hwnd) {
      try {
        await this._post('/vdesk/activate', { hwnd });
        this.startMenu.style.display = 'none';
      } catch {}
    }

    async _closeWindow(hwnd) {
      try {
        await this._post('/vdesk/close_window', { hwnd });
        setTimeout(() => this._refreshProcessMenu(), 400);
      } catch {}
    }

    async closeDesktop() {
      try {
        await this._post('/vdesk/close_desktop', {});
        this.startMenu.style.display = 'none';
        setTimeout(() => this.refreshDesktops(), 400);
      } catch {}
    }
  }

  function install(loader) {
    loader.load({
      id: 'dsh-vdesktop-go',
      factory(require) {
        const React = require('react');
        const h = React.createElement;
        const useState = React.useState;
        const useEffect = React.useEffect;
        const useRef = React.useRef;

        function Overlay(props) {
          const t = props && typeof props.t === 'function'
            ? props.t
            : (k) => ({ toggle: '虚拟桌面', noDesktop: '（无虚拟桌面，可先用 vdesk_desktop_create 创建）' }[k] || k);
          const [open, setOpen] = useState(false);
          const [info, setInfo] = useState(null);
          const [desktop, setDesktop] = useState('');
          const [reprobe, setReprobe] = useState(0);
          const panelRef = useRef(null);
          const stageRef = useRef(null);
          const rootRef = useRef(null);

          useEffect(() => {
            if (!open) return undefined;
            let cancel = false;
            const refresh = () => {
              probeFrameServer().then((r) => {
                if (cancel) return;
                setInfo(r);
                setDesktop((current) => {
                  if (!r || !r.desktops.length) return current;
                  if (!current || !r.desktops.includes(current)) return r.desktops[0];
                  return current;
                });
              });
            };
            refresh();
            // Desktops are created/closed by agent tools while the panel is
            // open; poll the list so a new desktop shows up without a manual
            // refresh.
            const timer = setInterval(refresh, 3000);
            return () => {
              cancel = true;
              clearInterval(timer);
            };
          }, [open, reprobe]);

          useEffect(() => {
            if (!open || !info || !desktop) return undefined;
            const el = stageRef.current;
            if (!el) return undefined;
            const base = `${location.protocol}//${location.hostname}:${info.port}`;
            const panel = new VDesktopPanel(el, {
              desktop,
              frameUrl: `${base}/vdesk/frame`,
              inputUrl: `${base}/vdesk/input`,
              scaleMode: 'contain',
            });
            panel.start();
            return () => panel.destroy();
          }, [open, info, desktop]);

          useEffect(() => {
            if (!open) return undefined;
            const handle = panelRef.current;
            if (!handle) return undefined;
            let dragging = false;
            let sx = 0;
            let sy = 0;
            let sw = 0;
            let sh = 0;
            const onDown = (e) => {
              dragging = true;
              sx = e.clientX;
              sy = e.clientY;
              sw = handle.offsetWidth;
              sh = handle.offsetHeight;
              try {
                handle.setPointerCapture(e.pointerId);
              } catch {}
              e.preventDefault();
              e.stopPropagation();
            };
            const onMove = (e) => {
              if (!dragging) return;
              const vw = window.innerWidth;
              const vh = window.innerHeight;
              const w = Math.max(240, Math.min(sw - (e.clientX - sx), vw - 32));
              const h = Math.max(160, Math.min(sh - (e.clientY - sy), vh - 88));
              handle.style.width = `${w}px`;
              handle.style.height = `${h}px`;
            };
            const onUp = (e) => {
              dragging = false;
              try {
                handle.releasePointerCapture(e.pointerId);
              } catch {}
            };
            const grip = handle.querySelector('[data-grip]');
            if (!grip) return undefined;
            grip.addEventListener('pointerdown', onDown);
            grip.addEventListener('pointermove', onMove);
            grip.addEventListener('pointerup', onUp);
            grip.addEventListener('pointercancel', onUp);
            return () => {
              grip.removeEventListener('pointerdown', onDown);
              grip.removeEventListener('pointermove', onMove);
              grip.removeEventListener('pointerup', onUp);
              grip.removeEventListener('pointercancel', onUp);
            };
          }, [open]);

          return h(
            'div',
            { style: { position: 'fixed', inset: 0, pointerEvents: 'none', zIndex: 2147483000 } },
            h(
              'button',
              {
                type: 'button',
                onClick: () => setOpen((o) => !o),
                style: {
                  position: 'fixed',
                  right: 24,
                  bottom: 24,
                  pointerEvents: 'auto',
                  padding: '8px 14px',
                  background: '#1b1b1b',
                  color: '#ddd',
                  border: '1px solid #444',
                  borderRadius: 6,
                  cursor: 'pointer',
                  font: '13px/1.4 system-ui',
                },
              },
              `🖥 ${t('toggle')}`,
            ),
            open &&
              h(
                'div',
                {
                  ref: panelRef,
                  style: {
                    position: 'fixed',
                    right: 24,
                    bottom: 64,
                    width: 720,
                    height: 480,
                    overflow: 'hidden',
                    border: '1px solid #444',
                    background: '#111',
                    pointerEvents: 'auto',
                    display: 'flex',
                    flexDirection: 'column',
                  },
                },
                h(
                  'div',
                  {
                    style: {
                      display: 'flex',
                      gap: 8,
                      alignItems: 'center',
                      padding: '4px 6px',
                      background: '#1b1b1b',
                      borderBottom: '1px solid #333',
                      color: '#ddd',
                      font: '12px system-ui',
                    },
                  },
                  info && info.desktops.length
                    ? h(
                        'select',
                        {
                          value: desktop,
                          onChange: (e) => setDesktop(e.target.value),
                          style: { background: '#222', color: '#ddd', border: '1px solid #444', borderRadius: 3, padding: '2px 4px' },
                        },
                        info.desktops.map((d) => h('option', { key: d, value: d }, d)),
                      )
                    : h('span', { style: { color: '#888' } }, t('noDesktop')),
                  h(
                    'button',
                    {
                      type: 'button',
                      onClick: () => setReprobe((n) => n + 1),
                      style: { background: '#333', color: '#eee', border: '1px solid #444', borderRadius: 3, padding: '2px 8px', cursor: 'pointer' },
                    },
                    '⟳',
                  ),
                  h('span', { style: { flex: 1 } }),
                  h(
                    'button',
                    {
                      type: 'button',
                      onClick: () => setOpen(false),
                      style: { background: '#333', color: '#eee', border: '1px solid #444', borderRadius: 3, padding: '2px 8px', cursor: 'pointer' },
                    },
                    '✕',
                  ),
                ),
                h('div', {
                  ref: rootRef,
                  style: { flex: 1, minHeight: 0, minWidth: 0, position: 'relative', display: 'flex' },
                }, h('div', {
                  ref: stageRef,
                  style: { flex: 1, minHeight: 0, minWidth: 0, position: 'relative' },
                })),
                h('div', {
                  'data-grip': '1',
                  style: {
                    position: 'absolute',
                    top: 0,
                    left: 0,
                    width: 18,
                    height: 18,
                    cursor: 'nwse-resize',
                    pointerEvents: 'auto',
                    zIndex: 2147483647,
                    background: 'linear-gradient(315deg, transparent 50%, #666 50%)',
                  },
                }),
              ),
          );
        }

        return {
          inject: ['slots', 'locale'],
          apply(ctx) {
            ctx.effect(() =>
              ctx.locale.register('vdesktop-go', {
                zh: { toggle: '虚拟桌面', noDesktop: '（无虚拟桌面，可先用 vdesk_desktop_create 创建）' },
                en: { toggle: 'Virtual Desktop', noDesktop: '(no virtual desktop; create one via vdesk_desktop_create)' },
              }),
            );
            ctx.slots.inject('shell.overlay', () =>
              ctx.slots.register({ name: 'shell.overlay', id: 'dsh-vdesktop-go', locale: 'vdesktop-go' }, Overlay),
            );
          },
        };
      },
    });
  }

  if (typeof window !== 'undefined' && window.__ModuleLoader__) {
    install(window.__ModuleLoader__);
  }
})();