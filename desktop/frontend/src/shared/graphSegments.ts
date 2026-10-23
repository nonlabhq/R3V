import type { BranchGraph } from "./branchGraph";
import type { GraphVersion } from "./types";

// Segments: agents commit often (hundreds of versions in an afternoon), so
// a run of an agent's versions on one branch's line is drawn as one node
// ("lane/render · 47 versions · 2h"), opened by a click. An agent's merges
// and versions merged into another line fold too: a lane an integrating
// agent merges into dev a version or two at a time folds on both sides,
// one edge between the two. What tells the story of the project always
// stays a node of its own: where a branch starts, merges made by a person,
// milestones, versions whose checks failed, a person's versions, each line's newest
// and oldest, and what the caller keeps (the version you are on, the one
// picked…).

export type Segment = {
  id: string;     // "seg:" + key: its row in the graph
  key: string;    // its oldest version's id (stays as the run grows at the top)
  ids: string[];  // its versions, newest first
  branch: string; // the branch they were made on
  from: string;   // the oldest one's time, and the newest one's
  to: string;
  files?: number; // files changed, summed over its versions (when the versions say)
  merges: number; // how many of its versions are merges
};

// (the fewest versions worth a segment: two would hide only one row)
export const MIN_RUN = 3;

/** The runs of versions that can be one node each, in the graph g drawn
 * from versions. keep: versions that stay their own nodes; open: the keys
 * of segments opened (drawn as their versions). */
export function segmentRuns(given: GraphVersion[], g: BranchGraph, keep: Set<string>, min = MIN_RUN,
  open: Set<string> = new Set()): Segment[] {
  // Segments follow what the view shows: versions are those drawn (lanes
  // folded away or out of the range are not), and a parent hidden from it
  // makes nothing a merge, a branch's start or a cut. Hidden, the many
  // merges of folded lanes into dev are dev's own line, and fold.
  const shown = new Set(given.map((v) => v.id));
  const merges = new Set(given.filter((v) => v.parents.length > 1).map((v) => v.id));
  const versions = given.map((v) => (v.parents.every((p) => shown.has(p)) ? v : { ...v, parents: v.parents.filter((p) => shown.has(p)) }));
  const byID = new Map(versions.map((v) => [v.id, v]));
  // Where a branch's line starts: what its oldest version comes out of.
  const bases = new Set<string>();
  for (const c of g.chains) {
    const from = c.ids.length ? byID.get(c.ids[c.ids.length - 1])?.parents[0] : undefined;
    if (from !== undefined && g.chainOf.get(from) !== c) bases.add(from);
  }
  let runs: GraphVersion[][] = [];
  for (const c of g.chains) {
    const last = c.ids[c.ids.length - 1];
    // (a person's merge is a person's version: its own node; a passed check
    // folds: an agent's merges carry the pass of what they bring in, nearly all of them)
    const stays = (v: GraphVersion) => keep.has(v.id) || bases.has(v.id) || !v.actor
      || (!!v.check && v.check !== "pass") || v.id === c.tip || v.id === last;
    let run: GraphVersion[] = [];
    const flush = () => {
      if (run.length >= min) runs.push(run);
      run = [];
    };
    for (const id of c.ids) {
      const v = byID.get(id);
      if (!v || stays(v)) { flush(); continue; }
      const prev = run[run.length - 1];
      // (one line, one step: a run is cut where the agent's step changes;
      // a version whose parents are all hidden goes on from the one below)
      if (prev && ((prev.parents.length && prev.parents[0] !== id) || (prev.step ?? "") !== (v.step ?? ""))) flush();
      run.push(v);
    }
    flush();
  }
  runs = untangle(versions, runs, min, open);
  return runs.map((run) => {
    const files = run.some((v) => v.files !== undefined) ? run.reduce((n, v) => n + (v.files ?? 0), 0) : undefined;
    const key = run[run.length - 1].id;
    // (merges counted as they are, their other side shown or not: "dev · 9 merges")
    return { id: "seg:" + key, key, ids: run.map((v) => v.id), branch: run[0].branch, from: run[run.length - 1].time,
      to: run[0].time, ...(files !== undefined ? { files } : {}), merges: run.filter((v) => merges.has(v.id)).length };
  });
}

