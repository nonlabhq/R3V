// What the page leaves for itself as it goes and finds again as it comes
// back: put away in the tray, R3V lets go of the page (main.go: its memory
// goes with it) and loads it again when it's shown. Each part (the version
// picked, where the graph was, the folder in Files) is asked for as the
// page goes, kept on this computer a day at most, and read once.

const KEY = "r3v.resume";
const KEEP_MS = 24 * 3600_000;

type Saved = { at: number; parts: Record<string, unknown> };

const givers = new Map<string, () => unknown>();

let found: Record<string, unknown> = (() => {
  try {
    const s = JSON.parse(localStorage.getItem(KEY) ?? "null") as Saved | null;
    localStorage.removeItem(KEY);
    return s && Date.now() - s.at < KEEP_MS ? s.parts ?? {} : {};
  } catch {
    return {};
  }
})();

/** The part the page left as it went (once: then it's gone). */
export function resumed<T>(part: string): T | undefined {
  const v = found[part] as T | undefined;
  delete found[part];
  return v;
}

/** Gives part as the page goes (give says it then); the returned function
 * stops it (a component gone). */
export function leaving(part: string, give: () => unknown): () => void {
  givers.set(part, give);
  return () => {
    if (givers.get(part) === give) givers.delete(part);
  };
}

/** Keeps what the parts say now (the page going). */
export function keepResume() {
  const parts: Record<string, unknown> = {};
  for (const [k, give] of givers) {
    try {
      const v = give();
      if (v !== undefined) parts[k] = v;
    } catch {
      // (that part isn't kept)
    }
  }
  try {
    localStorage.setItem(KEY, JSON.stringify({ at: Date.now(), parts } satisfies Saved));
  } catch {
    // not kept: the page comes back as it starts
  }
}

/** Forgets what was found (tests). */
export function resetResume() {
  found = {};
  givers.clear();
}

if (typeof window !== "undefined") window.addEventListener("pagehide", keepResume);
