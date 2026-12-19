import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";

// The team's settings page (docs/design/team-settings.md): in tabs
// (General, Activity, Usage, Workflow, whose settings are its own:
// agents', R3V Cloud's file locks); with the Go bindings mocked.
const mocks = vi.hoisted(() => {
  const fns: Record<string, ReturnType<typeof vi.fn>> = {};
  const api = new Proxy(fns, { get: (o, k: string) => (o[k] ??= vi.fn(async () => null)) });
  return { fns, api };
});
const { api } = mocks;
vi.mock("./api", async (orig) => ({ ...(await orig<typeof import("./api")>()), api: mocks.api }));

import TeamSettings from "./TeamSettings.svelte";
import type { TeamSummary } from "./api";

const team = (over: Partial<TeamSummary> = {}) =>
  ({ id: "t1", name: "Band", memberId: "m1", memberName: "Yi", isStorage: true, ...over }) as TeamSummary;
const props = (over = {}) => ({ team: team(), inline: true, reload: vi.fn(async () => {}), onclose: vi.fn(), ...over });

beforeEach(() => {
  for (const k of Object.keys(mocks.fns)) delete mocks.fns[k];
  localStorage.clear();
  api.TeamMembers.mockResolvedValue([{ id: "m1", name: "Yi" }, { id: "m2", name: "Mia" }]);
  api.TeamWorkflow.mockResolvedValue({ canEdit: true, locks: false, locksOn: false, kinds: [], all: [],
    agents: { steps: true, prompts: true, agentLocks: true }, overrides: [] });
});
afterEach(() => cleanup());

describe("TeamSettings", () => {
  it("shows General and Workflow as tabs, the team's members in General, and remembers the tab", async () => {
    render(TeamSettings, props({ tabs: true, workflowTab: true }));
    const nav = screen.getByRole("navigation", { name: "Team settings" });
    expect(nav.textContent).toContain("General");
    expect(await screen.findByText("Mia")).toBeTruthy(); // (a team on its own storage: who has shared)
    await fireEvent.click(screen.getByRole("button", { name: "Workflow" }));
    expect(await screen.findByText(/File locking needs a team on R3V Cloud/)).toBeTruthy();
    expect(screen.queryByText("Mia")).toBeNull();
    expect(localStorage.getItem("r3v.teamSettingsTab")).toBe("workflow");
  });

  it("has no Workflow tab without its settings (Stable)", () => {
    render(TeamSettings, props({ tabs: true }));
    const nav = screen.getByRole("navigation", { name: "Team settings" });
    expect([...nav.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["General", "Activity", "Usage"]);
  });

  it("offers storage cleanup to those who may, on R3V Cloud too, and names the projects it left", async () => {
    const hosted = { isStorage: false, hosted: true };
    render(TeamSettings, props({ team: team({ ...hosted, canCleanUp: false }) }));
    expect(screen.queryByText("Storage cleanup")).toBeNull(); // (a member)
    cleanup();
    api.CleanUpStorage.mockResolvedValue({ versions: 3, stored: 9, unused: 0, unusedBytes: 0, due: 0, dueBytes: 0, deleted: 0,
      deletedBytes: 0, nextCleanup: "", skipped: [{ name: "Song", reason: "version 1234 can't be read" }] });
    render(TeamSettings, props({ team: team({ ...hosted, canCleanUp: true }) }));
    expect(screen.getByText("Storage cleanup")).toBeTruthy();
    expect(screen.getByText(/left by uploads that stopped, or by big files uploaded early/)).toBeTruthy();
    await fireEvent.click(screen.getByRole("button", { name: "Find unused files" }));
    expect(await screen.findByText("Song wasn't cleaned up: version 1234 can't be read")).toBeTruthy();
    expect(api.CleanUpStorage).toHaveBeenCalledWith("t1", false);
  });

  it("offers uploading big files early on R3V Cloud too, without the setup a team's own storage keeps", async () => {
    render(TeamSettings, props({ team: team({ isStorage: false, hosted: true, canPreupload: true, preupload: true }) }));
    expect(screen.getByText("Uploads")).toBeTruthy();
    expect(screen.queryByText("Share my setup with the team")).toBeNull();
    const box = screen.getByRole("checkbox", { name: "Upload big files in the background" }) as HTMLInputElement;
    expect(box.checked).toBe(true);
    await fireEvent.click(box);
    expect(api.SetPreupload).toHaveBeenCalledWith("t1", false);
  });
});
