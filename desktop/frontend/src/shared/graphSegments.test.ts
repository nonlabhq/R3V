import { describe, expect, it } from "vitest";
import { branchGraph } from "./branchGraph";
import { collapse, segmentRuns, spanText } from "./graphSegments";
import type { GraphVersion } from "./types";

// Which versions become one segment, and which always stay their own node.

const agent = { tool: "claude-code", model: "opus" };
const at = (min: number) => new Date(Date.UTC(2026, 9, 6, 10, min)).toISOString();
const ver = (id: string, parents: string[], branch: string, over: Partial<GraphVersion> = {}): GraphVersion => ({
  id, short: id, author: "Robin", authorId: "", time: at(0), message: id, parents, branch, actor: agent, ...over });

// main: m2 - m1 (a person's); lane/render: r8 … r1 off m1, an agent's, a minute apart.
function history(over: Record<string, Partial<GraphVersion>> = {}) {
  const lane = Array.from({ length: 8 }, (_, i) => 8 - i).map((n) =>
    ver(`r${n}`, [n === 1 ? "m1" : `r${n - 1}`], "lane/render", { time: at(n), ...over[`r${n}`] }));
  return [ver("m2", ["m1"], "main", { actor: null, time: at(20) }), ...lane, ver("m1", [], "main", { actor: null })];
}
const branches = [{ name: "main", latest: "m2" }, { name: "lane/render", latest: "r8" }];
function runs(vs: GraphVersion[], keep: string[] = [], bs: { name: string; latest: string }[] = branches) {
  return segmentRuns(vs, branchGraph(vs, bs, "main", "main", "m2"), new Set(keep));
}

