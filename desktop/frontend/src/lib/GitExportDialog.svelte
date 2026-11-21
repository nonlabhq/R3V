<script lang="ts" module>
  import { t, tn } from "./i18n.svelte";
  import type { GitExportResult } from "../../bindings/github.com/nonlabhq/r3v/internal/project/models";

  // What an export did, in a few lines (the dialog's, and the toast of
  // Export again).
  export function gitExportLines(r: GitExportResult): string[] {
    const out = [r.commits
      ? t("{commits} and {branches} written ({versions}).", { commits: tn(r.commits, "{n} commit", "{n} commits"),
        branches: tn(r.branches, "{n} branch", "{n} branches"), versions: tn(r.versions, "{n} version", "{n} versions") })
      : t("Nothing new to write.")];
    if (r.tags) out.push(tn(r.tags, "{n} milestone as a tag.", "{n} milestones as tags."));
    if (r.in_lfs) out.push(tn(r.in_lfs, "{n} file in Git LFS: push them with git lfs push --all.", "{n} files in Git LFS: push them with git lfs push --all."));
    if (r.left_out) out.push(tn(r.left_out, "{n} large file left out (kept in R3V).", "{n} large files left out (kept in R3V)."));
    if (r.waiting) out.push(tn(r.waiting, "{n} version of an agent's step still going on: exported next time.", "{n} versions of agents' steps still going on: exported next time."));
    return out;
  }
</script>

<script lang="ts">
  import Modal from "$shared/Modal.svelte";
  import ProgressBar from "./ProgressBar.svelte";
  import { api, errorText, type Progress } from "./api";

  // A project's history as a Git repository (docs/design/git-export.md):
  // where, and how; then what was written.
  let { root, branches = [], progress = null, onexported, onclose }: {
    root: string;
    branches?: { key: string; name: string }[]; // to pick the line of (main first)
    progress?: Progress | null;
    onexported: () => void; // (Settings reads its Export again)
    onclose: () => void;
  } = $props();

  let folder = $state("");
  let history = $state<"tidied" | "full" | "line">("tidied");
  let line = $state("");
  $effect(() => { if (!line && branches.length) line = (branches.find((b) => b.key === "main") ?? branches[0]).key; });
  let large = $state<"lfs" | "git" | "leave">("lfs");
  let largeMB = $state(50);
  let archived = $state(false);
  let busy = $state(false);
  let error = $state("");
  let done = $state<GitExportResult | null>(null);

  async function choose() {
    const f = await api.ChooseFolder(t("Choose a new, empty folder for the Git repository")).catch(() => "");
    if (f) folder = f;
  }

  async function run() {
    busy = true;
    error = "";
    try {
      done = await api.ExportGit(root, folder, { full: history === "full", archived: history !== "line" && archived,
        line: history === "line" ? line : "", large, largeAt: Math.max(1, largeMB) * 1024 * 1024 });
      onexported();
    } catch (e) {
      error = errorText(e);
    } finally {
      busy = false;
    }
  }
</script>

<Modal title={t("Export as a Git repository")} {onclose} width={520}>
  {#if done}
    {#each gitExportLines(done) as line}<p>{line}</p>{/each}
    <p class="hint">{done.folder}</p>
  {:else}
    <p class="hint">{t("The whole history as commits, branches and tags, e.g. to put it on GitHub. Exporting again into the same folder adds what's new and changes nothing written before.")}</p>
    <div class="row">
      <input readonly value={folder} placeholder={t("A new, empty folder")} aria-label={t("Folder")} />
      <button onclick={choose} disabled={busy}>{t("Choose…")}</button>
    </div>
    <fieldset disabled={busy}>
      <legend>{t("History")}</legend>
      <label><input type="radio" bind:group={history} value="tidied" /> {t("Tidied: an agent's versions in one step as one commit")}</label>
      <label><input type="radio" bind:group={history} value="full" /> {t("Every version a commit of its own")}</label>
      {#if branches.length}
        <label><input type="radio" bind:group={history} value="line" /> {t("Only one branch's line, each merge one commit:")}
          <select bind:value={line} disabled={history !== "line"} aria-label={t("Branch")}>
            {#each branches as b (b.key)}<option value={b.key}>{b.name}</option>{/each}
          </select></label>
      {/if}
    </fieldset>
    <fieldset disabled={busy}>
      <legend>{t("Large and binary files")}</legend>
      <label><input type="radio" bind:group={large} value="lfs" /> {t("In Git LFS")}</label>
      <label><input type="radio" bind:group={large} value="git" /> {t("In Git itself")}</label>
      <label><input type="radio" bind:group={large} value="leave" /> {t("Leave large ones out (kept in R3V)")}</label>
      {#if large !== "git"}
        <label class="size">{t("Large from")} <input type="number" min="1" bind:value={largeMB} aria-label={t("Size in MB")} /> MB</label>
      {/if}
    </fieldset>
    {#if history !== "line"}
      <label class="check"><input type="checkbox" bind:checked={archived} disabled={busy} /> {t("Archived branches too")}</label>
    {/if}
    {#if busy}
      <p class="hint">{t("Exporting…")}</p>
      {#if progress}<ProgressBar p={progress} />{/if}
    {/if}
  {/if}
  {#if error}<p class="error">{error}</p>{/if}
  {#snippet footer()}
    {#if done}
      <button onclick={() => api.ShowFolder(done!.folder)}>{t("Open folder")}</button>
      <button class="primary" onclick={onclose}>{t("Done")}</button>
    {:else}
      <button onclick={onclose} disabled={busy}>{t("Cancel")}</button>
      <button class="primary" onclick={run} disabled={busy || !folder}>{busy ? t("Exporting…") : t("Export")}</button>
    {/if}
  {/snippet}
</Modal>

<style>
  .hint { color: var(--muted); font-size: var(--fs-sm); }
  .error { color: var(--danger); }
  .row { display: flex; gap: var(--sp-8); margin: var(--sp-12) 0; }
  .row input { flex: 1; min-width: 0; }
  fieldset { border: none; padding: 0; margin: 0 0 var(--sp-12); display: flex; flex-direction: column; gap: var(--sp-4); }
  legend { font-weight: var(--fw-semibold); margin-bottom: var(--sp-4); }
  label { display: flex; align-items: center; gap: var(--sp-6); }
  .size input { width: 72px; }
  .check { margin-bottom: var(--sp-8); }
</style>
