import { beforeEach, describe, expect, it, vi } from "vitest";

// What the page leaves as it goes (put away in the tray) and finds again.
describe("resume", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.resetModules();
  });

  it("keeps what each part says as the page goes, and gives it back once", async () => {
    const one = await import("./resume");
    let pick = "v2";
    const stop = one.leaving("pick:C:/Song", () => pick);
    one.leaving("graph:C:/Song", () => undefined); // (nothing to keep)
    pick = "v3";
    window.dispatchEvent(new Event("pagehide"));
    stop();
    vi.resetModules(); // (the page loaded again)
    const back = await import("./resume");
    expect(back.resumed("pick:C:/Song")).toBe("v3");
    expect(back.resumed("pick:C:/Song")).toBeUndefined(); // (once)
    expect(back.resumed("graph:C:/Song")).toBeUndefined();
    expect(localStorage.getItem("r3v.resume")).toBeNull(); // (read: gone)
  });

  it("forgets what is older than a day", async () => {
    localStorage.setItem("r3v.resume", JSON.stringify({ at: Date.now() - 25 * 3600_000, parts: { "pick:C:/Song": "v1" } }));
    const { resumed } = await import("./resume");
    expect(resumed("pick:C:/Song")).toBeUndefined();
  });
});
