import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";

// A project's settings in its Settings tab: in tabs down the left (General,
// Branches, Rules, Workflow) as a team's are; the archived branches folded
// to their count; each branch's versions. Go bindings mocked.
const mocks = vi.hoisted(() => {
  const fns: Record<string, ReturnType<typeof vi.fn>> = {};
  const api = new Proxy(fns, { get: (o, k: string) => (o[k] ??= vi.fn(async () => null)) });
  return { fns, api };
});
const { api } = mocks;
vi.mock("./api", async (orig) => ({ ...(await orig<typeof import("./api")>()), api: mocks.api }));
vi.mock("./notify.svelte", () => ({ toast: vi.fn() }));

import ProjectSettings from "./ProjectSettings.svelte";
import BranchSettings from "./BranchSettings.svelte";
import type { Branch, TeamSummary } from "./api";

const team = { id: "t1", name: "Band", memberId: "m1", memberName: "Yi", hosted: true } as TeamSummary;
const p = { id: "p1", name: "Song", root: "C:/Song", status: "downloaded", branch: "main" };
const props = () => ({ p: p as never, team, inline: true, onclose: vi.fn(), onrenamed: vi.fn(), oncheck: vi.fn(),
  ondelete: vi.fn(), onunlink: vi.fn(), onlocate: vi.fn() });
const branch = (name: string, versions: number, over: Partial<Branch> = {}) =>
  ({ name, label: "", color: "", parent: "", current: false, latest: null, kind: "", owner: "", versions, ...over }) as Branch;

beforeEach(() => {
  for (const k of Object.keys(mocks.fns)) delete mocks.fns[k];
  localStorage.clear();
  api.ProjectInfo.mockResolvedValue({ branch: "main", tool: "Unity", rules: { applied: [], error: "" } });
  api.BranchList.mockResolvedValue({ names: true, branches: [branch("main", 12, { current: true }), branch("b-1", 1, { label: "lighting" })] });
  api.ArchivedBranches.mockResolvedValue([
    { name: "b-2", label: "old idea", color: "", by: "Mia", time: new Date().toISOString(), latest: null },
    { name: "b-3", label: "sketch", color: "", by: "", time: new Date().toISOString(), latest: null }]);
  api.ProjectWorkflow.mockResolvedValue({ team: true, agentsHere: false, canEdit: true, locks: true, teamLocksOn: false, teamKinds: [],
    ownLocks: null, all: [], teamAgents: { steps: true, prompts: true, agentLocks: true }, steps: null, prompts: null, agentLocks: null,
    mine: {}, rulesLocks: false });
});
afterEach(() => cleanup());

const nav = () => screen.getByRole("navigation", { name: "Project settings" });

