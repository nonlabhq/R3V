<script lang="ts">
  import { t } from "../i18n";
  import TextViewer from "./TextViewer.svelte";
  import { renderMarkdown, renderMarkdownChanges } from "./markdown";
  import { mdLook, setMdRead, setMdText } from "./settings.svelte";
  import { dirOf, type OpenedFile, type ViewerProps } from "./source";
  import { textOf } from "./text";

  // Markdown notes (README, mix notes, a devlog…): as they read, the
  // project's pictures and videos they name shown in them (as in the same
  // version); or as text. Their changes: line by line, as text, or read,
  // what changed marked block by block (added, changed, removed).
  let props: ViewerProps = $props();
  let side = $derived(props.a ?? props.b);
  let html = $state("");
  let error = $state("");
  let article = $state<HTMLElement>();
  // (changes read: as it is now, against before; a note just made or gone, as it is)
  let reading = $derived(props.compare && mdLook.read);
  $effect(() => {
    const s = side, src = props.source, before = props.compare ? props.b : null, marked = reading && !!props.a && !!before;
    if ((props.compare && !reading) || (!props.compare && mdLook.text) || !s) return;
    error = "";
    const read = (x: typeof s) => (src.text ? src.text(x.path, x.version) : textOf(src, x.path, x.version));
    Promise.all([read(s), marked ? read(before!) : null]).then(([c, was]) => {
      if (side !== s) return;
      if (!c?.text) { html = ""; error = c?.tooBig ? t("Too big to show here.") : t("Not a text file."); return; }
      const files = { dir: dirOf(s.path).replace(/\/$/, ""), url: (path: string) => src.urlOf?.(path, s.version) ?? "" };
      html = marked && was?.text
        ? renderMarkdownChanges(c.lines.join("\n"), was.lines.join("\n"), { before: t("Before"), removed: t("Removed") }, files)
        : renderMarkdown(c.lines.join("\n"), files);
    })
      .catch((e) => { if (side === s) error = String(e?.message ?? e); });
  });
  // A source with no URLs at once (the web's): the note's pictures and
  // videos opened once it is shown, closed with it.
  $effect(() => {
    const el = article, src = props.source, s = side;
    void html;
    if (!el || !s || src.urlOf) return;
    let gone = false;
    const got: OpenedFile[] = [];
    for (const m of el.querySelectorAll<HTMLImageElement | HTMLVideoElement>("[data-path]:not([src])")) {
      src.open(m.dataset.path!, s.version).then((f) => {
        if (gone) { f.close(); return; }
        got.push(f);
        m.src = f.url;
      }).catch(() => { m.replaceWith(Object.assign(document.createElement("span"), { className: "faint", textContent: m.title })); });
    }
    return () => { gone = true; for (const f of got) f.close(); };
  });
  // Links open outside the page (the App: in the browser; else a new tab).
  function click(e: MouseEvent) {
    const a = (e.target as HTMLElement).closest<HTMLElement>("a[data-href]");
    if (!a) return;
    e.preventDefault();
    const href = a.dataset.href!;
    if (props.onlink) props.onlink(href);
    else window.open(href, "_blank", "noopener,noreferrer");
  }
</script>

