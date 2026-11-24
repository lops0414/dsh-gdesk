// Contract test for the "映幕" page registration (no browser needed).
//
//   node scripts/client-view-test.mjs
//
// Loads the real plugin/client.js with a stub module loader + stub React and
// asserts the client half registers exactly one `conversation.view` entry
// (id vdesk-screen, order 100 => right of Trajectory's 10) and no longer
// registers the old composer button (`conversation.input.left`).

let captured = null;
globalThis.window = {
  __ModuleLoader__: {
    load(def) {
      captured = def;
    },
  },
};

const steps = [];
const record = (name, ok, detail) => {
  steps.push({ name, ok, detail });
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name} ${detail ?? ''}`);
};

await import('../plugin/client.js');

if (!captured || typeof captured.factory !== 'function') {
  console.error('FAIL loader: client.js did not call window.__ModuleLoader__.load');
  process.exit(1);
}

const reactStub = {
  createElement: () => ({}),
  useState: (v) => [v, () => {}],
  useEffect: () => {},
  useRef: () => ({ current: null }),
};

const registrations = [];
const injected = [];
const ctx = {
  effect(fn) {
    fn();
  },
  locale: {
    register() {},
    bind() {
      return (key) => (key === 'view.title' ? '映幕' : key);
    },
  },
  slots: {
    inject(slot, register) {
      injected.push(slot);
      register();
    },
    register(options, component) {
      registrations.push({ options, component });
      return { dispose() {} };
    },
  },
};

const mod = captured.factory((name) => (name === 'react' ? reactStub : {}));
mod.apply(ctx);

const views = registrations.filter((r) => r.options.name === 'conversation.view');
const composer = registrations.filter((r) => r.options.name === 'conversation.input.left');
const overlay = registrations.filter((r) => r.options.name === 'shell.overlay');

record('register.view', views.length === 1, `commands=${views.map((v) => v.options.id).join(',') || 'none'}`);
record('register.view-order', views[0]?.options.order === 100,
  `order=${views[0]?.options.order}（trajectory=10，chat=0）`);
record('register.view-id', views[0]?.options.id === 'vdesk-screen', `id=${views[0]?.options.id}`);
record('register.view-label', typeof views[0]?.options.label === 'function' && views[0].options.label() === '映幕',
  `label=${views[0]?.options.label?.()}`);
record('register.view-component', typeof views[0]?.component === 'function', `type=${typeof views[0]?.component}`);
record('remove.composer-button', composer.length === 0, `conversation.input.left 注册数=${composer.length}`);
record('remove.dialog-overlay', overlay.length === 0, `shell.overlay 注册数=${overlay.length}`);
record('inject.slots', injected.includes('conversation.view') && !injected.includes('conversation.input.left'),
  injected.join(','));

const passes = steps.filter((s) => s.ok).length;
console.log(`\n${passes}/${steps.length} checks passed`);
process.exitCode = passes === steps.length ? 0 : 1;
