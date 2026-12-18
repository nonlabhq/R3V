<script lang="ts">
  import { t, tn } from "./i18n.svelte";
  import { untrack, type Snippet } from "svelte";
  import { api, ago, errorText, formatBytes, titleOf, type State, type Result, type Preview, type TeamSummary, type ParkedSet,
    type Progress, type Version, type RuleSuggestion as Suggestion, type SampleSpot, type MemberLook, type TeamProject,
    type AgentWorkspace } from "./api";
  import { appIconFor } from "$shared/appIcons";
  import { toast } from "./notify.svelte";
  import { holderName, loadLocks, watchLocks } from "./locks.svelte";
  import { watchProject, whileShown } from "./projectWatch.svelte";
  import { queue, cancelling, cancelSave } from "./preupload.svelte";
  import { resetChangesView } from "$shared/changesview.svelte";
  import { cachedState, rememberState } from "./stateCache";
  import ChangesPanel from "./ChangesPanel.svelte";
  import FileExplorer from "./FileExplorer.svelte";
  import CommitBox from "./CommitBox.svelte";
  import BuiltNote from "./BuiltNote.svelte";
  import EditsSummary from "./EditsSummary.svelte";
  import ProjectHeader from "./ProjectHeader.svelte";
  import ProjectBanners from "./ProjectBanners.svelte";
  import NoticeSlot from "./NoticeSlot.svelte";
  import { issuesOf } from "./notices.svelte";
  import RuleSuggestion from "./RuleSuggestion.svelte";
  import { takenBackText } from "./teamText";
  import UndoDialog from "./UndoDialog.svelte";
  import CombineDialog from "./CombineDialog.svelte";
  import ProgressBar from "./ProgressBar.svelte";
  import History from "./History.svelte";
  import VersionGraph, { type GraphView } from "$shared/VersionGraph.svelte";
  import { leaving as leaveWith, resumed } from "./resume";
  import BranchMenu from "./BranchMenu.svelte";
  import BranchSettings from "./BranchSettings.svelte";
  import MilestoneDialog from "./MilestoneDialog.svelte";
  import { branchLabel, freeColor } from "$shared/branches";
  import Splitter from "$shared/Splitter.svelte";
  import { splitPx } from "$shared/splits.svelte";
  import VersionDetail from "./VersionDetail.svelte";
  import ActionIcon from "./ActionIcon.svelte";
  import Modal from "$shared/Modal.svelte";
  import PreviewDialog from "./PreviewDialog.svelte";
  import ProjectCheck, { hasCheck } from "./ProjectCheck.svelte";
  import MergeDecisions, { type MergeKind } from "./MergeDecisions.svelte";
  import ConfirmDialog from "$shared/ConfirmDialog.svelte";
  import ArchiveDialog from "./ArchiveDialog.svelte";
  import LiveBlockedDialog from "./LiveBlockedDialog.svelte";
  import RecoverDialog from "./RecoverDialog.svelte";
  import CommitCheckDialog from "./CommitCheckDialog.svelte";
  import PromptDialog from "./PromptDialog.svelte";
  import StepsTimeline from "./StepsTimeline.svelte";
  import { refreshWorkspaces, workspacesSeen } from "./workspaces.svelte";
  import { linkPick } from "./links.svelte";
  import LeaveChangesDialog from "./LeaveChangesDialog.svelte";
  import FirstVersionDialog from "./FirstVersionDialog.svelte";
  import ShareVersionsDialog from "./ShareVersionsDialog.svelte";
  import DeletedProjectDialog from "./DeletedProjectDialog.svelte";
  import type { DeletedInfo } from "../../bindings/github.com/nonlabhq/r3v/desktop/models";
  import AgentsView from "./AgentsView.svelte";
  import { tokenPx } from "./look.svelte";

  // firstShare: the project was just added (to a team, or this computer).
  // With no versions yet, it asks whether to commit (and share) a first one
  // now or after a look through the files; a project with versions shares
  // them right away.
  let { root, refreshKey, teams, entry, firstShare = false, downloaded = false, onchanged, onfirstshared, ondownloadseen, onsettings, onteamsettings, settings,
    onopenproject }: {
    root: string; refreshKey: number; teams: TeamSummary[]; firstShare?: boolean;
    entry?: TeamProject; // the project in the team's list (its id, icon and colour)
    onteamsettings?: (team: TeamSummary) => void; // the header's ⚙ of the project's team
    downloaded?: boolean; // just downloaded: show the project's check
    ondownloadseen?: () => void;
    onchanged: () => void; onfirstshared?: () => void;
    onsettings: () => void; // the project's settings (name, rules, …)
    settings?: Snippet; // the Settings tab (without it, onsettings opens them)
    onopenproject?: (p: TeamProject) => void; // a workspace shown in the sidebar (the Agents tab): go to it
  } = $props();

  let st = $state<State | null>(cachedState(untrack(() => root)));
  let loadError = $state("");
  // The tab is remembered per project. Overview: the history graph, then the
  // picked version (or your changes) and its files; Changes and History are
  // the earlier layout, hidden now (OLD_TABS) and kept for a while.
  // Agents: the project's workspaces (a team's project).
  type Tab = "overview" | "files" | "agents" | "settings" | "changes" | "history";
  const OLD_TABS = false;
  const tabs: Tab[] = OLD_TABS ? ["overview", "files", "agents", "settings", "changes", "history"] : ["overview", "files", "agents", "settings"];
  const tabKey = `r3v.tab:${untrack(() => root)}`;
  let tab = $state<Tab>((() => {
    try {
      const t = localStorage.getItem(tabKey);
      // (Workspaces only when it was open since the app started: after a
      // start the project opens at once, its workspaces read meanwhile)
      if (t === "agents" && !workspacesSeen.has(untrack(() => root))) return "overview";
      return tabs.includes(t as Tab) ? (t as Tab) : "overview";
    } catch {
      return "overview";
    }
  })());
  $effect(() => {
    const t = tab;
    if (t === "agents") workspacesSeen.add(untrack(() => root));
    try { localStorage.setItem(tabKey, t); } catch { /* not remembered */ }
  });
  // (the Agents tab remembered, and not offered now: Versions)
  $effect(() => { if (st && tab === "agents" && !st.agentWorkspaces) tab = "overview"; });
  // The workspaces read in the background, so their tab opens at once
  // (reading them scans each one's files and asks the team): a moment after
  // the project is shown, not while it is read.
  const hasWorkspaces = $derived(!!st?.agentWorkspaces && (st?.workspaceCount ?? 0) > 0);
  $effect(() => {
    if (!hasWorkspaces) return;
    const r = root;
    const first = setTimeout(() => refreshWorkspaces(r).catch(() => {}), 2000);
    const timer = setInterval(() => { if (!document.hidden && tab !== "agents") refreshWorkspaces(r).catch(() => {}); }, 30000);
    return () => { clearTimeout(first); clearInterval(timer); };
  });
  let message = $state("");
  let busy = $state("");
  let progress = $state<Progress | null>(null);
  let refreshing = $state(false);
  // The branch menu and the steps above the graph: the graph's newest
  // versions start below them.
  let graphBarH = $state(0);
  const GRAPH_BAR_TOP = 30; // its distance from the graph's top, and a little room under it
  const refreshShow = 450; // ms the dimmed page stays at least

  // dialogs
  let preview = $state<{ title: string; label: string; data: Preview; run: Action; blocked: string; archive?: string } | null>(null);
  // Merging a branch offers archiving it after (ticked at first): the
  // archive dialog then opens on it, for the branches made from it.
  let archiveAfter = $state(true);
  let archiving = $state<{ branch: string; merged: boolean } | null>(null);
  let conflicts = $state<{ result: Result; run: Action; force: boolean } | null>(null);
  let liveBlocked = $state<{ run: Action; resolutions: Record<string, string>; set: string } | null>(null);
  // Files changed after a switch stopped halfway: putting the files back
  // would replace them, so it asks first (RecoverDialog).
  let recoverAsk = $state<string[] | null>(null);
  let newBranch = $state<string | null>(null);
  let branchSwitch = $state(true); // go on with the new branch (most do: it's why they made it)
  $effect(() => { if (newBranch === null) branchSwitch = true; }); // (asked anew each time)
  // What a branch is called (its key where the team keeps no names).
  const bl = (key: string) => branchLabel(st?.branches, key);
  let branchSettings = $state<string | null>(null); // a branch's key: its settings open
  // A milestone being added (no id) or changed.
  let milestone = $state<{ version: string; label: string; id?: string; name?: string; note?: string } | null>(null);
  const milestonesOf = (id: string) => (st?.milestones ?? []).filter((m) => m.version === id);
  // Go to version: asked first when there are uncommitted changes.
  let leaving = $state<{ target: Version | null; message: string } | null>(null); // null target: latest
  let keepOpen = $state<string | null>(null); // message for "Make this the latest version"

  type Action = { name: string; call: (res: Record<string, string>, force: boolean) => Promise<Result | null>;
    done: (r: Result) => void; message?: string;
    // What decisions it may ask for are about (else the team's versions
    // coming in): the branch or version merged, the version undone.
    merge?: { kind: MergeKind; branch?: string; version?: string } };

  // Teammates committed on this branch while you were working: preview, then
  // combine, put your work on a branch, or discard it.
  let combine = $state<{ data: Preview; message: string } | null>(null);
  let branchThenCommit = $state(""); // commit this after creating the branch
  let discardFile = $state(""); // one file's changes, after confirming
  let discardAllOpen = $state(false);
  let discardSome = $state<string[] | null>(null); // the ticked changes, after confirming
  let restoreFile = $state<{ path: string; version: string; label: string; source: string } | null>(null);

  // Two steps: the project folder (fast), then the team's side (network),
  // so the page never waits for the team.
  let teamLoading = false;
  let loadedAt = 0;
  // Opened for the first time since R3V started: as R3V last read it, at
  // once (LastState: stale), while it is read now.
  $effect(() => {
    const r = root;
    if (untrack(() => st)) return;
    api.LastState(r).then((last) => { if (last && r === root && !st) st = last; }).catch(() => {});
  });
  // Another program holds the project (an agent committing): read again in
  // a moment.
  $effect(() => {
    if (!st?.busy) return;
    const id = setTimeout(() => load(), 3000);
    return () => clearTimeout(id);
  });
  async function load() {
    const r = root;
    loadedAt = Date.now();
    let local: State;
    try {
      // (the history only when it changed: most of a big project's state)
      const known = untrack(() => (st?.root === r ? st : null)); // (not what the load's effect follows)
      local = (await api.StateSince(r, known?.historyKey ?? ""))!;
      if (local.historySame && known) local = { ...local, history: known.history } as State;
      // Until the team answers (TeamState), what it said last stays when
      // nothing changed here (same version, same branch): otherwise banners
      // that depend on it (not shared yet, new versions) would blink at each
      // reload, e.g. on every focus while the window is resized.
      const prev = st;
      // (and in the same team: one that left it keeps nothing of it)
      const same = !!prev && prev.root === r && prev.teamChecked && prev.head === local.head && prev.branch === local.branch
        && !!local.remoteUrl && prev.remoteUrl === local.remoteUrl;
      if (same) local = { ...local, online: prev.online, offline: prev.offline, branches: prev.branches, incoming: prev.incoming,
        takenBack: prev.takenBack, history: prev.history, olderVersion: prev.olderVersion, unshared: prev.unshared,
        teamChecked: true } as State;
      st = local;
      rememberState(local);
      loadError = "";
    } catch (e) {
      loadError = errorText(e);
      return;
    }
    if (!local.remoteUrl || teamLoading) return;
    teamLoading = true;
    try {
      const t = await api.TeamStateSince(r, st?.root === r ? st.historyKey : "");
      if (t && st?.root === r) {
        st = { ...st, ...t, ...(t.historySame ? { history: st.history } : {}), teamChecked: true } as State;
        rememberState(st);
      }
    } catch {
      // shown as "not reachable" by the next round
    } finally {
      teamLoading = false;
    }
  }

  // (the team's news while minimised: read once the window is seen again)
  const loadShown = whileShown(() => load());
  let lastKey = untrack(() => refreshKey);
  $effect(() => {
    root;
    const k = refreshKey;
    if (k === lastKey) return void load();
    lastKey = k;
    loadShown();
  });

  // How the team's members show on the history (a team that keeps
  // no looks: undefined, the initials as before). Asked again when the team
  // changes (refreshKey); the app keeps them a minute.
  let teamLooks = $derived(!!st?.teamId && !!teams.find((tm) => tm.id === st!.teamId)?.looks);
  let looks = $state<Record<string, MemberLook | undefined> | undefined>(undefined);
  $effect(() => {
    root; refreshKey;
    if (!teamLooks) { looks = undefined; return; }
    api.MemberLooks(root).then((l) => (looks = l)).catch(() => {});
  });

  // Just added: ask about the first version once the project is read.
  let firstAsk = $state(false);
  let shareAsk = $state(false);
  let firstShareStarted = false;
  $effect(() => {
    if (!st || firstShareStarted || !untrack(() => firstShare)) return;
    firstShareStarted = true;
    iconAfterShare = true;
    onfirstshared?.();
    if (!st.head) askFirstVersion();
    else if (st.remoteUrl) shareAsk = true; // versions already: share them now or later
  });
  // Just added, once the team has it (the first share: a team has no
  // looks for a project before): the icon of the one program R3V
  // recognises, when the project has none yet. The user can change it.
  let iconAfterShare = false;
  async function autoIcon() {
    if (!iconAfterShare || !st) return;
    iconAfterShare = false;
    const team = teams.find((tm) => tm.id === st!.teamId);
    const icon = appIconFor(st.rules?.applied, st.openable);
    if (!team?.looks || !entry?.id || entry.icon || !icon) return;
    try {
      await api.SetProjectLook(team.id, entry.id, icon, entry.color ?? "");
      onchanged();
    } catch {
      // (only a nicety: the project shows its initial, as before)
    }
  }

  // Samples the sets use that are missing (and R3V has a copy of): offered
  // back, into Samples/Imported. Read again when the project changes.
  let spots = $state<SampleSpot[]>([]);
  $effect(() => {
    root; refreshKey; st?.head; st?.changes.length;
    api.SampleSpots(root).then((s) => (spots = s ?? [])).catch(() => (spots = []));
  });
  let restorable = $derived(spots.filter((s) => s.restorable).length);
  let missingSamples = $derived(spots.filter((s) => s.missing).length);
  // What the page has to say until it's dealt with, in the title bar's notice slot.
  let issueKeys = $derived(st ? issuesOf(st, { working: !!busy || !!progress, restorable, loadError, locks: true }) : []);
  let restored = false;
  const restoreAction: Action = {
    name: "restore",
    call: (_res, force) => api.BringSamplesIn(root, true, false, force),
    done: (r) => {
      restored = true;
      const n = Number(r.log[0] ?? 0);
      toast(tn(n, "Recovered {n} sample into the project: commit to share it", "Recovered {n} samples into the project: commit to share them") + reopen(), "ok", 9000);
    },
  };
  async function restoreSamples(thenCommit = false) {
    restored = false;
    await run(restoreAction);
    if (restored && thenCommit) commit(true);
  }

  // Just downloaded, or asked for: the project's check. (Just downloaded:
  // only when it has something to say, a Live project's say.)
  let checkOpen = $state<"" | "downloaded" | "check">("");
  $effect(() => {
    if (st && untrack(() => downloaded)) {
      ondownloadseen?.();
      const r = root;
      api.ProjectCheck(r).then((rep) => { if (r === root && hasCheck(rep, "downloaded")) checkOpen = "downloaded"; }).catch(() => {});
    }
  });

  function askFirstVersion() {
    if (!message.trim()) message = t("First version");
    firstAsk = true;
  }

  // Read again every minute (the team's side), when a set is saved or files
  // change; how a long step is going.
  watchProject(() => root, () => !!busy, load, (p) => (progress = p));
  // File locks: kept current, and said at once when a change can't be shared.
  watchLocks(() => root, () => st?.changes.map((c) => c.path) ?? []);

  // Turning file locking on, offered once to the team's admin.
  async function turnLocksOn() {
    const team = st?.teamId;
    if (!team) return;
    try {
      const cur = await api.TeamLocks(team);
      await api.SetTeamLocks(team, true, cur?.kinds ?? []);
      toast(t("File locking is on for {team}: change it in the team's settings", { team: st?.teamName || t("the team") }), "ok", 7000);
      loadLocks(root);
      load();
    } catch (e) {
      toast(errorText(e), "error", 9000);
    }
  }
  async function locksNotNow() {
    if (st?.teamId) await api.DismissLocksOffer(st.teamId).catch(() => {});
    if (st) st = { ...st, locksOffer: false } as State;
  }

  // F5: read the project again, the whole page dimmed meanwhile (at least
  // a moment, so it's seen to happen: there's no button for it).
  async function refresh() {
    if (refreshing) return;
    refreshing = true;
    const since = Date.now();
    await load();
    await new Promise((r) => setTimeout(r, Math.max(0, refreshShow - (Date.now() - since))));
    refreshing = false;
  }

  let incomingIds = $derived(new Set(st?.incoming.map((v) => v.id) ?? []));
  // Overview: what is picked in the graph ("pending": your changes); by
  // default your changes when there are some, else the version you're on.
  // (the version picked and the graph's view, as the page left them: back from the tray)
  let graphPick = $state(resumed<string>(`pick:${untrack(() => root)}`) ?? "");
  let graphRef = $state<ReturnType<typeof VersionGraph>>();
  const graphStart = resumed<GraphView>(`graph:${untrack(() => root)}`);
  $effect(() => {
    const r = root;
    const offPick = leaveWith(`pick:${r}`, () => graphPick || undefined);
    const offGraph = leaveWith(`graph:${r}`, () => graphRef?.view());
    return () => { offPick(); offGraph(); };
  });
  // A version an r3v:// link asked for: picked in the graph (links.svelte.ts).
  $effect(() => {
    if (!st || !linkPick.version || entry?.id !== linkPick.project) return;
    tab = "overview";
    graphPick = linkPick.version;
    linkPick.project = linkPick.version = "";
  });
  let shown = $derived.by(() => {
    if (!st) return "";
    if (graphPick === "pending" ? st.changes.length > 0
      : graphPick.startsWith("parked:") ? (st.parked ?? []).some((p) => parkKey(p) === graphPick)
      : st.history.some((v) => v.id === graphPick)) return graphPick;
    return st.changes.length ? "pending" : st.head || st.history[0]?.id || "";
  });
  let shownVersion = $derived(st?.history.find((v) => v.id === shown));
  let shownParked = $derived((st?.parked ?? []).find((p) => parkKey(p) === shown));
  let overviewWidth = $state(0);
  let graphWidth = $derived(splitPx("graph", 0.36, overviewWidth, 280, 520));
  // The graph's card fills the tab (inset); the details float over its right
  // part, from graphWidth to the card's edge less GAP. A look without
  // --detail-float (Flat) sets them side by side instead: the graph to
  // graphWidth, the details from there to the edge, the gutter (--pane-gap)
  // between. (From the look's tokens: the markup is the same in both.)
  let float = $derived(tokenPx("--detail-float") > 0);
  let INSET = $derived(tokenPx("--pane-inset"));
  let GAP = $derived(tokenPx("--detail-gap"));
  let GUTTER = $derived(tokenPx("--pane-gap"));

  // Runs an action; handles conflicts (ask, retry with decisions) and a
  // running Live (ask, retry with force).
  async function run(a: Action, resolutions: Record<string, string> = {}, force = false) {
    busy = a.name;
    try {
      const r = await a.call(resolutions, force);
      if (!r) return;
      if (r.action === "behind") {
        openCombine(a.message ?? message); // nothing changed yet: let the user decide
      } else if (r.liveRunning) {
        liveBlocked = { run: a, resolutions, set: r.openSet };
      } else if (r.action === "changed-since") {
        recoverAsk = r.changedSince ?? []; // (nothing put back yet: asked first)
      } else if (r.action === "deleted" && r.deleted) {
        // The team deleted the project (moved it away): asked what to do.
        deletedAsk = r.deleted;
        if (a.name === "save") { // (committed here, not shared)
          message = "";
          resetChangesView(root);
        }
      } else if (r.action === "switch-unfinished") {
        toast(t("Not committed: a switch didn't finish, and some files are from another version. Put the files back first (above), then commit."), "warn", 12000);
      } else if (r.conflicts.length) {
        conflicts = { result: r, run: a, force }; // keep a "Live is closed" confirmation
      } else {
        a.done(r);
        if (r.takenBack?.length) toast(takenBackText(r.takenBack) + " " + t("It's taken out of your files too.") + reopen(), "info", 10000);
        if (r.relinked.length) toast(tn(r.relinked.length, "Relinked {n} sample path for this computer", "Relinked {n} sample paths for this computer"), "info");
      }
    } catch (e) {
      toast(errorText(e), "error", 9000);
      if (a.name === "goto") branchAfterGo = ""; // it didn't go: no new branch
    } finally {
      busy = "";
      progress = null;
      delete cancelling[root];
      await load();
      onchanged();
    }
  }

  // The team had deleted the project (moved it away, or for everyone): it's
  // back, as asked (restoreDeleted).
  const restoredText = () => t("“{name}” is back in {team}, with its history, and your versions are shared",
    { name: st?.name ?? folderName, team: st?.teamName || t("the team") });

  const saveDone = (r: Result) => {
      const text: Record<string, string> = {
        "published": t("Version committed and shared with the team"),
        "saved-locally": t("Version committed on this computer (not shared with a team)"),
        "fast-forward": t("Updated to the team's latest version: nothing of yours was left to commit"),
        "nothing": t("Nothing changed since your last version"),
        "taken-back": t("Nothing changed since your last version"),
        "cancelled": t("Commit cancelled: your changes are as they were"),
        "cancelled-kept": t("Stopped before the team got it: the version is on this computer, not shared yet"),
      };
      if (r.action === "locked") {
        toast(lockedText(r), "warn", 15000);
        message = "";
        resetChangesView(root);
        return;
      }
      if (r.action === "agent-locked") { // (nothing committed: the message stays)
        toast(agentLockedText(r), "warn", 15000);
        loadLocks(root);
        return;
      }
      const kind = r.action === "nothing" || r.action.startsWith("cancelled") ? "info" : "ok";
      toast(text[r.action] ?? t("Version committed"), kind, r.action === "cancelled-kept" ? 9000 : undefined);
      if (r.log.length && r.action === "published") toast(t("The team's versions were taken in first; yours comes after them") + reopen(), "info", 9000);
      if (r.log.length && r.action.startsWith("cancelled")) toast(t("The team's versions were taken in before it stopped") + reopen(), "info", 9000);
      if (r.action === "published") autoIcon();
      if (r.action !== "nothing" && r.action !== "cancelled") {
        message = "";
        resetChangesView(root); // (back to list or tree by the number of changes)
      }
  };

  // Changes left out of the next commit (unticked in the Changes list),
  // per project; a commit starts over with all ticked.
  let excluded = $state<Record<string, boolean>>({});
  // Cleared for another project only: an effect can run again for other
  // reasons (it did on every key typed in the commit box, ticking all the
  // changes back just before a commit).
  let excludedFor = untrack(() => root);
  $effect.pre(() => {
    if (root !== excludedFor) {
      excludedFor = root;
      excluded = {};
    }
  });
  let leftOut = $derived(st?.changes.filter((c) => excluded[c.path]).length ?? 0);
  // The changes to commit, or none for all of them.
  // (a move commits both its places)
  const picked = () => (leftOut && st ? st.changes.filter((c) => !excluded[c.path]).flatMap((c) => (c.from ? [c.path, c.from] : [c.path])) : []);

  const saveAction = (msg: string, combineWithTeam = false): Action => {
    const paths = picked();
    return {
      name: "save",
      message: msg,
      call: (res, force) => api.Save(root, msg, combineWithTeam, res, force, paths),
      done: (r) => { if (r.action !== "cancelled") excluded = {}; saveDone(r); },
    };
  };

  // Commit from the commit box: when the team is ahead, ask first.
  async function commit(confirmed = false, rulesAsked = false) {
    if (!message.trim() || busy || (st?.olderVersion && !st.remoteUrl)) return;
    if (st && st.changes.length && leftOut === st.changes.length) return; // nothing ticked
    if (!confirmed && !rulesAsked && st?.rules.suggestions.length) {
      rulesAsk = true;
      return;
    }
    if (!confirmed) {
      // Files the rules now leave out, and what the project's checks warn
      // about (e.g. a Unity asset without its .meta): say so first.
      // (only those ticked: one left out of this commit stays as it is)
      const leaving = st?.changes.filter((c) => c.status === "untracked" && !excluded[c.path]).map((c) => c.path) ?? [];
      const warnings = (await api.CommitWarnings(root).catch(() => [])) ?? [];
      if (leaving.length || warnings.length || restorable) {
        untrackedConfirm = leaving;
        commitWarnings = warnings;
        return;
      }
    }
    // Teammates' versions are taken in first, by the save itself: yours
    // comes after them. Changes made on an older version are combined.
    if (st?.olderVersion) openCombine(message);
    else run(saveAction(message, !!st?.incoming.length));
  }

  // The tool the project is made with: Live gets its own words.
  let isLive = $derived(st?.tool === "Ableton Live");
  // While a version's files are read (looking for changes, adding them to
  // the history), the changes are dimmed: they're being taken as they are.
  let reading = $derived(progress?.stage === "scanning" || progress?.stage === "storing");
  // What to do after R3V changed the project's files.
  const reopen = () => (st?.tool === "Ableton Live" ? " — " + t("reopen the set in Live")
    : st?.tool ? " — " + t("switch back to {tool} to load the changes", { tool: t(st.tool) }) : "");

  // Projects of tools found in folders the rules don't name yet: their
  // preset is suggested (RuleSuggestion), and asked about before committing.
  let rulesAsk = $state(false);
  async function setPreset(s: Suggestion, preset: string) {
    try {
      await api.SetPreset(root, s.folder, preset);
      await refresh();
      if (rulesAsk && !st?.rules.suggestions.length) {
        rulesAsk = false;
        commit(false, true);
      }
    } catch (e) {
      toast(errorText(e), "error");
    }
  }

  // The project's rules (.r3v.yaml): files no longer tracked, the dialog.
  let untrackedConfirm = $state<string[] | null>(null);
  let commitWarnings = $state<string[]>([]);
  async function openRules() {
    try {
      await api.OpenRules(root);
      toast(t("Save the file, then R3V follows the new rules"), "info");
    } catch (e) {
      toast(errorText(e), "error");
    }
  }

  async function openCombine(msg: string) {
    busy = "preview";
    try {
      const data = await api.PreviewUpdate(root);
      if (data) combine = { data, message: msg };
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  function combineAndShare() {
    const msg = combine!.message.trim();
    combine = null;
    message = msg;
    run(saveAction(msg, true));
  }

  function putOnBranch(msg: string) {
    combine = null;
    message = msg.trim();
    branchThenCommit = msg.trim();
    newBranch = "";
  }

  // Puts the files back after a switch that stopped halfway; replace: also
  // those changed since (the user agreed).
  const recoverAction = (replace: boolean): Action => ({
    name: "goto",
    message: "",
    call: (_res, force) => api.RecoverSwitch(root, force, replace),
    done: () => toast(t("Files put back as they were"), "ok"),
  });

  function discardEverything() {
    discardAllOpen = false;
    run({
      name: "discard",
      call: (_res, force) => api.DiscardAll(root, force),
      done: () => toast(t("Discarded all your uncommitted changes") + reopen(), "ok"),
    });
  }

  function discardTicked() {
    const paths = discardSome!;
    discardSome = null;
    run({
      name: "discard",
      call: (_res, force) => api.DiscardFiles(root, paths, force),
      done: () => toast(tn(paths.length, "Discarded your changes to {n} file", "Discarded your changes to {n} files") + reopen(), "ok"),
    });
  }

  function restoreOneFile() {
    const r = restoreFile!;
    restoreFile = null;
    run({
      name: "restore",
      call: (_res, force) => api.RestoreFileVersion(root, r.path, r.version, r.source, force),
      done: () => toast(t("Restored {file} from “{version}” — commit it to keep it", { file: r.path.slice(r.path.lastIndexOf("/") + 1), version: r.label }), "ok", 8000),
    });
  }

  function discardOneFile() {
    const path = discardFile;
    discardFile = "";
    run({
      name: "discard",
      call: (_res, force) => api.DiscardFile(root, path, st?.changes.find((c) => c.path === path)?.from ?? "", force),
      done: () => toast(t("Discarded your changes to {file}", { file: path.slice(path.lastIndexOf("/") + 1) }), "ok"),
    });
  }

  const updateAction: Action = {
    name: "update",
    call: (res, force) => api.Update(root, res, force),
    done: (r) => {
      if (r.action === "fast-forward" || r.action === "merged" || r.action === "taken-back") {
        toast((r.keptWork ? t("You're up to date. Your changes are kept, still uncommitted") : t("You're up to date")) + reopen(), "ok", 8000);
        if (r.action === "merged") toast(t("Your versions and the team's were combined. Commit a version to share the result."), "info", 9000);
      } else toast(t("Already up to date"), "info");
    },
  };

  async function openUpdatePreview() {
    busy = "preview";
    try {
      const data = await api.PreviewUpdate(root);
      mergeMessage = null;
      const own = data?.versions.filter((v) => v.parents.length < 2) ?? [];
      const vs = own.length ? own : (data?.versions ?? []);
      const who = [...new Set(vs.map((v) => v.author))].join(", ");
      if (data) preview = {
        title: who ? tn(vs.length, "{who} shared {n} new version", "{who} shared {n} new versions", { who }) : t("Updates from the team"),
        label: who ? t("Bring in {who}'s changes", { who }) : t("Get updates"), data, run: updateAction,
        blocked: "" };
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  // The merge version's description, edited in the preview (null: no merge).
  let mergeMessage = $state<string | null>(null);

  // Uncommitted changes in the way of a merge: those in files it changes (a
  // change of the rules coming in is in the way of all). The others stay as
  // they are, uncommitted, and aren't part of the merge.
  function mergeBlocked(data: Preview): string {
    const paths = (cs: { path: string; from: string }[]) => cs.flatMap((c) => (c.from ? [c.path, c.from] : [c.path]));
    const mine = paths(st?.changes ?? []);
    if (!mine.length) return "";
    const theirs = new Set(paths(data.changes));
    const hit = [...new Set(theirs.has(".r3v.yaml") ? mine : mine.filter((p) => theirs.has(p)))];
    if (!hit.length) return "";
    const files = hit.slice(0, 3).join(", ") + (hit.length > 3 ? ", …" : "");
    return t("This merge changes files you have uncommitted changes in ({files}). Commit them first, then merge.", { files });
  }

  // What a merge's toast adds when it kept uncommitted changes.
  const keptText = (r: Result) => (r.keptWork ? " " + t("Your uncommitted changes are kept, still uncommitted.") : "");

  async function openMergePreview(name: string) {
    busy = "preview";
    try {
      const data = await api.PreviewMerge(root, name);
      if (!data) return;
      mergeMessage = data.message;
      archiveAfter = true;
      preview = {
        title: t("Merge “{from}” into “{into}”", { from: bl(name), into: bl(st?.branch ?? "") }), label: t("Merge and share"), data,
        blocked: mergeBlocked(data),
        archive: name !== "main" ? name : undefined,
        run: {
          name: "merge",
          merge: { kind: "merge", branch: name },
          call: (res, force) => api.MergeBranch(root, name, mergeMessage ?? "", res, force),
          done: (r) => {
            const nothing = r.action === "up-to-date" || r.action === "ahead";
            toast(nothing ? t("Nothing to merge from {from}", { from: bl(name) }) : t("Merged {from} into {into} and shared it", { from: bl(name), into: bl(st?.branch ?? "") }) + reopen() + keptText(r), "ok", 8000);
            if (archiveAfter && name !== "main") archiving = { branch: name, merged: true };
          },
        },
      };
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  // A workspace's branch merged into the branch it came from: the project
  // goes there first (as switching does) when it's on another.
  async function mergeWorkspace(w: AgentWorkspace) {
    if (st?.branch !== w.base) {
      await run({
        name: "switch",
        call: (_res, force) => api.SwitchBranch(root, w.base, force),
        done: (r) => toast(t("Now working on “{branch}”", { branch: bl(w.base) }) + reopen() + parkText(r), "ok", 9000),
      });
      if (st?.branch !== w.base) return; // (it didn't: said why)
    }
    openMergePreview(w.branch);
  }

  // Merge any version (e.g. one in the middle of another branch) into the
  // current branch.
  async function openVersionMerge(v: Version) {
    const label = v.branches.length ? bl(v.branches[0]) : `“${titleOf(v.message) || v.short}”`;
    busy = "preview";
    try {
      const data = await api.PreviewMergeVersion(root, v.id);
      if (!data) return;
      mergeMessage = data.message;
      preview = {
        title: t("Merge {from} into “{into}”", { from: label, into: bl(st?.branch ?? "") }), label: t("Merge and share"), data,
        blocked: mergeBlocked(data),
        run: {
          name: "merge",
          merge: { kind: "merge", branch: v.branches[0] ?? "", version: label },
          call: (res, force) => api.MergeVersion(root, v.id, mergeMessage ?? "", res, force),
          done: (r) => toast(r.action === "up-to-date" || r.action === "ahead"
            ? t("“{into}” already has {from}", { into: bl(st?.branch ?? ""), from: label }) : t("Merged {from} into {into} and shared it", { from: label, into: bl(st?.branch ?? "") }) + reopen() + keptText(r), "ok", 8000),
        },
      };
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  // The branch you are on was archived: back where it was.
  async function restoreGoneBranch() {
    const g = st?.branchGone;
    if (!g) return;
    busy = "restore-branch";
    try {
      await api.UnarchiveBranch(root, g.name);
      toast(t("“{branch}” is back, where it was.", { branch: g.label || g.name }), "ok");
      await load();
      onchanged();
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  // A version merged back into main (from its card): on main, merged as any
  // version; elsewhere, main first (as switching branches does), then
  // merged once the project is on main.
  let mergeOnMain = $state("");
  // The versions main has already (its latest and what it came from): no
  // "Merge back to main" for them.
  let inMain = $derived.by(() => {
    const out = new Set<string>();
    const tip = st?.branches.find((b) => b.name === "main")?.latest?.id;
    const parents = new Map((st?.history ?? []).map((v) => [v.id, v.parents]));
    for (const todo = tip ? [tip] : []; todo.length;) {
      const id = todo.pop()!;
      if (out.has(id)) continue;
      out.add(id);
      todo.push(...(parents.get(id) ?? []));
    }
    return out;
  });
  function mergeBackToMain(v: Version) {
    if (st?.branch === "main") return openVersionMerge(v);
    mergeOnMain = v.id;
    run({
      name: "switch",
      call: (_res, force) => api.SwitchBranch(root, "main", force),
      done: () => toast(t("Now working on “{branch}”", { branch: bl("main") }) + reopen(), "ok", 8000),
    });
  }
  $effect(() => {
    const id = mergeOnMain;
    if (!id || st?.branch !== "main") return;
    mergeOnMain = "";
    const v = st.history.find((x) => x.id === id);
    if (v) openVersionMerge(v);
  });

  function switchTo(name: string) {
    run({
      name: "switch",
      call: (_res, force) => api.SwitchBranch(root, name, force),
      done: (r) => toast(t("Now working on “{branch}”", { branch: bl(name) }) + reopen() + parkText(r), "ok", 9000),
    });
  }

  // --- parked changes: kept with the place they were made ---

  // A parked set's id in the graph.
  const parkKey = (p: ParkedSet) => `parked:${p.branch}@${p.at}`;
  // Where a set was made, in words.
  function placeOf(p: ParkedSet): string {
    if (!p.at) return `“${bl(p.branch)}”`;
    const v = st?.history.find((x) => x.id === p.at);
    return `“${titleOf(v?.message) || p.at.slice(0, 8)}”`;
  }
  // What a switch did with your changes, for its message.
  function parkText(r: Result): string {
    const k = r.park;
    if (!k) return "";
    let out = "";
    if (k.parked) out += ". " + tn(k.parked.files, "Your {n} change is parked on {place}: it comes back when you return.",
      "Your {n} changes are parked on {place}: they come back when you return.", { place: placeOf(k.parked) });
    if (k.restored) out += ". " + (k.merged
      ? tn(k.restored.files, "Brought back your {n} parked change, merged with the versions since.", "Brought back your {n} parked changes, merged with the versions since.")
      : tn(k.restored.files, "Brought back your {n} parked change.", "Brought back your {n} parked changes."));
    if (k.waiting) out += ". " + tn(k.waiting.files, "Your {n} parked change here needs choices before it comes back: it's in the graph.",
      "Your {n} parked changes here need choices before they come back: they're in the graph.");
    return out;
  }
  // Is the project where a set was made?
  const isHere = (p: ParkedSet) => p.branch === st?.branch && p.at === (st?.olderVersion ? st.head : "");
  // Go where it was made (the switch brings it back): its branch, else its version.
  function returnTo(p: ParkedSet) {
    if (p.branch !== st?.branch) return switchTo(p.branch);
    const v = p.at ? st.history.find((x) => x.id === p.at) : undefined;
    graphPick = "";
    run(goAction(p.at || "latest", false, titleOf(v?.message)));
  }
  function bringHere(p: ParkedSet) {
    run({
      name: "bring",
      merge: { kind: "merge", branch: p.branch, version: t("parked changes") },
      call: (res, force) => api.BringParked(root, p.branch, p.at, res, force),
      done: () => {
        graphPick = "";
        toast(tn(p.files, "Brought {n} parked change here: it's in your changes.", "Brought {n} parked changes here: they're in your changes.") + reopen(), "ok", 8000);
      },
    });
  }
  // A set shown as a version (its files against the version it was made on).
  const parkedVersion = (p: ParkedSet): Version => ({ id: p.version, short: p.version.slice(0, 10), author: st?.author ?? "",
    time: p.since, message: tn(p.files, "{n} parked change", "{n} parked changes"), parents: [p.base], branches: [],
    authorId: "", inBranch: false, notHere: false, branch: p.branch, actor: null });
  let discardingParked = $state<ParkedSet | null>(null);
  async function discardParked() {
    const p = discardingParked!;
    discardingParked = null;
    try {
      await api.DiscardParked(root, p.branch, p.at);
      graphPick = "";
      toast(tn(p.files, "Discarded {n} parked change", "Discarded {n} parked changes"), "ok");
    } catch (e) {
      toast(errorText(e), "error");
    }
    await load();
  }

  // --- versions: go to, back to latest, keep, export ---

  const goAction = (id: string, discard: boolean, label: string): Action => ({
    name: "goto",
    call: (_res, force) => api.GoToVersion(root, id, discard, force),
    done: (r) => {
      toast((id === "latest" ? t("Back to the latest version") : t("Now on “{version}”", { version: label })) + reopen() + parkText(r), "ok", 9000);
      if (branchAfterGo === id) { branchAfterGo = ""; newBranch = ""; }
    },
  });
  // Back to an agent's step (StepsTimeline): as going to a version, Live's
  // check and all.
  function stepBack(session: string, n: number) {
    run({ name: "step-back", call: (_res, force) => api.StepBack(root, session, n, force),
      done: () => toast(t("The files are as at step {n}. They were kept as a step first.", { n }), "ok", 8000) });
  }

  // New branch from a version: go to it first (a branch starts where you
  // are), then name the branch.
  let branchAfterGo = $state("");
  function newBranchFrom(v: Version) {
    if (v.id === st?.head) { newBranch = ""; return; }
    branchAfterGo = v.id;
    goTo(v);
  }

  // Go to a version (null: back to the latest), asking first about
  // uncommitted changes.
  function goTo(v: Version | null) {
    if (v?.id !== branchAfterGo) branchAfterGo = ""; // going elsewhere: no new branch after it
    if (st?.changes.length && !st.parking) { // (parking: they wait for you there)
      leaving = { target: v, message: "" };
      return;
    }
    run(goAction(v?.id ?? "latest", false, titleOf(v?.message)));
  }

  async function commitThenGo() {
    const l = leaving!;
    leaving = null;
    let committed = false;
    await run({
      name: "save",
      message: l.message,
      call: (res, force) => api.Save(root, l.message, false, res, force, []),
      done: () => (committed = true),
    });
    if (committed) run(goAction(l.target?.id ?? "latest", false, titleOf(l.target?.message)));
  }

  function discardThenGo() {
    const l = leaving!;
    leaving = null;
    run(goAction(l.target?.id ?? "latest", true, titleOf(l.target?.message)));
  }

  function keepThisVersion() {
    const msg = (keepOpen ?? "").trim();
    keepOpen = null;
    run({
      name: "keep",
      call: (res) => api.KeepThisVersion(root, msg, res),
      done: () => toast(t("This version is now the latest"), "ok"),
    });
  }

  // Undo commit: asked first (UndoDialog), then done like a save: Live
  // closed, conflicts with later versions decided.
  let undoing = $state<Version | null>(null);
  function undoCommit(v: Version, msg: string, takeBack: boolean) {
    undoing = null;
    const version = titleOf(v.message) || v.short;
    if (takeBack) {
      run({
        name: "undo",
        call: () => api.TakeBackVersion(root, v.id, true),
        done: (r) => toast(r.action === "taken-back"
          ? t("“{version}” is gone from the history, yours and the team's. Its changes are back in your uncommitted changes.", { version })
          : t("“{version}” is gone from the history. Its changes are back in your uncommitted changes.", { version }), "ok", 9000),
      });
      return;
    }
    run({
      name: "undo",
      message: msg,
      merge: { kind: "undo", version },
      call: (res, force) => api.UndoCommit(root, v.id, msg, res, force),
      done: (r) => toast((r.action === "saved-locally" ? t("Undone: a new version takes back “{version}”", { version })
        : t("Undone and shared: a new version takes back “{version}”", { version })) + reopen(), "ok", 8000),
    });
  }

  async function exportVersion(v: Version) {
    const parent = await api.ChooseFolder(t("Where should the copy of this version go?"));
    if (!parent) return;
    busy = "export";
    try {
      const dir = await api.ExportVersion(root, v.id, parent);
      toast(t("Saved a copy of “{version}” as {folder}", { version: titleOf(v.message) || v.short, folder: dir }), "ok", 9000);
      api.ShowFolder(dir);
    } catch (e) {
      toast(errorText(e), "error", 9000);
    } finally {
      busy = "";
      progress = null;
    }
  }

  async function createBranch() {
    const name = (newBranch ?? "").trim();
    if (!name) return;
    busy = "branch";
    try {
      const go = branchSwitch || !!branchThenCommit;
      await api.CreateBranch(root, name, freeColor(st?.branches ?? []), go);
      newBranch = null;
      const msg = branchThenCommit;
      branchThenCommit = "";
      if (msg) {
        busy = "";
        await run({ ...saveAction(msg), done: (r) => { saveDone(r);
          toast(t("Your work is on the new branch “{branch}”; “{base}” is unchanged. Merge it when you're ready.", { branch: name, base: bl(st?.branch ?? "") }), "info", 9000); } });
        return;
      }
      toast(go ? t("Created “{branch}”. Versions you commit now go there.", { branch: name })
        : t("Created “{branch}”. You're still on “{base}”.", { branch: name, base: bl(st?.branch ?? "") }), "ok");
      await load();
      onchanged();
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      busy = "";
    }
  }

  // Shares the versions of a project that joined a team (the files aren't
  // committed: what isn't yet stays in Changes).
  function shareVersions() {
    shareAsk = false;
    run({
      name: "first-share",
      call: () => api.ShareVersions(root),
      done: (r) => {
        if (r.action === "cancelled-kept") toast(t("Stopped: your versions are on this computer, not shared yet"), "info");
        else if (r.action === "locked") toast(lockedText(r), "warn", 15000);
        else {
          toast(t("“{name}” is shared with {team}", { name: st?.name ?? folderName, team: st?.teamName || t("the team") }), "ok");
          autoIcon();
        }
      },
    });
  }

  // The team deleted the project while this copy points at it: point the
  // copy at the team it moved to (then share there), or bring it back.
  let deletedAsk = $state<DeletedInfo | null>(null);

  async function followMoved() {
    const d = deletedAsk!;
    deletedAsk = null;
    busy = "first-share";
    try {
      await api.FollowProject(root, d.movedToTeam);
    } catch (e) {
      toast(errorText(e), "error", 9000);
      busy = "";
      return;
    }
    busy = "";
    onchanged();
    await run({
      name: "first-share",
      call: () => api.ShareVersions(root),
      done: (r) => {
        if (r.action === "cancelled-kept") toast(t("Stopped: your versions are on this computer, not shared yet"), "info");
        else if (r.action === "locked") toast(lockedText(r), "warn", 15000);
        else toast(t("This copy is {team}'s now, and your versions are shared there", { team: d.movedTo }), "ok", 9000);
      },
    });
  }

  function restoreDeleted() {
    deletedAsk = null;
    run({
      name: "first-share",
      call: () => api.RestoreProject(root),
      done: (r) => {
        if (r.action === "cancelled-kept") toast(t("Stopped: your versions are on this computer, not shared yet"), "info");
        else if (r.action === "locked") toast(lockedText(r), "warn", 15000);
        else {
          toast(restoredText(), "ok", 9000);
          onchanged();
        }
      },
    });
  }

  // A share refused: someone else holds files it changes. Who holds what.
  function lockedText(r: Result): string {
    const list = (r.locks ?? []).map((l) => t("{file} ({name})", { file: l.path.slice(l.path.lastIndexOf("/") + 1), name: l.name || t("someone") }));
    return t("Committed on this computer, not shared: someone else is editing {files}. It's shared once they unlock them (commit again then).", { files: list.join(", ") });
  }

  // A commit refused: another workspace on this computer (an agent's)
  // holds files it changes. Who holds what.
  function agentLockedText(r: Result): string {
    const list = (r.locks ?? []).map((l) => t("{file} ({name})", { file: l.path.replace(/\/$/, "").slice(l.path.replace(/\/$/, "").lastIndexOf("/") + 1),
      name: holderName({ ...l, agent: true }, (k) => branchLabel(st?.branches ?? [], k)) }));
    return t("Not committed: {files} are held by an agent's workspace on this computer. Commit them once its work is merged, or break the lock in Files.", { files: list.join(", ") });
  }

  let folderName = $derived(root.split(/[\\/]/).pop()?.replace(/ Project$/, "") ?? root);
</script>

<svelte:window onfocus={() => { if (!busy && Date.now() - loadedAt > 3000) load(); }}
  onkeydown={(e) => { if (e.key === "F5" || ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === "r")) refresh(); }} />

{#if refreshing}
  <div class="refreshing" role="status" aria-live="polite"><span class="spinner" aria-hidden="true"></span>{t("Refreshing…")}</div>
{/if}

{#if loadError && !st && !busy}
  <div class="pad"><p class="error">{loadError}</p></div>
{:else if !st}
  <div class="preparing">
    <h1>{folderName}</h1>
    {#if busy === "first-share"}
      <p class="muted">{isLive ? t("Sharing with the team: R3V commits a first version and uploads it, samples included. Large projects can take a few minutes — you can keep using R3V meanwhile.")
        : t("Sharing with the team: R3V commits a first version and uploads it. Large projects can take a few minutes — you can keep using R3V meanwhile.")}</p>
    {:else}
      <p class="muted">{t("Reading the project…")}</p>
    {/if}
    {#if progress}<ProgressBar p={progress} />{/if}
  </div>
{:else}
  <div class="view">
    <div class="head">
    <ProjectHeader {st} team={teams.find((tm) => tm.id === st!.teamId)} {entry} {onteamsettings}>
      {#snippet notice()}
        <NoticeSlot st={st!} {progress} {busy} {looks} cancelling={!!cancelling[root]} oncancel={() => cancelSave(root)}
          onqueue={() => (queue.open = true)} onupdate={() => run(updateAction)}
          onpick={(id) => { tab = "overview"; graphPick = id; }} onpreview={openUpdatePreview} issues={issueKeys} {issue} />
      {/snippet}
    </ProjectHeader>
    {#snippet issue(mode: "lead" | "panel", keys: string[])}
    <ProjectBanners {mode} {keys} st={st!} {busy} {restorable} {missingSamples} onshare={shareVersions}
      onswitchmain={() => switchTo("main")} onrestorebranch={restoreGoneBranch}
      onrecover={() => run(recoverAction(false))}
      onpreset={setPreset} onbranchhere={() => putOnBranch(message || "")} onlatest={() => goTo(null)}
      oncombine={() => openCombine(message)} onnewbranch={() => (newBranch = "")}
      onkeep={() => (keepOpen = t("Back to “{version}”", { version: titleOf(st!.olderVersion!.message) || st!.olderVersion!.short }))}
      onupdate={() => run(updateAction)} onrestore={() => restoreSamples()} onopenrules={openRules} {loadError}
      onlockson={turnLocksOn} onlocksnotnow={locksNotNow} />
    {/snippet}


    <nav>
      <button class:on={tab === "overview"} onclick={() => (tab = "overview")}>
        {t("Versions")}{#if st.changes.length}<span class="dot" title={tn(st.changes.length, "{n} change not committed", "{n} changes not committed")}
          aria-label={tn(st.changes.length, "{n} change not committed", "{n} changes not committed")}></span>{/if}
      </button>
      <button class:on={tab === "files"} onclick={() => (tab = "files")}>{t("Files")}</button>
      {#if st.agentWorkspaces}
        <button class:on={tab === "agents"} onclick={() => (tab = "agents")}>
          {t("Workspaces")}{#if st.workspaceCount}<span class="count" title={tn(st.workspaceCount, "{n} workspace", "{n} workspaces")}>{st.workspaceCount}</span>{/if}
        </button>
      {/if}
      {#if settings}
        <button class:on={tab === "settings"} onclick={() => (tab = "settings")}
          title={st.rules.error ? `⚠ ${st.rules.error}` : undefined}>{t("Settings")}{#if st.rules.error} <span class="bad">⚠</span>{/if}</button>
      {:else}
        <button onclick={onsettings}>{t("Settings")}</button>
      {/if}
      {#if OLD_TABS}
        <span class="sep" aria-hidden="true"></span>
        <button class:on={tab === "changes"} onclick={() => (tab = "changes")}>
          {t("Changes")} {#if st.changes.length}<span class="count">{st.changes.length}</span>{/if}
        </button>
        <button class:on={tab === "history"} onclick={() => (tab = "history")}>{t("History")}</button>
      {/if}
    </nav>
    </div>

    {#snippet changesPanel(scope: "changes" | "all" | undefined, footer = false)}
      {#snippet summary()}<EditsSummary st={st!} />{/snippet}
      {#snippet commitBox()}<BuiltNote {root} st={st!} onrules={() => load()} /><CommitBox st={st!} bind:message {busy} {leftOut} oncommit={() => commit()} />{/snippet}
      <ChangesPanel {root} st={st!} {summary} commitBox={scope === "all" || footer ? undefined : commitBox} {scope} bind:excluded
        onrules={() => load()} ondiscard={(p) => (discardFile = p)}
        ondiscardall={() => (discardAllOpen = true)} ondiscardsome={(paths) => (discardSome = paths)}
        onrestore={(path, version, label, source) => (restoreFile = { path, version, label, source })} />
    {/snippet}

    {#snippet versionActions(v: Version)}
      {#if st!.remoteUrl && !st!.olderVersion && !v.inBranch && !incomingIds.has(v.id)}
        <button onclick={() => openVersionMerge(v)} title={t("Merge this version into the branch you are on")}><ActionIcon name="merge" />{t("Merge")}</button>
      {/if}
      {#if v.id !== st!.head && !incomingIds.has(v.id) && !v.notHere}
        <button onclick={() => goTo(v)} title={t("Put the project in the state of this version")}><ActionIcon name="goto" />{t("Go to")}</button>
      {/if}
      {#if !st!.olderVersion && v.inBranch && !incomingIds.has(v.id) && v.parents.length}
        <button onclick={() => (undoing = v)} title={t("Make a new version that takes back what this version changed")}><ActionIcon name="undo" />{t("Undo")}</button>
      {/if}
      {#if !v.notHere}
        <button onclick={() => exportVersion(v)} title={t("Save this version as a separate project folder")}><ActionIcon name="export" />{t("Export…")}</button>
      {/if}
      {#if st!.branchNames && !incomingIds.has(v.id)}
        <button onclick={() => (milestone = { version: v.id, label: `“${titleOf(v.message) || v.short}”` })}
          title={t("Give this version a name the whole team sees")}><ActionIcon name="flag" />{t("Milestone…")}</button>
      {/if}
    {/snippet}

    <main class:flush={tab !== "history"} class:reading inert={reading}>
      {#if tab === "overview"}
        <div class="overview" bind:clientWidth={overviewWidth}>
          <div class="graph-pane" style:right={float ? undefined : `${overviewWidth - graphWidth}px`}>
            <div class="graph-bar" bind:offsetHeight={graphBarH}>
              <BranchMenu {st} onswitch={switchTo} onmerge={openMergePreview} onnewbranch={() => (newBranch = "")}
                onsettings={(key) => (branchSettings = key)} onmilestone={(id) => (graphPick = id)} />
              <StepsTimeline {root} version={`${st.head} ${refreshKey} ${st.changes.length}`} busy={!!busy} onback={stepBack} />
            </div>
            {#snippet cardActions(v: Version)}
              <!-- only what can be done with this version, from here -->
              {@const isNew = incomingIds.has(v.id)}
              {#if v.id !== st!.head && !isNew && !v.notHere}
                <button onclick={() => goTo(v)} data-preview="goto"><ActionIcon name="goto" />{t("Go to this version")}</button>
              {/if}
              {#if st!.remoteUrl && !isNew && !v.notHere}
                <button onclick={() => newBranchFrom(v)} data-preview="branch"><ActionIcon name="branch" />{t("New branch from here")}</button>
              {/if}
              {#if st!.remoteUrl && !st!.olderVersion && !v.inBranch && !isNew}
                <button onclick={() => openVersionMerge(v)} data-preview="merge"><ActionIcon name="merge" />{t("Merge into current branch")}</button>
              {/if}
              {#if st!.branch !== "main" && st!.remoteUrl && !st!.olderVersion && !isNew && !inMain.has(v.id) && st!.branches.some((b) => b.name === "main")}
                <button onclick={() => mergeBackToMain(v)} data-preview="main"><ActionIcon name="merge" />{t("Merge back to main")}</button>
              {/if}
              {#if !st!.olderVersion && v.inBranch && !isNew && v.parents.length}
                <button class="danger-act" onclick={() => (undoing = v)}><ActionIcon name="undo" />{t("Undo this commit")}</button>
              {/if}
            {/snippet}
            {#snippet parkedActions(key: string)}
              {@const p = (st!.parked ?? []).find((x) => parkKey(x) === key)}
              {#if p}
                {#if !isHere(p) && st!.branches.some((b) => b.name === p.branch)}
                  <button onclick={() => returnTo(p)}><ActionIcon name="goto" />{t("Go to parked changes")}</button>
                {/if}
                <button onclick={() => bringHere(p)}><ActionIcon name="merge" />{t("Bring changes here")}</button>
                <button class="danger-act" onclick={() => (discardingParked = p)}>{t("Discard")}</button>
              {/if}
            {/snippet}
            <VersionGraph bind:this={graphRef} startView={graphStart} actions={cardActions} versions={st.history} branches={st.branches.map((b) => ({ name: b.name, latest: b.latest?.id ?? "", label: b.label, color: b.color, parent: b.parent, kind: b.kind }))}
              branch={st.branch} head={st.head} incoming={incomingIds} {looks} milestones={st.milestones ?? []} archived={(st.archivedNames ?? []).map((b) => ({ name: b.name, latest: "", label: b.label, color: b.color }))}
              onsettings={st.branchNames ? (key) => (branchSettings = key) : undefined}
              pending={st.changes.length} selected={shown} onselect={(id) => (graphPick = id)}
              parked={(st.parked ?? []).map((p) => ({ key: parkKey(p), base: p.base, files: p.files, since: p.since, where: placeOf(p) }))}
              {parkedActions} remember={root} top={graphBarH ? graphBarH + GRAPH_BAR_TOP : 0}
              reserve={float ? Math.max(0, overviewWidth - graphWidth - INSET) : 0} panelInset={GAP} />
          </div>
          {#if overviewWidth}<Splitter key="graph" def={0.36} width={overviewWidth} minLeft={280} minRight={520} />{/if}
          <div class="detail-pane" style:left="{graphWidth + (float ? 0 : GUTTER)}px" style:top="{INSET + GAP}px" style:right="{INSET + GAP}px" style:bottom="{INSET + GAP}px">
            <div class="band caption details-band">{t("Details")}</div>
            {#if shown === "pending"}
              <div class="pending-h">
                <strong>{t("Your changes")}</strong>
                <span class="faint">{t("not committed yet · on {branch}", { branch: bl(st.branch) })}</span>
                <span class="pending-steps"><StepsTimeline {root} version={`${st.head} ${refreshKey} ${st.changes.length}`} busy={!!busy} right onback={stepBack} /></span>
              </div>
              <div class="pending-body">{@render changesPanel("changes", true)}</div>
              <div class="panel-foot"><BuiltNote {root} {st} onrules={() => load()} /><CommitBox st={st} bind:message {busy} {leftOut} oncommit={() => commit()} inline /></div>
            {:else if shownParked}
              {@const p = shownParked}
              {@const gone = !st.branches.some((b) => b.name === p.branch)}
              {#snippet parkedActs()}
                {#if !isHere(p) && !gone}
                  <button class="primary" onclick={() => returnTo(p)} disabled={!!busy}><ActionIcon name="goto" />{t("Switch and bring back")}</button>
                {/if}
                <button onclick={() => bringHere(p)} disabled={!!busy}><ActionIcon name="merge" />{t("Bring changes here")}</button>
                <button class="danger-act" onclick={() => (discardingParked = p)} disabled={!!busy}>{t("Discard")}</button>
              {/snippet}
              <VersionDetail {root} v={parkedVersion(p)} actions={parkedActs}
                branch={gone ? t("from “{branch}”, deleted", { branch: p.branch }) : placeOf(p)} />
            {:else if shownVersion}
              {@const v = shownVersion}
              {#snippet acts()}{@render versionActions(v)}{/snippet}
              {#snippet marks()}
                {#each milestonesOf(v.id) as m (m.id)}
                  <button class="mark" title={m.note || t("Milestone")}
                    onclick={() => (milestone = { version: v.id, label: `“${titleOf(v.message) || v.short}”`, id: m.id, name: m.name, note: m.note })}>
                    <ActionIcon name="flag" />{m.name}</button>
                {/each}
              {/snippet}
              <VersionDetail {root} {v} branch={v.inBranch ? bl(st.branch) : v.branches.map(bl).join(", ")} actions={acts}
                marks={milestonesOf(v.id).length ? marks : undefined} />
            {:else}
              <p class="muted pad">{t("No versions yet. Commit your first version from the Changes tab.")}</p>
            {/if}
          </div>
        </div>
      {:else if tab === "files"}
        <FileExplorer {root} st={st} {looks} onrules={() => load()} ondiscard={(p) => (discardFile = p)}
          onrestore={(path, version, label, source) => (restoreFile = { path, version, label, source })} />
      {:else if tab === "agents" && st.agentWorkspaces}
        <div class="pane scroll">
          <AgentsView {root} name={st.name} guide={st.agentGuide} guideOld={st.agentGuideOld} branch={st.branch} branches={st.branches} version={`${st.head} ${st.branch} ${refreshKey}`} changes={st.changes.length}
            onmerge={mergeWorkspace} onopen={(p) => onopenproject?.(p)} onchanged={() => { load(); onchanged(); }} />
        </div>
      {:else if tab === "settings" && settings}
        <div class="pane scroll"><div class="settings">{@render settings()}</div></div>
      {:else if tab === "changes"}
        {@render changesPanel(undefined)}
      {:else if tab === "history"}
        <History {root} versions={st.history} head={st.head} incoming={incomingIds} latest={st.latest}
          ongoto={(v) => goTo(v)} onexport={exportVersion}
          onundo={!st.olderVersion ? (v) => (undoing = v) : undefined}
          onmerge={st.remoteUrl && !st.olderVersion ? openVersionMerge : undefined} />
      {/if}
    </main>


  </div>

  {#if shareAsk}
    <ShareVersionsDialog {st} onshare={shareVersions} onclose={() => (shareAsk = false)} />
  {/if}

  {#if deletedAsk}
    <DeletedProjectDialog d={deletedAsk} onfollow={followMoved} onrestore={restoreDeleted} onclose={() => (deletedAsk = null)} />
  {/if}

  {#if checkOpen}
    <Modal title={checkOpen === "downloaded" ? t("“{name}” is downloaded", { name: st.name }) : t("Project check")} onclose={() => (checkOpen = "")}>
      {#if checkOpen === "downloaded"}<p>{t("Can this computer open it? R3V looked:")}</p>{/if}
      <ProjectCheck {root} mode={checkOpen} onrestore={() => { checkOpen = ""; restoreSamples(); }} />
      {#snippet footer()}
        <button class="primary" onclick={() => (checkOpen = "")}>{t("OK")}</button>
      {/snippet}
    </Modal>
  {/if}

  {#if firstAsk}
    <FirstVersionDialog {st} bind:message onclose={() => (firstAsk = false)} oncommit={() => { firstAsk = false; commit(); }} />
  {/if}

  {#if combine}
    <CombineDialog {root} preview={combine.data} branch={bl(st.branch)} older={!!st.olderVersion} bind:message={combine.message} busy={!!busy}
      onclose={() => (combine = null)} oncombine={combineAndShare} onbranch={() => putOnBranch(combine!.message)} />
  {/if}

  {#if discardingParked}
    {@const p = discardingParked}
    <ConfirmDialog title={tn(p.files, "Discard {n} parked change?", "Discard {n} parked changes?")} danger confirm={t("Discard")}
      text={t("The changes parked on {place} will be lost. This can't be undone.", { place: placeOf(p) })}
      onconfirm={discardParked} onclose={() => (discardingParked = null)} />
  {/if}

  {#if recoverAsk}
    <RecoverDialog paths={recoverAsk} onclose={() => (recoverAsk = null)}
      onconfirm={() => { recoverAsk = null; run(recoverAction(true)); }} />
  {/if}

  {#if discardAllOpen}
    <ConfirmDialog title={t("Discard all your changes?")} danger confirm={t("Discard all")}
      text={tn(st.changes.length, "Your {n} uncommitted change will be lost: the project folder goes back to the version you're on. This can't be undone.",
        "All {n} uncommitted changes will be lost: the project folder goes back to the version you're on. This can't be undone.")}
      onconfirm={discardEverything} onclose={() => (discardAllOpen = false)} />
  {/if}

  {#if discardSome}
    {@const n = discardSome.length}
    <ConfirmDialog title={tn(n, "Discard {n} ticked change?", "Discard {n} ticked changes?")} danger confirm={t("Discard")}
      text={tn(n, "The file goes back to how it is in the version you're on. The unticked changes stay. This can't be undone.",
        "These {n} files go back to how they are in the version you're on. The unticked changes stay. This can't be undone.")}
      onconfirm={discardTicked} onclose={() => (discardSome = null)} />
  {/if}

  {#if restoreFile}
    {@const r = restoreFile}
    <ConfirmDialog title={t("Restore {file} from “{version}”?", { file: r.path.slice(r.path.lastIndexOf("/") + 1), version: r.label })}
      text={t("The file goes back to how it was in that version. The rest of the project stays as it is; commit when you're happy with it.")}
      warn={st.changes.some((c) => c.path === r.path) ? t("This file has uncommitted changes — they'll be replaced.") : ""}
      confirm={t("Restore")} onconfirm={restoreOneFile} onclose={() => (restoreFile = null)} />
  {/if}

  {#if discardFile}
    {@const movedFrom = st.changes.find((c) => c.path === discardFile)?.from}
    <ConfirmDialog title={t("Discard your changes to {file}?", { file: discardFile.slice(discardFile.lastIndexOf("/") + 1) })}
      text={movedFrom ? t("The file goes back to {path}, as it is in the version you're on. This can't be undone.", { path: movedFrom })
        : t("The file goes back as it is in the version you're on. This can't be undone.")}
      danger confirm={t("Discard changes")} onconfirm={discardOneFile} onclose={() => (discardFile = "")} />
  {/if}

  {#if rulesAsk && st?.rules.suggestions.length}
    <Modal title={t("Before you commit")} onclose={() => (rulesAsk = false)}>
      <p>{st.rules.suggestions.length === 1 ? t("R3V found a project of another tool in this one.") : t("R3V found projects of other tools in this one.")}
        {t("A project type leaves out what its tool makes again by itself (caches, backups), so that doesn't go up with the version.")}</p>
      {#each st.rules.suggestions as s (s.folder + s.preset)}
        <div class="suggestion"><RuleSuggestion {s} onpreset={(p) => setPreset(s, p)} /></div>
      {/each}
      {#snippet footer()}
        <button onclick={() => (rulesAsk = false)}>{t("Cancel")}</button>
        <button onclick={() => { rulesAsk = false; commit(false, true); }}>{t("Commit without these rules")}</button>
      {/snippet}
    </Modal>
  {/if}

  {#if untrackedConfirm}
    <CommitCheckDialog leaving={untrackedConfirm} warnings={commitWarnings} {restorable} {missingSamples}
      onclose={() => (untrackedConfirm = null)}
      oncommit={() => { untrackedConfirm = null; commit(true); }}
      onrestore={() => { untrackedConfirm = null; restoreSamples(true); }} />
  {/if}

  {#if preview}
    {@const p = preview}
    <PreviewDialog {root} keepsWork={p.run === updateAction && !!st.changes.length} title={p.title} preview={p.data} actionLabel={p.label} blocked={p.blocked} bind:message={mergeMessage}
      archive={p.archive ? `“${bl(p.archive)}”` : ""} bind:archiveAfter
      onclose={() => (preview = null)}
      onconfirm={() => { const action = p.run; preview = null; run(action); }} />
  {/if}

  {#if conflicts}
    {@const c = conflicts}
    {@const m = c.run.merge}
    <MergeDecisions conflicts={c.result.conflicts} ours={c.result.ours} theirs={c.result.theirs} combined={c.result.combined ?? []}
      kind={m?.kind ?? "update"} {root} project={st?.name ?? ""} me={st?.author ?? ""} ourBranch={st?.branch ?? ""}
      theirBranch={m?.kind === "merge" ? (m.branch ?? "") : ""} version={m?.version ?? ""} branches={st?.branches} {looks}
      onclose={() => (conflicts = null)}
      onresolve={(res) => { const { run: action, force } = c; conflicts = null; run(action, res, force); }} />
  {/if}

  {#if liveBlocked}
    {@const b = liveBlocked}
    <LiveBlockedDialog tool={st.tool} set={b.set} onclose={() => { liveBlocked = null; branchAfterGo = ""; }}
      oncontinue={() => { const { run: action, resolutions } = b; liveBlocked = null; run(action, resolutions); }} />
  {/if}

  {#if leaving}
    {@const l = leaving}
    <LeaveChangesDialog changes={st.changes.length} latest={!l.target} older={!!st.olderVersion} team={!!st.remoteUrl}
      bind:message={l.message} oncommit={commitThenGo} ondiscard={discardThenGo} onclose={() => { leaving = null; branchAfterGo = ""; }} />
  {/if}

  {#if undoing}
    {@const v = undoing}
    <UndoDialog {root} version={v} onclose={() => (undoing = null)} onundo={(msg, takeBack) => undoCommit(v, msg, takeBack)} />
  {/if}

  {#if keepOpen !== null}
    <PromptDialog title={t("Make this the latest version")} label={t("Describe it")} confirm={t("Make it the latest")}
      text={t("The older version you are on (with any changes you made) becomes a new version on top of the latest one. Nothing in the history is lost.")}
      bind:value={() => keepOpen ?? "", (v) => (keepOpen = v)} busy={!!busy}
      onconfirm={keepThisVersion} onclose={() => (keepOpen = null)} />
  {/if}

  {#if newBranch !== null}
    <PromptDialog title={t("New branch")} label={t("Branch name")} placeholder={st.branchNames ? t("Chorus idea") : "chorus-idea"} confirm={t("Create")}
      text={t("A branch is your own line of versions (e.g. to try an idea). The team keeps working on “{branch}”; merge back when you're happy.", { branch: bl(st.branch) })}
      bind:value={() => newBranch ?? "", (v) => (newBranch = v)} busy={busy === "branch"}
      onconfirm={createBranch} onclose={() => (newBranch = null)}>
      {#if !branchThenCommit}
        <label class="check"><input type="checkbox" bind:checked={branchSwitch} />{t("Switch to it now")}</label>
      {/if}
    </PromptDialog>
  {/if}

  {#if milestone}
    <MilestoneDialog {root} {...milestone} onchanged={load} onclose={() => (milestone = null)} />
  {/if}

  {#if branchSettings !== null}
    <BranchSettings {root} branch={branchSettings} branches={st.branches} history={st.history} onchanged={() => { load(); onchanged(); }} onclose={() => (branchSettings = null)} />
  {/if}

  {#if archiving}
    <ArchiveDialog {root} branch={archiving.branch} branches={st.branches} history={st.history} current={st.branch} merged={archiving.merged}
      onarchived={() => { load(); onchanged(); }} onclose={() => (archiving = null)} />
  {/if}
{/if}

<style>
  label.check { display: flex; align-items: center; gap: var(--sp-8); margin-top: var(--sp-12); color: var(--text); font-size: var(--fs-base); }
  .view { display: flex; flex-direction: column; gap: var(--pane-gap); height: 100%; background: var(--surface-gutter); }
  .head { flex: none; background: var(--surface-head); }
  .refreshing { position: fixed; inset: 0; z-index: var(--z-dialog); display: flex; align-items: center; justify-content: center; gap: var(--sp-10);
    background: var(--scrim); backdrop-filter: var(--scrim-blur); color: var(--text); font-size: var(--fs-md); animation: dim .12s ease-out; }
  @keyframes dim { from { opacity: 0; } }
  .refreshing .spinner { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--line); border-top-color: var(--accent);
    animation: turn .8s linear infinite; }
  @keyframes turn { to { transform: rotate(360deg); } }
  @media (prefers-reduced-motion: reduce) { .refreshing, .refreshing .spinner { animation: none; } }
  .pad { padding: var(--sp-24); }
  /* Same place as the loaded header's title, so nothing jumps. */
  .preparing { padding: var(--sp-18) var(--sp-24); max-width: 600px; }
  .error { color: var(--danger); }
  h1 { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  h1 { margin: 0 0 var(--sp-6); font-size: var(--fs-2xl); font-weight: var(--fw-semibold); }

  .suggestion { display: flex; align-items: center; gap: var(--sp-10); padding: var(--sp-10) 0; border-top: var(--border-width) solid var(--line); }
  .suggestion > :global(div:first-child) { flex: 1; }

  nav { display: flex; gap: var(--sp-4); padding: var(--sp-10) var(--sp-24) 0; border-bottom: var(--border-width) solid var(--pane-edge); }
  nav button { border: none; background: transparent; border-radius: var(--tab-radius) var(--tab-radius) 0 0; padding: var(--sp-8) var(--sp-14); color: var(--muted); border-bottom: 2px solid transparent;
    font-size: var(--tab-fs); text-transform: var(--tab-case); letter-spacing: var(--tab-spacing); }
  nav button.on { color: var(--text); border-bottom-color: var(--accent); }
  /* changes not committed yet: a dot by Versions (how many on hover) */
  nav .dot { display: inline-block; width: 7px; height: 7px; margin-left: var(--sp-6); vertical-align: 2px; border-radius: 50%; background: var(--accent); }

  main { flex: 1; overflow: auto; padding: var(--sp-16) var(--sp-24) var(--sp-32); }
  main.reading { opacity: .45; transition: opacity .2s; }
  main.flush { padding: 0; overflow: hidden; min-height: 0; }
  nav .sep { width: var(--border-width); align-self: stretch; margin: var(--sp-6) var(--sp-8); background: var(--line); }
  /* Overview: the graph, then the picked version (or your changes) and its files. */
  .overview { position: relative; height: 100%; min-height: 0; }
  /* The graph: one big card (dots 18px apart) filling the tab. */
  .graph-pane { position: absolute; inset: var(--pane-inset); display: flex; flex-direction: column; min-height: 0; overflow: hidden;
    border-radius: var(--pane-radius); background-color: var(--surface-graph); box-shadow: var(--shadow-card);
    background-image: var(--graph-ground); background-size: var(--graph-ground-size); }
  .graph-pane > :global(:last-child) { flex: 1; min-height: 0; }
  .graph-bar { position: absolute; top: var(--sp-14); left: var(--sp-16); z-index: var(--z-sticky); display: flex; flex-direction: column; align-items: flex-start; gap: var(--sp-6); }
  nav .bad { color: var(--warn); }
  /* how many workspaces, by Agents */
  nav .count { display: inline-block; min-width: 18px; margin-left: var(--sp-6); padding: 0 var(--sp-6); border-radius: var(--radius-pill);
    background: var(--hover); color: var(--muted); font-size: var(--fs-2xs); line-height: 18px; text-align: center; }
  /* The details float over the card: one see-through colour for all of it,
     parts set apart by lines, no frame. */
  .detail-pane { position: absolute; z-index: 2; display: flex; flex-direction: column; min-width: 0; min-height: 0; overflow: hidden;
    border-radius: var(--radius-xl); background: var(--surface-float); backdrop-filter: var(--float-filter); box-shadow: var(--shadow-float); }
  .detail-pane :global(.side), .detail-pane :global(.commit), .detail-pane :global(.head), .detail-pane :global(.detail-h) { background: transparent; }
  .detail-pane :global(.head) { position: static; }
  /* (Flat: the band across it; this look: a caption at its top) */
  .details-band { margin: calc(var(--sp-14) * (1 - var(--bleed))) calc(var(--sp-16) * (1 - var(--bleed))) 0; }
  .detail-pane :global(.side), .detail-pane :global(aside) { border-color: var(--line-strong); }
  .pending-h { display: flex; align-items: baseline; gap: var(--sp-10); padding: var(--sp-14) var(--sp-16);
    border-bottom: var(--border-width) solid var(--line-strong); }
  .pending-h strong { color: var(--accent); font-style: italic; font-size: var(--fs-lg); }
  .panel-foot { flex: none; padding: var(--sp-12) var(--sp-14); border-top: var(--border-width) solid var(--line-strong); }
  .pending-h .faint { font-size: var(--fs-sm); }
  .pending-steps { margin-left: auto; align-self: center; }
  .pending-body { flex: 1; min-height: 0; display: flex; flex-direction: column; }
  .pending-body > :global(*) { flex: 1; min-height: 0; }
  .settings { max-width: 680px; }
  /* Files and Settings: in a card like the Overview's graph */
  .pane { height: calc(100% - 2 * var(--pane-inset)); margin: var(--pane-inset); display: flex; flex-direction: column; min-height: 0; overflow: hidden;
    border-radius: var(--pane-radius); background-color: var(--surface-pane); box-shadow: var(--shadow-card); }
  .pane > :global(*) { flex: 1; min-height: 0; }
  .pane.scroll { display: block; overflow: auto; padding: var(--sp-20) var(--sp-24) var(--sp-32); }
  .pad { padding: var(--sp-16); }

</style>
