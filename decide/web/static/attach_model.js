// Images a reply carries: which files count, and the names the server
// accepts (decide/attach.go: png, jpeg or webp, at most six a message).
export const ATTACH_TYPES = ['image/png', 'image/jpeg', 'image/webp'];
export const MAX_ATTACHMENTS = 6;
const EXT = { 'image/png': '.png', 'image/jpeg': '.jpg', 'image/webp': '.webp' };

export const pickImages = (files) => [...(files ?? [])].filter((f) => ATTACH_TYPES.includes(f.type));

// attachName turns a file name into one the server takes, unique among taken.
export function attachName(fileName, type, taken) {
  const dot = String(fileName ?? '').lastIndexOf('.');
  const hasExt = dot > 0 && /^\.[A-Za-z0-9]{1,5}$/.test(fileName.slice(dot));
  const ext = hasExt ? fileName.slice(dot) : (EXT[type] ?? '');
  const stem = (hasExt ? fileName.slice(0, dot) : String(fileName ?? ''))
    .replace(/[^A-Za-z0-9._-]+/g, '-').replace(/^[^A-Za-z0-9]+|-+$/g, '').replace(/-{2,}/g, '-')
    .slice(0, 100 - ext.length - 3) || 'image';
  let name = stem + ext;
  for (let i = 2; taken.includes(name); i++) name = `${stem}-${i}${ext}`;
  return name;
}

// attachmentRefs is what a reply sends: the uploaded images, in order.
export const attachmentRefs = (entries) => entries.filter((e) => e.state === 'ready')
  .map((e) => ({ name: e.name, sha256: e.att.sha256 }));
