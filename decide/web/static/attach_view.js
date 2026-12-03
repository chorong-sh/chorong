// The image tray of a reply box: paste (Cmd/Ctrl+V), drop, or, on a touch
// screen, the attach button add images; each uploads at once and shows a
// thumbnail with ×. A failed upload stays, marked, and is not sent. A
// reply sends refs() and clear()s the tray once sent.
import * as api from './api.js';
import { el, btn } from './dom.js';
import { icon, withIcon } from './icons.js';
import { ATTACH_TYPES, MAX_ATTACHMENTS, pickImages, attachName, attachmentRefs } from './attach_model.js';

export function createAttachTray({ toast = () => {}, onChange = () => {} } = {}) {
  let entries = [];
  const tray = el('div', { class: 'attach-tray', hidden: true, 'aria-label': 'Images to send' });
  const input = el('input', { type: 'file', accept: ATTACH_TYPES.join(','), multiple: true, hidden: true, 'aria-hidden': 'true', tabindex: '-1' });
  input.addEventListener('change', () => { add(input.files); input.value = ''; });
  // A desktop pastes or drops; only a touch screen gets the button.
  const button = globalThis.matchMedia?.('(pointer: coarse)').matches
    ? el('button', { type: 'button', class: 'attach-btn', 'aria-label': 'Attach image', title: 'Attach image' }, icon('image'))
    : null;
  button?.addEventListener('click', () => input.click?.());

  function draw() {
    tray.hidden = entries.length === 0;
    tray.replaceChildren(...entries.map((e) => el('figure', { class: 'attach-thumb' + (e.state === 'ready' ? '' : ' ' + e.state), title: e.error ? `${e.name}: ${e.error}` : e.name },
      el('img', { src: e.url, alt: e.name }),
      withIcon(btn('', () => remove(e), 'attach-x', { 'aria-label': `Remove ${e.name}` }), 'x'))));
    onChange();
  }
  function remove(e) {
    entries = entries.filter((x) => x !== e);
    URL.revokeObjectURL?.(e.url);
    draw();
  }
  async function upload(e) {
    try {
      e.att = await api.uploadAttachment(e.name, e.file);
      e.state = 'ready';
    } catch (err) {
      e.state = 'error';
      e.error = err?.data?.error ?? 'upload failed';
      toast(`Could not attach ${e.name}: ${e.error}`);
    }
    if (entries.includes(e)) draw();
  }
  function add(files) {
    const all = [...(files ?? [])];
    const imgs = pickImages(all);
    if (imgs.length < all.length) toast('Only png, jpeg and webp images can be attached.');
    const room = MAX_ATTACHMENTS - entries.length;
    if (imgs.length > room) toast(`At most ${MAX_ATTACHMENTS} images a message.`);
    const added = imgs.slice(0, Math.max(room, 0)).map((file) => {
      const e = { name: attachName(file.name, file.type, entries.map((x) => x.name)), file, url: URL.createObjectURL(file), state: 'uploading' };
      entries.push(e);
      return e;
    });
    draw();
    return Promise.all(added.map(upload));
  }
  // listen takes pasted images in ta and dropped ones on zone. Pasted text
  // still pastes; only a paste of images alone is taken over.
  function listen(ta, zone) {
    ta.addEventListener('paste', (ev) => {
      const files = pickImages(ev.clipboardData?.files);
      if (!files.length) return;
      if (!ev.clipboardData.getData?.('text/plain')) ev.preventDefault();
      return add(files);
    });
    zone.addEventListener('dragover', (ev) => {
      if ([...(ev.dataTransfer?.types ?? [])].includes('Files')) ev.preventDefault();
    });
    zone.addEventListener('drop', (ev) => {
      if (!ev.dataTransfer?.files?.length) return;
      ev.preventDefault();
      return add(ev.dataTransfer.files);
    });
  }
  function clear() {
    for (const e of entries) URL.revokeObjectURL?.(e.url);
    entries = [];
    draw();
  }
  return {
    tray, button, input, listen, add, clear,
    refs: () => attachmentRefs(entries),
    count: () => entries.length,
    busy: () => entries.some((e) => e.state === 'uploading'),
  };
}
