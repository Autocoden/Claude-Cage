import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

async function loadCursor({ touch = false, cursorURIs = true } = {}) {
  const source = (await readFile(new URL('../vendor/novnc/core/util/cursor.js', import.meta.url), 'utf8'))
    .replace(/^import .*;$/m, `const supportsCursorURIs = ${cursorURIs}, isTouchDevice = ${touch};`)
    .replace('export default class Cursor', 'globalThis.Cursor = class Cursor');
  const canvas = { style: {}, width: 0, height: 0,
    getContext: () => ({ clearRect() {}, putImageData() {} }),
    toDataURL: () => 'data:image/png;base64,test' };
  const target = new EventTarget();
  target.style = {};
  let attachedCanvas;
  const context = vm.createContext({
    document: {
      createElement: () => canvas,
      contains: element => element === attachedCanvas,
      elementFromPoint: () => target,
      body: {
        appendChild: element => { attachedCanvas = element; },
        removeChild: () => { attachedCanvas = undefined; },
      },
    },
    ImageData: class {}, Uint8ClampedArray,
    window: {},
  });
  vm.runInContext(source, context);
  return { Cursor: context.Cursor, canvas, target };
}

test('empty cursor uses opt-in fallback and real cursor shapes still win', async () => {
  for (const fallback of ['default', 'none']) {
    const { Cursor, target } = await loadCursor();
    const cursor = new Cursor(fallback);
    cursor.attach(target);
    assert.equal(target.style.cursor, fallback);
    cursor.change(new Uint8Array([0, 0, 0, 255]), 0, 0, 1, 1);
    assert.match(target.style.cursor, /^url\(/);
    cursor.change(new Uint8Array(), 0, 0, 0, 0);
    assert.equal(target.style.cursor, fallback);
  }
});

test('a touchscreen workbench uses the native mouse and keeps emulated touch cursors', async () => {
  const { Cursor, canvas, target } = await loadCursor({ touch: true });
  const cursor = new Cursor('none', { preferNativeMouse: true });
  const pixel = Uint8Array.of(0, 0, 0, 255);
  cursor.attach(target);
  cursor.change(pixel, 0, 0, 1, 1);
  assert.match(target.style.cursor, /^url\(/);
  target.dispatchEvent(new Event('mousemove'));
  assert.equal(canvas.style.visibility, 'hidden');
  assert.equal(canvas.style.left, undefined);

  cursor.move(10, 20);
  assert.equal(target.style.cursor, 'none');
  assert.equal(canvas.style.visibility, '');
  assert.equal(canvas.style.left, '10px');

  target.dispatchEvent(Object.assign(new Event('pointermove'), { pointerType: 'touch' }));
  assert.equal(canvas.style.visibility, '');
  target.dispatchEvent(Object.assign(new Event('pointermove'), { pointerType: 'mouse' }));
  assert.match(target.style.cursor, /^url\(/);
  assert.equal(canvas.style.visibility, 'hidden');

  cursor.move(15, 25);
  cursor.detach();
  cursor.attach(target);
  cursor.change(pixel, 0, 0, 1, 1);
  assert.match(target.style.cursor, /^url\(/);
  assert.equal(canvas.style.visibility, 'hidden');
});

test('clients without CSS cursor support still draw the overlay', async () => {
  const { Cursor, canvas, target } = await loadCursor({ cursorURIs: false });
  const cursor = new Cursor('none', { preferNativeMouse: true });
  cursor.attach(target);
  cursor.change(Uint8Array.of(0, 0, 0, 255), 0, 0, 1, 1);
  cursor.move(10, 20);
  target.dispatchEvent(Object.assign(new Event('pointermove'), { pointerType: 'mouse' }));
  assert.equal(target.style.cursor, 'none');
  assert.equal(canvas.style.visibility, '');
});
