import { describe, expect, it } from "vitest";
import { branchGraph } from "./branchGraph";

// main: m3 (merges a2) - m2 - m1; alt: a2 - a1 from m1 (merged into m3);
// mine: y1 from m2, the branch you're on.
const versions = [
  { id: "y1", parents: ["m2"] },
  { id: "m3", parents: ["m2", "a2"] },
  { id: "a2", parents: ["a1"] },
  { id: "m2", parents: ["m1"] },
  { id: "a1", parents: ["m1"] },
  { id: "m1", parents: [] },
];
const branches = [{ name: "main", latest: "m3" }, { name: "alt", latest: "a2" }, { name: "mine", latest: "y1" }];

describe("branch graph", () => {
  const g = branchGraph(versions, branches, "mine", "main", "y1");
  const col = (id: string) => g.chainOf.get(id)!.col;
  it("puts main in the middle", () => expect([col("m1"), col("m2"), col("m3")]).toEqual([0, 0, 0]));
  it("puts branches to the right of where they were made, earlier ones nearer", () => expect([col("a1"), col("y1")]).toEqual([1, 2]));
  it("puts them in the same place wherever you are", () => {
    const there = branchGraph(versions, branches, "alt", "main", "a2");
    expect([there.chainOf.get("a1")!.col, there.chainOf.get("y1")!.col]).toEqual([1, 2]);
  });
  it("follows a branch down to where it split", () => expect(g.chainOf.get("a2")!.ids).toEqual(["a2", "a1"]));
  it("tells forks and merges from lines", () => {
    expect(g.edges).toContainEqual({ from: "a1", to: "m1", kind: "fork" });
    expect(g.edges).toContainEqual({ from: "m3", to: "a2", kind: "merge" });
    expect(g.edges).toContainEqual({ from: "m3", to: "m2", kind: "line" });
  });
  it("counts the columns on each side", () => expect([g.left, g.right]).toEqual([0, 2]));

  it("uses a column again below a branch that ended", () => {
    // b: b1 from m1 into m2 (merged); c: c1 from m3, later, in b's column.
    const g2 = branchGraph([
      { id: "c1", parents: ["m3"] }, { id: "m3", parents: ["m2"] }, { id: "x", parents: ["m3"] },
      { id: "m2", parents: ["m1", "b1"] }, { id: "b1", parents: ["m1"] }, { id: "m1", parents: [] },
    ], [{ name: "main", latest: "m3" }, { name: "c", latest: "c1" }, { name: "b", latest: "b1" }, { name: "x", latest: "x" }], "main");
    expect(g2.chainOf.get("b1")!.col).toBe(1);
    expect(g2.chainOf.get("c1")!.col).toBe(1);
  });

  it("draws a branch just made, with no versions of its own, from where it starts", () => {
    // idea: made from m2 (on main), nothing committed on it yet; you are on it.
    const g3 = branchGraph(versions, [...branches, { name: "idea", latest: "m2" }], "idea", "main", "m2");
    const idea = g3.chains.find((c) => c.name === "idea")!;
    expect(idea).toMatchObject({ empty: true, tip: "m2", ids: [], mine: true });
    expect(idea.col).toBeGreaterThan(0);
    expect(g3.chainOf.get("m2")!.main).toBe(true); // m2 stays on main
  });

  it("keeps a version of another branch on that branch when you go to it", () => {
    // x: x2 - x1 from m1; you are on main and went to x1.
    const g4 = branchGraph([
      { id: "x2", parents: ["x1"] }, { id: "m2", parents: ["m1"] }, { id: "x1", parents: ["m1"] }, { id: "m1", parents: [] },
    ], [{ name: "main", latest: "m2" }, { name: "x", latest: "x2" }], "main", "main", "x1");
    expect(g4.chainOf.get("x1")!.name).toBe("x");
    expect(g4.chainOf.get("x1")!.col).not.toBe(0);
    expect(g4.chains.filter((c) => c.name === "main")).toHaveLength(1);
  });

  it("puts your versions not shared yet on your branch's line", () => {
    // main on the team is m1; you committed m2 and m3 here.
    const g5 = branchGraph([{ id: "m3", parents: ["m2"] }, { id: "m2", parents: ["m1"] }, { id: "m1", parents: [] }],
      [{ name: "main", latest: "m1" }], "main", "main", "m3");
    expect(g5.chains).toHaveLength(1);
    expect(g5.chains[0].ids).toEqual(["m3", "m2", "m1"]);
  });

  it("draws two branches on the same newest version, each once", () => {
    const g6 = branchGraph(versions, [...branches, { name: "idea", latest: "m3" }], "idea", "main", "m3");
    expect(g6.chains.filter((c) => c.name === "main")).toHaveLength(1);
    expect(g6.chains.filter((c) => c.name === "idea")).toHaveLength(1);
    expect(g6.chainOf.get("m3")!.name).toBe("main");
  });

  it("keeps a version on the branch it was made on, children beside their parent", () => {
    // ideal: i1 - i2 from m1, made first; test (t1, from i1) and hello
    // (h1, from i2) made from it; you are on hello, whose line would
    // otherwise take i2 and i1 (followed down from h1).
    const vs = [
      { id: "h1", parents: ["i2"], branch: "hello" }, { id: "t1", parents: ["i1"], branch: "test" },
      { id: "i2", parents: ["i1"], branch: "ideal" }, { id: "i1", parents: ["m1"], branch: "ideal" },
      { id: "m1", parents: [], branch: "main" },
    ];
    const bs = [{ name: "main", latest: "m1" }, { name: "ideal", latest: "i2" }, { name: "test", latest: "t1", parent: "ideal" },
      { name: "hello", latest: "h1", parent: "ideal" }];
    const t = branchGraph(vs, bs, "hello", "main", "h1");
    expect(t.chainOf.get("i1")!.name).toBe("ideal");
    expect(t.chainOf.get("i2")!.name).toBe("ideal");
    const c = (id: string) => t.chainOf.get(id)!;
    expect(c("t1").parent).toBe(c("i1"));
    expect(c("h1").parent).toBe(c("i1"));
    expect([c("i1").col, c("t1").col, c("h1").col]).toEqual([1, 2, 3]);
    // and without the team saying parents: from where each starts
    const u = branchGraph(vs, bs.map(({ name, latest }) => ({ name, latest })), "main", "main", "m1");
    expect(u.chainOf.get("h1")!.parent!.name).toBe("ideal");
  });

  it("copes with a branch the team doesn't list yet, an empty history, loops and missing parents", () => {
    const g7 = branchGraph(versions, branches.filter((b) => b.name !== "mine"), "mine", "main", "y1");
    expect(g7.chainOf.get("y1")).toBeDefined();
    expect(branchGraph([], [], "main").chains).toEqual([]);
    const loop = branchGraph([{ id: "a", parents: ["b"] }, { id: "b", parents: ["a"] }, { id: "c", parents: ["gone"] }],
      [{ name: "main", latest: "a" }], "main", "main", "a");
    expect(loop.chainOf.size).toBe(3);
  });
  it("places branches in the order they were made, not a branch's whole family first", () => {
    // a: from m1, the oldest; dev: from m2; b: out of a, after dev was made.
    const g4 = branchGraph([
      { id: "b2", parents: ["b1"] }, { id: "b1", parents: ["a2"] }, { id: "d2", parents: ["d1"] }, { id: "d1", parents: ["m2"] },
      { id: "a2", parents: ["a1"] }, { id: "m2", parents: ["m1"] }, { id: "a1", parents: ["m1"] }, { id: "m1", parents: [] },
    ], [{ name: "main", latest: "m2" }, { name: "a", latest: "a2" }, { name: "dev", latest: "d2" }, { name: "b", latest: "b2" }], "main");
    expect(["a1", "d1", "b1"].map((id) => g4.chainOf.get(id)!.col)).toEqual([1, 2, 3]);
  });

  it("takes turns in a column or two for branches each made from where the last one ended", () => {
    // w1..w4 each start at the last one's end, each merged into dev, all
    // archived since (dev doesn't list them): not a step further out each.
    const g3 = branchGraph([
      { id: "d5", parents: ["d4", "w4b"], branch: "dev" }, { id: "w4b", parents: ["w4a"], branch: "w4" }, { id: "w4a", parents: ["w3b"], branch: "w4" },
      { id: "d4", parents: ["d3", "w3b"], branch: "dev" }, { id: "w3b", parents: ["w3a"], branch: "w3" }, { id: "w3a", parents: ["w2b"], branch: "w3" },
      { id: "d3", parents: ["d2", "w2b"], branch: "dev" }, { id: "w2b", parents: ["w2a"], branch: "w2" }, { id: "w2a", parents: ["w1b"], branch: "w2" },
      { id: "d2", parents: ["d1", "w1b"], branch: "dev" }, { id: "w1b", parents: ["w1a"], branch: "w1" }, { id: "w1a", parents: ["d1"], branch: "w1" },
      { id: "d1", parents: [], branch: "dev" },
    ], [{ name: "dev", latest: "d5" }], "dev", "dev");
    expect(["w1a", "w2a", "w3a", "w4a"].map((id) => g3.chainOf.get(id)!.col)).toEqual([1, 2, 1, 2]);
    // (gone, a line keeps the branch its versions say: its name and colour come from that)
    expect(g3.chainOf.get("w3a")).toMatchObject({ name: "", key: "w3" });
  });
});
