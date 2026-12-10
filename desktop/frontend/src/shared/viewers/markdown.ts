// A small Markdown renderer for notes in a project (README, mix notes…):
// headings, paragraphs, lists (and checklists), quotes, code, tables, rules,
// emphasis and links. Everything in the file is escaped first and only these
// tags are made, so HTML in a file shows as text and never runs; links are
// http(s) and mailto only, opened by the app (data-href), never in the page.
// Pictures and videos of the project itself (a relative path, from the
// note's folder) are shown in it, read through the viewer's source (MdFiles.url); the
// web's are left as they are, never loaded.

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

/** Where the note is, to show the project's pictures and videos in it. */
export type MdFiles = {
  dir: string; // the note's folder, relative to the project ("" at its top)
  url: (path: string) => string; // a project file's address for the page ("": filled in later, by data-path)
};

const IMAGE = /\.(png|jpe?g|gif|webp|avif|bmp|svg)$/i;
const VIDEO = /\.(mp4|webm|mov|m4v)$/i;

/** The project path a note's relative link names (null: none, the web's, or outside the project). */
export function localPath(dir: string, ref: string): string | null {
  if (/^[a-z][a-z0-9+.-]*:/i.test(ref) || ref.startsWith("//") || ref.startsWith("#")) return null;
  let r = ref.split(/[?#]/)[0];
  try { r = decodeURIComponent(r); } catch { /* as written */ }
  const parts = r.startsWith("/") ? [] : dir.split("/").filter(Boolean);
  for (const p of r.split("/")) {
    if (!p || p === ".") continue;
    if (p === "..") { if (!parts.length) return null; parts.pop(); } else parts.push(p);
  }
  return parts.length ? parts.join("/") : null;
}

// A picture or video of the project, shown (null: not one, or not the project's).
function media(ref: string, alt: string, files?: MdFiles): string | null {
  const path = files ? localPath(files.dir, ref.replace(/&amp;/g, "&")) : null;
  if (!path || !files) return null;
  // (no address yet: data-path says which, for the page to fill in)
  const url = files.url(path), src = url ? ` src="${esc(url)}"` : "";
  if (IMAGE.test(path)) return `<img${src} alt="${alt}" title="${esc(path)}" data-path="${esc(path)}" loading="lazy">`;
  if (VIDEO.test(path)) return `<video${src} controls preload="metadata" title="${esc(path)}" data-path="${esc(path)}"></video>`;
  return null;
}

// Inline: code first (its insides left as they are), then pictures, links,
// then emphasis (never inside what was made before it).
function inline(text: string, files?: MdFiles): string {
  const codes: string[] = [];
  const keep = (html: string) => `\u0000${codes.push(html) - 1}\u0000`;
  let s = esc(text).replace(/`([^`]+)`/g, (_, c: string) => keep(`<code>${c}</code>`));
  s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)(?:\s+&quot;[^)]*&quot;)?\)/g, (m, alt: string, url: string) => {
    const shown = media(url, alt, files);
    return shown ? keep(`<span class="media">${shown}</span>`) : m;
  });
  s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (m, label: string, url: string) => {
    const u = url.replace(/&amp;/g, "&");
    if (/^(https?:\/\/|mailto:)/i.test(u)) return keep(`<a href="#" data-href="${esc(u)}" title="${esc(u)}">${label}</a>`);
    // a link to a video or picture of the project: shown under its words
    const shown = media(url, label, files);
    return shown ? keep(`${label}<span class="media">${shown}</span>`) : m;
  });
  s = s.replace(/(\*\*|__)(?=\S)(.+?\S)\1/g, "<strong>$2</strong>")
    .replace(/(^|[^\w*])\*(?=\S)(.+?\S)\*(?!\*)/g, "$1<em>$2</em>")
    .replace(/(^|[^\w_])_(?=\S)(.+?\S)_(?!\w)/g, "$1<em>$2</em>")
    .replace(/~~(?=\S)(.+?\S)~~/g, "<del>$1</del>");
  return s.replace(/\u0000(\d+)\u0000/g, (_, i: string) => codes[+i]);
}

const cells = (row: string) => row.trim().replace(/^\||\|$/g, "").split("|").map((c) => c.trim());

/** The HTML for a Markdown text (safe to insert: see above). */
export function renderMarkdown(src: string, files?: MdFiles): string {
  return markdownBlocks(src, files).map((b) => b.html).join("\n");
}

/** A block of a note (a heading, a paragraph, a list, a table…): its
 * source, which tells it from others, and its HTML. */
export type MdBlock = { key: string; html: string };

/** A note's blocks, in order. */
export function markdownBlocks(src: string, files?: MdFiles): MdBlock[] {
  const lines = src.replace(/\r\n?/g, "\n").split("\n");
  const blocks: MdBlock[] = [];
  let i = 0, from = 0;
  // (each block's HTML with the lines it came from)
  const out = { push: (html: string) => blocks.push({ key: lines.slice(from, i).join("\n").trim(), html }) };
  const isBlockStart = (l: string) => /^(#{1,6}\s|>|```|\s*([-*+]|\d+[.)])\s|\s*(-{3,}|\*{3,}|_{3,})\s*$)/.test(l);
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }
    from = i;
    // fenced code
    const fence = /^```/.exec(line);
    if (fence) {
      const body: string[] = [];
      for (i++; i < lines.length && !/^```/.test(lines[i]); i++) body.push(lines[i]);
      i++;
      out.push(`<pre><code>${esc(body.join("\n"))}</code></pre>`);
      continue;
    }
    const h = /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line);
    if (h) { i++; out.push(`<h${h[1].length}>${inline(h[2], files)}</h${h[1].length}>`); continue; }
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) { i++; out.push("<hr>"); continue; }
    if (/^>/.test(line)) {
      const body: string[] = [];
      for (; i < lines.length && /^>/.test(lines[i]); i++) body.push(lines[i].replace(/^>\s?/, ""));
      out.push(`<blockquote>${renderMarkdown(body.join("\n"), files)}</blockquote>`);
      continue;
    }
    // a table: a header row, a |---| row, then rows
    if (line.includes("|") && i + 1 < lines.length && /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/.test(lines[i + 1])) {
      const head = cells(line);
      const rows: string[][] = [];
      for (i += 2; i < lines.length && lines[i].includes("|") && lines[i].trim(); i++) rows.push(cells(lines[i]));
      out.push(`<table><thead><tr>${head.map((c) => `<th>${inline(c, files)}</th>`).join("")}</tr></thead><tbody>` +
        rows.map((r) => `<tr>${head.map((_, k) => `<td>${inline(r[k] ?? "", files)}</td>`).join("")}</tr>`).join("") + "</tbody></table>");
      continue;
    }
    const li = /^\s*([-*+]|\d+[.)])\s+(.*)$/.exec(line);
    if (li) {
      const ordered = /\d/.test(li[1]);
      const items: string[] = [];
      for (; i < lines.length; i++) {
        const m = /^\s*([-*+]|\d+[.)])\s+(.*)$/.exec(lines[i]);
        if (m && /\d/.test(m[1]) === ordered) items.push(m[2]);
        else if (m || !lines[i].trim() || isBlockStart(lines[i])) break;
        else items[items.length - 1] += " " + lines[i].trim(); // (a line wrapped)
      }
      const item = (t: string) => {
        const task = /^\[([ xX])\]\s+(.*)$/.exec(t);
        return task ? `<li class="task"><input type="checkbox" disabled${task[1] === " " ? "" : " checked"}> ${inline(task[2], files)}</li>` : `<li>${inline(t, files)}</li>`;
      };
      out.push(`<${ordered ? "ol" : "ul"}>${items.map(item).join("")}</${ordered ? "ol" : "ul"}>`);
      continue;
    }
    // a paragraph: lines until a blank or another block
    const para: string[] = [];
    for (; i < lines.length && lines[i].trim() && (para.length === 0 || !isBlockStart(lines[i])); i++) para.push(lines[i].trim());
    out.push(`<p>${inline(para.join(" "), files)}</p>`);
  }
  return blocks;
}