describe("segments", () => {
  it("makes a run of an agent's versions one segment, the line's newest and oldest left out", () => {
    const [s, ...rest] = runs(history());
    expect(rest).toEqual([]);
    expect(s.ids).toEqual(["r7", "r6", "r5", "r4", "r3", "r2"]);
    expect(s).toMatchObject({ id: "seg:r2", key: "r2", branch: "lane/render", from: at(2), to: at(7) });
    expect(s.files).toBeUndefined(); // (the versions don't say)
  });

  it("keeps a person's versions, failed checks, merges, milestones and what the caller keeps their own", () => {
    expect(runs(history({ r5: { actor: null } })).map((s) => s.ids)).toEqual([["r4", "r3", "r2"]]); // (r7, r6: two)
    expect(runs(history({ r5: { check: "fail" } })).map((s) => s.ids)).toEqual([["r4", "r3", "r2"]]);
    expect(runs(history({ r4: { check: "running" } })).map((s) => s.ids)).toEqual([["r7", "r6", "r5"]]);
    // (a pass folds: an agent's merges carry the pass of what they bring in)
    expect(runs(history({ r4: { check: "pass" } })).map((s) => s.ids)).toEqual(runs(history({})).map((s) => s.ids));
    expect(runs(history(), ["r5"]).map((s) => s.ids)).toEqual([["r4", "r3", "r2"]]);
    expect(runs(history(), ["r4", "r6"])).toEqual([]); // (runs of two or one stay as they are)
    // r6 merges main's m1 in: a person's merge is its own node; an agent's
    // folds (it used to stay too, which kept integrating agents' runs short).
    expect(runs(history({ r6: { parents: ["r5", "m1"], actor: null } })).map((s) => s.ids)).toEqual([["r5", "r4", "r3", "r2"]]);
    const [merging] = runs(history({ r6: { parents: ["r5", "m1"] } }));
    expect(merging).toMatchObject({ ids: ["r7", "r6", "r5", "r4", "r3", "r2"], merges: 1 });
  });

  it("keeps where another branch starts; a version merged into another line folds", () => {
    // idea: i1 from r4; m2 merges r6 into main. (r6 used to stay too, as a
    // version merged out: now only where a branch starts does.)
    const vs = [ver("i1", ["r4"], "idea", { time: at(30) }), ...history().map((v) => (v.id === "m2" ? { ...v, parents: ["m1", "r6"] } : v))];
    const got = runs(vs, [], [...branches, { name: "idea", latest: "i1" }]);
    expect(got.map((s) => s.ids)).toEqual([["r7", "r6", "r5"]]); // (r3 and r2: two)
    expect(runs(vs.map((v) => (v.id === "i1" ? { ...v, parents: ["m1"] } : v)), [], [...branches, { name: "idea", latest: "i1" }])
      .map((s) => s.ids)).toEqual([["r7", "r6", "r5", "r4", "r3", "r2"]]);
  });

  it("cuts at the agent's steps, one segment per step", () => {
    const step = (s: string) => ({ step: s });
    const got = runs(history({ r7: step("b"), r6: step("b"), r5: step("b"), r4: step("a"), r3: step("a"), r2: step("a") }));
    expect(got.map((s) => s.ids)).toEqual([["r7", "r6", "r5"], ["r4", "r3", "r2"]]);
  });

  it("adds up the files changed when the versions say", () => {
    const [s] = runs(history({ r2: { files: 3 }, r3: { files: 2 } }));
    expect(s.files).toBe(5);
  });

  it("lays a closed segment out as one row, at its newest version's place, its child pointing at it", () => {
    const vs = history();
    const segs = runs(vs);
    const { rows, segs: closed } = collapse(vs, segs, new Set());
    expect(rows.map((r) => r.id)).toEqual(["m2", "r8", "seg:r2", "r1", "m1"]);
    expect(rows.find((r) => r.id === "r8")!.parents).toEqual(["seg:r2"]);
    expect(rows.find((r) => r.id === "seg:r2")!.parents).toEqual(["r1"]);
    expect(closed.has("seg:r2")).toBe(true);
    const g = branchGraph(rows, branches, "main", "main", "m2");
    expect(g.chainOf.get("seg:r2")!.name).toBe("lane/render");
    // opened: every version again, as it was given
    expect(collapse(vs, segs, new Set(["r2"])).rows).toBe(vs);
  });

  // The integration rhythm: an agent's lane commits a version, the
  // integrating agent merges it into dev, ten times over.
  // main: m1; dev: d0 from m1, then D1 … D10; lane: l1 from d0, then l2 … l10.
  function rhythm(n = 10, over: Record<string, Partial<GraphVersion>> = {}, more: GraphVersion[] = []) {
    const vs: GraphVersion[] = [ver("m1", [], "main", { actor: null }), ver("d0", ["m1"], "dev", { time: at(1) })];
    for (let k = 1; k <= n; k++) {
      vs.push(ver(`l${k}`, [k === 1 ? "d0" : `l${k - 1}`], "lane", { time: at(2 * k), ...over[`l${k}`] }));
      vs.push(ver(`D${k}`, [k === 1 ? "d0" : `D${k - 1}`, `l${k}`], "dev", { time: at(2 * k + 1), ...over[`D${k}`] }));
    }
    vs.push(...more);
    vs.sort((a, b) => b.time.localeCompare(a.time));
    const bs = [{ name: "main", latest: "m1" }, { name: "dev", latest: `D${n}` },
      { name: "lane", latest: [...vs].find((v) => v.branch === "lane")!.id },
      ...more.filter((v) => v.branch !== "lane").map((v) => ({ name: v.branch!, latest: v.id }))];
    return { vs, bs, g: branchGraph(vs, bs, "dev", "main", `D${n}`) };
  }
  // A graph to draw: every parent a row further down.
  function drawable(rows: { id: string; parents: string[] }[]) {
    const row = new Map(rows.map((r, i) => [r.id, i]));
    for (const r of rows) for (const p of r.parents) expect(row.get(p)!, `${r.id} → ${p}`).toBeGreaterThan(row.get(r.id)!);
  }

  it("folds an integration rhythm into two segments, one edge between them", () => {
    const { vs, bs, g } = rhythm();
    const segs = segmentRuns(vs, g, new Set());
    expect(segs.map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6", "D5", "D4", "D3", "D2", "D1"],
      ["l9", "l8", "l7", "l6", "l5", "l4", "l3", "l2"]]);
    expect(segs.map((s) => s.merges)).toEqual([9, 0]);
    const { rows } = collapse(vs, segs, new Set());
    expect(rows.map((r) => r.id)).toEqual(["D10", "l10", "seg:D1", "seg:l2", "l1", "d0", "m1"]);
    drawable(rows);
    const parents = new Map(rows.map((r) => [r.id, r.parents]));
    // dev's segment: its line, the lane's oldest (D1 merged it; its own node) and the lane's segment, once
    expect(parents.get("seg:D1")).toEqual(["d0", "l1", "seg:l2"]);
    expect(parents.get("D10")).toEqual(["seg:D1", "l10"]);
    expect(parents.get("seg:l2")).toEqual(["l1"]);
    const laid = branchGraph(rows, bs, "dev", "main", "D10");
    expect(laid.edges.filter((e) => e.from === "seg:D1" && e.to === "seg:l2")).toEqual([{ from: "seg:D1", to: "seg:l2", kind: "merge" }]);
    expect(laid.chainOf.get("seg:D1")!.name).toBe("dev");
    expect(laid.chainOf.get("seg:l2")!.name).toBe("lane");
  });

  it("splits the integration run at a person's merge", () => {
    const { vs, g } = rhythm(10, { D5: { actor: null } });
    const segs = segmentRuns(vs, g, new Set());
    expect(segs.filter((s) => s.branch === "dev").map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6"], ["D4", "D3", "D2", "D1"]]);
    // (the lane is cut where it's merged above a segment of dev's: l5, merged by the person, between)
    expect(segs.filter((s) => s.branch === "lane").map((s) => s.ids)).toEqual([["l9", "l8", "l7", "l6"], ["l4", "l3", "l2"]]);
    drawable(collapse(vs, segs, new Set()).rows);
  });

  it("keeps where a new branch starts in the integration run", () => {
    const { vs, g } = rhythm(10, {}, [ver("f1", ["D5"], "fix", { time: at(40) })]);
    const segs = segmentRuns(vs, g, new Set());
    expect(segs.filter((s) => s.branch === "dev").map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6"], ["D4", "D3", "D2", "D1"]]);
    drawable(collapse(vs, segs, new Set()).rows);
  });

  it("cuts a lane that went on after its last merge, so no edge points up", () => {
    // The lane goes on to l15 after dev's last merge of it (D9, dev's newest).
    const { vs, g } = rhythm(9, {}, Array.from({ length: 6 }, (_, i) => ver(`l${10 + i}`, [`l${9 + i}`], "lane", { time: at(30 + i) })));
    const segs = segmentRuns(vs, g, new Set());
    // (l9, merged by D9 above dev's segment, its own node between the lane's two)
    expect(segs.map((s) => s.ids)).toEqual([["l14", "l13", "l12", "l11", "l10"], ["l8", "l7", "l6", "l5", "l4", "l3", "l2"],
      ["D8", "D7", "D6", "D5", "D4", "D3", "D2", "D1"]]);
    drawable(collapse(vs, segs, new Set()).rows);
  });

  it("opens either side of the integration rhythm", () => {
    const { vs, g } = rhythm();
    // The lane opened: dev stays folded, an edge from it to each lane version it merged.
    let segs = segmentRuns(vs, g, new Set(), undefined, new Set(["l2"]));
    let { rows } = collapse(vs, segs, new Set(["l2"]));
    expect(rows.map((r) => r.id)).toEqual(["D10", "l10", "seg:D1", "l9", "l8", "l7", "l6", "l5", "l4", "l3", "l2", "l1", "d0", "m1"]);
    expect(rows.find((r) => r.id === "seg:D1")!.parents).toEqual(["d0", "l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8", "l9"]);
    drawable(rows);
    // dev opened: each merge is drawn at its own row, between the lane's
    // versions, so the lane (merged version by version) can't fold.
    segs = segmentRuns(vs, g, new Set(), undefined, new Set(["D1"]));
    expect(segs.map((s) => s.key)).toEqual(["D1"]);
    ({ rows } = collapse(vs, segs, new Set(["D1"])));
    expect(rows).toBe(vs);
  });

  // What the view shows decides: lanes folded away (or out of the range)
  // make nothing on dev a merge, a branch's start or a cut.
  function hidden(vs: GraphVersion[], bs: { name: string; latest: string }[], lanes: string[], head = "D10") {
    const shown = vs.filter((v) => !lanes.includes(v.branch!));
    const sb = bs.filter((b) => !lanes.includes(b.name));
    return { shown, segs: segmentRuns(shown, branchGraph(shown, sb, "dev", "main", head), new Set()) };
  }

  it("folds an integration line whose lanes are all hidden into one segment", () => {
    // fix starts from D5, the lane is merged ten times: both hidden
    const { vs, bs } = rhythm(10, {}, [ver("f1", ["D5"], "fix", { time: at(40) })]);
    const { shown, segs } = hidden(vs, bs, ["lane", "fix"]);
    expect(segs.map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6", "D5", "D4", "D3", "D2", "D1"]]);
    expect(segs[0].merges).toBe(9); // (still merges: "dev · 9 merges")
    const { rows } = collapse(shown, segs, new Set());
    expect(rows.map((r) => r.id)).toEqual(["D10", "seg:D1", "d0", "m1"]);
    // (no edge to what is hidden)
    expect(rows.find((r) => r.id === "seg:D1")!.parents).toEqual(["d0"]);
    expect(rows.find((r) => r.id === "D10")!.parents).toEqual(["seg:D1"]);
    drawable(rows);
    // the fix shown again: where it starts is its own node, as before
    expect(hidden(vs, bs, ["lane"]).segs.map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6"], ["D4", "D3", "D2", "D1"]]);
  });

  it("goes on past a version whose parents are all hidden", () => {
    // D5 came straight from the lane's l5 (its only parent), the lane hidden
    const { vs, bs } = rhythm(10, { D5: { parents: ["l5"] } });
    expect(hidden(vs, bs, ["lane"]).segs.map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6", "D5", "D4", "D3", "D2", "D1"]]);
  });

  it("still splits the integration line at a person's merge, the lanes hidden", () => {
    const { vs, bs } = rhythm(10, { D5: { actor: null } });
    expect(hidden(vs, bs, ["lane"]).segs.map((s) => s.ids)).toEqual([["D9", "D8", "D7", "D6"], ["D4", "D3", "D2", "D1"]]);
  });

  it("says how long a segment took, short", () => {
    expect(spanText(at(0), at(2), "en")).toBe("2m");
    expect(spanText(at(0), at(0), "en")).toBe("1m");
    expect(spanText("2026-10-06T10:00:00Z", "2026-10-06T12:10:00Z", "en")).toBe("2h");
    expect(spanText("2026-10-01T10:00:00Z", "2026-10-06T10:00:00Z", "en")).toBe("5d");
  });
});