describe("ProjectSettings in tabs", () => {
  it("groups its sections in tabs, and remembers the one picked", async () => {
    render(ProjectSettings, props());
    await waitFor(() => expect([...nav().querySelectorAll("button")].map((b) => b.textContent))
      .toEqual(["General", "Branches", "Rules", "Workflow"]));
    // General: the name, where it is, the checks and the danger zone
    expect(screen.getByLabelText("Project name")).toBeTruthy();
    expect(screen.getByText("Danger zone")).toBeTruthy();
    expect(screen.getByText("Check project…")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Rules…" })).toBeNull();
    await fireEvent.click(within(nav()).getByRole("button", { name: "Rules" }));
    expect(screen.getByRole("button", { name: "Rules…" })).toBeTruthy();
    expect(screen.queryByLabelText("Project name")).toBeNull();
    expect(localStorage.getItem("r3v.projectSettingsTab")).toBe("rules");
    await fireEvent.click(within(nav()).getByRole("button", { name: "Workflow" }));
    expect(await screen.findByRole("combobox", { name: "File locking" })).toBeTruthy();
  });

  it("opens on the tab picked last, once it's there", async () => {
    localStorage.setItem("r3v.projectSettingsTab", "branches");
    render(ProjectSettings, props());
    expect(await screen.findByText("lighting")).toBeTruthy();
    expect(within(nav()).getByRole("button", { name: "Branches" }).getAttribute("aria-current")).toBe("page");
  });

  it("has only General for a project not on this computer", () => {
    render(ProjectSettings, { ...props(), p: { ...p, root: "", status: "remote" } as never });
    expect([...nav().querySelectorAll("button")].map((b) => b.textContent)).toEqual(["General"]);
  });

  it("lists the branches with their versions, the archived ones folded to their count", async () => {
    render(ProjectSettings, props());
    await fireEvent.click(await within(nav()).findByRole("button", { name: "Branches" }));
    expect((await screen.findByText("lighting")).closest("button")!.textContent).toContain("1 version");
    expect(screen.getAllByTitle("Branch settings")[0].textContent).toContain("12 versions");
    const fold = await screen.findByRole("button", { name: /Archived \(2\)/ });
    expect(fold.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("old idea")).toBeNull();
    await fireEvent.click(fold);
    expect(fold.getAttribute("aria-expanded")).toBe("true");
    const list = screen.getByRole("list", { name: "Archived branches" });
    expect(within(list).getByText("sketch")).toBeTruthy();
    await fireEvent.click(within(list).getAllByRole("button", { name: "Unarchive" })[0]);
    await waitFor(() => expect(api.UnarchiveBranch).toHaveBeenCalledWith("C:/Song", "b-2"));
    await fireEvent.click(within(list).getAllByRole("button", { name: "Delete…" })[1]);
    expect(await screen.findByRole("dialog", { name: /Delete “sketch” for good/ })).toBeTruthy();
  });
});

// An Ableton Live project isn't offered the agents' guide when added: its
// Workflow tab offers it, until it has it.
describe("ProjectSettings: AI agents", () => {
  const workflow = async () => {
    render(ProjectSettings, props());
    await fireEvent.click(await within(nav()).findByRole("button", { name: "Workflow" }));
  };

  it("offers a Live project the guide for AI agents in Workflow", async () => {
    api.ProjectInfo.mockResolvedValue({ branch: "main", tool: "Ableton Live", rules: { applied: [], error: "" } });
    api.AgentGuide.mockResolvedValue("");
    api.AddAgentGuide.mockResolvedValue(["AGENTS.md", "CLAUDE.md"]);
    await workflow();
    await fireEvent.click(await screen.findByRole("button", { name: "Set up AI agents…" }));
    const ask = await screen.findByRole("dialog", { name: "Add a guide for AI agents?" });
    await fireEvent.click(within(ask).getByRole("button", { name: "Add the guide" }));
    await waitFor(() => expect(api.AddAgentGuide).toHaveBeenCalledWith("C:/Song"));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Set up AI agents…" })).toBeNull());
  });

  it("offers adding R3V's part to the project's own guide", async () => {
    api.ProjectInfo.mockResolvedValue({ branch: "main", tool: "Ableton Live", rules: { applied: [], error: "" } });
    api.AgentGuide.mockResolvedValue("theirs");
    await workflow();
    await fireEvent.click(await screen.findByRole("button", { name: "Set up AI agents…" }));
    expect(await screen.findByRole("dialog", { name: "Add R3V's part to the project's guide for AI agents?" })).toBeTruthy();
  });

  it("doesn't once it has the guide, nor for other kinds (asked when added)", async () => {
    api.ProjectInfo.mockResolvedValue({ branch: "main", tool: "Ableton Live", rules: { applied: [], error: "" } });
    api.AgentGuide.mockResolvedValue("has");
    await workflow();
    await screen.findByRole("combobox", { name: "File locking" });
    expect(screen.queryByRole("button", { name: "Set up AI agents…" })).toBeNull();
    cleanup();
    api.ProjectInfo.mockResolvedValue({ branch: "main", tool: "Unity", rules: { applied: [], error: "" } });
    api.AgentGuide.mockResolvedValue("");
    await workflow();
    await screen.findByRole("combobox", { name: "File locking" });
    expect(screen.queryByRole("button", { name: "Set up AI agents…" })).toBeNull();
  });
});

describe("BranchSettings", () => {
  it("says how many versions the branch has", () => {
    render(BranchSettings, { root: "C:/Song", branch: "b-1", branches: [branch("main", 12), branch("b-1", 3, { label: "lighting" })],
      onchanged: vi.fn(), onclose: vi.fn() });
    expect(screen.getByText("3 versions")).toBeTruthy();
  });
});

describe("ProjectSettings: Export", () => {
  const result = { folder: "D:/Song-git", first: true, commits: 12, versions: 30, waiting: 2, branches: 3, tags: 1, in_lfs: 4, left_out: 0, bytes: 1, downloaded: 0 };

  it("isn't there in a build without it", async () => {
    api.GitExportInfo.mockResolvedValue({ available: false, hasGit: true, folder: "", time: "", choice: null });
    render(ProjectSettings, props());
    await screen.findByText("Danger zone");
    await waitFor(() => expect(api.GitExportInfo).toHaveBeenCalled());
    expect(screen.queryByText("Export as a Git repository")).toBeNull();
  });

  it("says to install Git first when it isn't there", async () => {
    api.GitExportInfo.mockResolvedValue({ available: true, hasGit: false, folder: "", time: "", choice: null });
    render(ProjectSettings, props());
    expect(await screen.findByText(/Install Git \(git-scm.com\) first/)).toBeTruthy();
    expect((screen.getByRole("button", { name: "Export…" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("exports into a folder chosen, as chosen, then offers to export again there", async () => {
    api.GitExportInfo.mockResolvedValue({ available: true, hasGit: true, folder: "", time: "", choice: null });
    api.ChooseFolder.mockResolvedValue("D:/Song-git");
    api.ExportGit.mockResolvedValue(result);
    render(ProjectSettings, props());
    await fireEvent.click(await screen.findByRole("button", { name: "Export…" }));
    const dialog = screen.getByRole("dialog");
    expect((within(dialog).getByRole("button", { name: "Export" }) as HTMLButtonElement).disabled).toBe(true); // (no folder yet)
    await fireEvent.click(within(dialog).getByRole("button", { name: "Choose…" }));
    await waitFor(() => expect((within(dialog).getByLabelText("Folder") as HTMLInputElement).value).toBe("D:/Song-git"));
    // (only one branch's line: no archived branches with it)
    await fireEvent.click(within(dialog).getByLabelText(/Only one branch's line/));
    expect(within(dialog).queryByLabelText(/Archived branches too/)).toBeNull();
    expect((within(dialog).getByRole("combobox", { name: "Branch" }) as HTMLSelectElement).value).toBe("main");
    await fireEvent.click(within(dialog).getByLabelText(/Every version a commit/));
    await fireEvent.click(within(dialog).getByLabelText(/Archived branches too/));
    api.GitExportInfo.mockResolvedValue({ available: true, hasGit: true, folder: "D:/Song-git", time: new Date().toISOString(),
      choice: { full: true, archived: true, large: "lfs", largeAt: 52428800 } });
    await fireEvent.click(within(dialog).getByRole("button", { name: "Export" }));
    expect(api.ExportGit).toHaveBeenCalledWith("C:/Song", "D:/Song-git", { full: true, archived: true, line: "", large: "lfs", largeAt: 52428800 });
    expect(await within(dialog).findByText("12 commits and 3 branches written (30 versions).")).toBeTruthy();
    expect(within(dialog).getByText(/2 versions of agents' steps still going on/)).toBeTruthy();
    await fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(await screen.findByRole("button", { name: "Export again" })).toBeTruthy();
    api.ExportGitAgain.mockResolvedValue({ ...result, first: false, commits: 0 });
    await fireEvent.click(screen.getByRole("button", { name: "Export again" }));
    await waitFor(() => expect(api.ExportGitAgain).toHaveBeenCalledWith("C:/Song"));
  });
});