{#if props.compare}
  <div class="md-view">
    <div class="look" role="group" aria-label={t("Display")}>
      <button class:on={!mdLook.read} aria-pressed={!mdLook.read} onclick={() => setMdRead(false)}>{t("Changes")}</button>
      <button class:on={mdLook.read} aria-pressed={mdLook.read} onclick={() => setMdRead(true)}>{t("Read")}</button>
    </div>
    {#if !mdLook.read}
      <TextViewer {...props} />
    {:else if error}
      <p class="muted">{error}</p>
    {:else}
      <!-- (escaped and made from a few tags only: see markdown.ts) -->
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
      <article class="md" bind:this={article} onclick={click}>{@html html}</article>
    {/if}
  </div>
{:else}
  <div class="md-view">
    <div class="look" role="group" aria-label={t("Display")}>
      <button class:on={!mdLook.text} aria-pressed={!mdLook.text} onclick={() => setMdText(false)}>{t("Preview")}</button>
      <button class:on={mdLook.text} aria-pressed={mdLook.text} onclick={() => setMdText(true)}>{t("Text")}</button>
    </div>
    {#if mdLook.text}
      <TextViewer {...props} />
    {:else if error}
      <p class="muted">{error}</p>
    {:else}
      <!-- (escaped and made from a few tags only: see markdown.ts) -->
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
      <article class="md" bind:this={article} onclick={click}>{@html html}</article>
    {/if}
  </div>
{/if}

<style>
  .md-view { display: flex; flex-direction: column; gap: var(--sp-8); min-width: 0; }
  .look { align-self: flex-start; display: flex; padding: 2px; border-radius: var(--radius-pill); background: var(--bg-sunken); }
  .look button { border: none; border-radius: var(--radius-pill); background: transparent; padding: var(--sp-2) var(--sp-10); font-size: var(--fs-sm); color: var(--muted); }
  .look button.on { background: var(--text); color: var(--bg); }
  .md { font-size: var(--fs-md); line-height: 1.6; color: var(--text); overflow-wrap: anywhere; user-select: text; }
  .md :global(h1), .md :global(h2), .md :global(h3), .md :global(h4), .md :global(h5), .md :global(h6) { margin: var(--sp-14) 0 var(--sp-6); line-height: 1.3; }
  .md :global(h1) { font-size: var(--fs-xl); }
  .md :global(h2) { font-size: var(--fs-lg); }
  .md :global(h3), .md :global(h4), .md :global(h5), .md :global(h6) { font-size: var(--fs-md); }
  .md :global(:first-child) { margin-top: 0; }
  .md :global(p), .md :global(ul), .md :global(ol), .md :global(blockquote), .md :global(pre), .md :global(table) { margin: 0 0 var(--sp-10); }
  .md :global(ul), .md :global(ol) { padding-left: var(--sp-20); }
  .md :global(li.task) { list-style: none; margin-left: calc(var(--sp-16) * -1); }
  .md :global(li.task input) { width: auto; margin: 0 var(--sp-4) 0 0; vertical-align: -1px; }
  .md :global(blockquote) { padding: var(--sp-2) var(--sp-12); border-left: 3px solid var(--line-strong); color: var(--muted); }
  .md :global(code) { font-family: var(--font-mono); font-size: .9em; padding: 0 var(--sp-4); border-radius: var(--radius-sm); background: var(--hover); }
  .md :global(pre) { padding: var(--sp-10) var(--sp-12); border-radius: var(--radius); background: var(--bg-sunken); overflow: auto; }
  .md :global(pre code) { padding: 0; background: none; }
  .md :global(hr) { border: none; border-top: var(--border-width) solid var(--line); margin: var(--sp-14) 0; }
  .md :global(table) { border-collapse: collapse; font-size: var(--fs-sm); }
  .md :global(th), .md :global(td) { padding: var(--sp-4) var(--sp-10); border: var(--border-width) solid var(--line); text-align: left; }
  .md :global(th) { background: var(--hover); }
  .md :global(a) { color: var(--accent-text); }
  .md :global(.media) { display: block; margin: var(--sp-6) 0 var(--sp-10); }
  .md :global(.media img), .md :global(.media video) { display: block; max-width: 100%; max-height: 480px; border-radius: var(--radius);
    background: var(--bg-sunken); }
  .md :global(.media img) { color: var(--faint); font-size: var(--fs-sm); } /* (its words, when it can't be read) */
  /* What changed, read: a bar beside each block that came or changed; what
     went, folded where it was. */
  .md :global(.md-chg) { position: relative; margin: 0 0 var(--sp-10) calc(var(--sp-10) * -1); padding-left: var(--sp-10);
    border-left: 3px solid var(--c); }
  .md :global(.md-added) { --c: var(--change-added); }
  .md :global(.md-changed) { --c: var(--change-changed); }
  .md :global(.md-removed) { --c: var(--change-deleted); color: var(--muted); }
  .md :global(.md-chg > :last-child) { margin-bottom: 0; }
  .md :global(details summary) { cursor: pointer; font-size: var(--fs-sm); color: var(--faint); }
  .md :global(.md-was) { margin-top: var(--sp-6); }
  .md :global(.md-was[open]), .md :global(.md-removed[open]) { color: var(--muted); }
  .md :global(.md-was > :not(summary)), .md :global(.md-removed > :not(summary)) { opacity: .75; text-decoration: line-through;
    text-decoration-color: var(--change-deleted); }
</style>