/** Labels of what changed, in the page's language. */
export type MdChangeLabels = { before: string; removed: string };

/** The HTML of a note as it is now, what changed since before marked
 * block by block: added, changed (what it was, folded under it), removed
 * (folded where it was). Safe to insert, as renderMarkdown. */
export function renderMarkdownChanges(now: string, before: string, labels: MdChangeLabels, files?: MdFiles): string {
  const a = markdownBlocks(before, files), b = markdownBlocks(now, files);
  const pairs = sameBlocks(a.map((x) => x.key), b.map((x) => x.key));
  const out: string[] = [];
  let i = 0, j = 0;
  const gap = (ui: number, uj: number) => {
    const gone = a.slice(i, ui), came = b.slice(j, uj);
    const was = gone.map((x) => x.html).join("\n");
    if (came.length && gone.length) {
      out.push(`<div class="md-chg md-changed">${came.map((x) => x.html).join("\n")}` +
        `<details class="md-was"><summary>${esc(labels.before)}</summary>${was}</details></div>`);
    } else if (came.length) {
      out.push(`<div class="md-chg md-added">${came.map((x) => x.html).join("\n")}</div>`);
    } else if (gone.length) {
      out.push(`<details class="md-chg md-removed"><summary>${esc(labels.removed)} · ${esc(gist(gone[0].key))}</summary>${was}</details>`);
    }
    i = ui;
    j = uj;
  };
  for (const [pi, pj] of pairs) {
    gap(pi, pj);
    out.push(b[pj].html);
    i = pi + 1;
    j = pj + 1;
  }
  gap(a.length, b.length);
  return out.join("\n");
}

// A block's first words, for its folded line.
const gist = (key: string) => {
  const t = key.replace(/^[#>\s*+\-|`]+|\d+[.)]\s+/g, "").replace(/\s+/g, " ").trim();
  return t.length > 60 ? t.slice(0, 60) + "…" : t;
};

/** The blocks two notes share, in order (a longest common run): pairs of
 * their indexes. */
export function sameBlocks(a: string[], b: string[]): [number, number][] {
  // (the same start and end left out first: most changes are a few blocks)
  let s = 0;
  while (s < a.length && s < b.length && a[s] === b[s]) s++;
  let e = 0;
  while (e < a.length - s && e < b.length - s && a[a.length - 1 - e] === b[b.length - 1 - e]) e++;
  const n = a.length - s - e, m = b.length - s - e;
  const len: number[][] = Array.from({ length: n + 1 }, () => new Array<number>(m + 1).fill(0));
  for (let x = n - 1; x >= 0; x--)
    for (let y = m - 1; y >= 0; y--)
      len[x][y] = a[s + x] === b[s + y] ? len[x + 1][y + 1] + 1 : Math.max(len[x + 1][y], len[x][y + 1]);
  const out: [number, number][] = [];
  for (let k = 0; k < s; k++) out.push([k, k]);
  for (let x = 0, y = 0; x < n && y < m;) {
    if (a[s + x] === b[s + y]) { out.push([s + x, s + y]); x++; y++; } else if (len[x + 1][y] >= len[x][y + 1]) x++; else y++;
  }
  for (let k = e; k > 0; k--) out.push([a.length - k, b.length - k]);
  return out;
}