// A closed segment is drawn at its newest version's row, so what was made
// from its versions on another line (a merge of them) must be drawn above
// that row, or its edge would point up. Where it isn't (the lane went on
// after dev's last merge of it, dev's segment opened), the run is cut
// there, the versions newer than that child a run of their own. Cutting
// only moves segments down, so it is repeated until nothing is cut.
function untangle(versions: GraphVersion[], runs: GraphVersion[][], min: number, open: Set<string>): GraphVersion[][] {
  if (!runs.length) return runs;
  const row = new Map(versions.map((v, i) => [v.id, i]));
  const children = new Map<string, string[]>();
  for (const v of versions) for (const p of v.parents) children.set(p, [...(children.get(p) ?? []), v.id]);
  const closed = (r: GraphVersion[]) => !open.has(r[r.length - 1].id);
  for (;;) {
    const runOf = new Map<string, GraphVersion[]>();
    for (const r of runs) if (closed(r)) for (const v of r) runOf.set(v.id, r);
    const drawn = (id: string) => row.get(runOf.get(id)?.[0].id ?? id)!;
    let cut: { r: GraphVersion[]; at: number } | undefined;
    for (const r of runs) {
      if (!closed(r)) continue;
      const top = row.get(r[0].id)!;
      let at = -1;
      for (const v of r) for (const c of children.get(v.id) ?? []) {
        if (runOf.get(c) === r) continue;
        const d = drawn(c);
        if (d >= top && d > at) at = d;
      }
      if (at >= 0) { cut = { r, at }; break; }
    }
    if (!cut) return runs;
    const { r, at } = cut;
    const parts = [r.filter((v) => row.get(v.id)! < at), r.filter((v) => row.get(v.id)! > at)].filter((p) => p.length >= min);
    runs = runs.flatMap((x) => (x === r ? parts : [x]));
  }
}

/** What the graph lays out: the versions, each closed segment one row in
 * place of its versions (at its newest one's row: what comes out of it is
 * above, what it comes from below), parents pointing at it. A segment's
 * parents are its versions' from outside it, the line it comes out of
 * first; parents in one segment are one, so the many merges between two
 * folded runs are one edge. */
export function collapse<V extends GraphVersion>(versions: V[], segments: Segment[], open: Set<string>):
  { rows: { id: string; parents: string[]; branch: string }[]; segs: Map<string, Segment> } {
  const segs = new Map<string, Segment>();
  const into = new Map<string, Segment>();
  for (const s of segments) {
    if (open.has(s.key)) continue;
    segs.set(s.id, s);
    for (const id of s.ids) into.set(id, s);
  }
  if (!segs.size) return { rows: versions, segs };
  const parentsOf = new Map(versions.filter((v) => into.has(v.id)).map((v) => [v.id, v.parents]));
  const shown = new Set(versions.map((v) => v.id));
  const pointed = (parents: string[], self = "") => {
    const out: string[] = [];
    for (const p of parents) {
      // (a parent the view hides isn't where a segment comes out of)
      if (!shown.has(p)) continue;
      const q = into.get(p)?.id ?? p;
      if (q !== self && !out.includes(q)) out.push(q);
    }
    return out;
  };
  const rows: { id: string; parents: string[]; branch: string }[] = [];
  for (const v of versions) {
    const s = into.get(v.id);
    if (s) {
      // (oldest first: its first parent is where the run comes out of)
      if (s.ids[0] === v.id) rows.push({ id: s.id, parents: pointed([...s.ids].reverse().flatMap((id) => parentsOf.get(id) ?? []), s.id), branch: s.branch });
      continue;
    }
    rows.push(v.parents.some((p) => into.has(p)) ? { ...v, parents: pointed(v.parents) } : v);
  }
  return { rows, segs };
}

/** How long a segment took, short ("2h", "2 小時"). */
export function spanText(from: string, to: string, lang: string): string {
  const ms = Math.max(0, Date.parse(to) - Date.parse(from));
  if (isNaN(ms)) return "";
  const m = ms / 60_000;
  const [n, unit] = m < 60 ? [Math.max(1, Math.round(m)), "minute"] : m < 48 * 60 ? [Math.round(m / 60), "hour"] : [Math.round(m / 1440), "day"];
  try {
    return new Intl.NumberFormat(lang, { style: "unit", unit, unitDisplay: "narrow" }).format(n);
  } catch {
    return `${n}${unit[0]}`;
  }
}
