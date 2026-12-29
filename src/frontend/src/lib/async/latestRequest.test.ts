import { describe, expect, it, vi } from "vitest";
import { LatestRequest } from "./latestRequest";

describe("LatestRequest", () => {
  it("lets only the latest generation commit", () => {
    const requests = new LatestRequest();
    const older = requests.begin();
    const newer = requests.begin();

    expect(requests.isCurrent(older)).toBe(false);
    expect(requests.isCurrent(newer)).toBe(true);
  });

  it("invalidates an outstanding generation during cleanup", () => {
    const requests = new LatestRequest();
    const pending = requests.begin();

    requests.invalidate();

    expect(requests.isCurrent(pending)).toBe(false);
  });

  it("cancels only the active call and releases it on completion", async () => {
    const requests = new LatestRequest();
    const first = vi.fn(async () => { throw new Error("already finished"); });
    const second = vi.fn();
    const older = requests.track(requests.begin(), Object.assign(Promise.resolve(1), { cancel: first }));
    const newer = requests.track(requests.begin(), Object.assign(Promise.resolve(2), { cancel: second }));
    expect(first).toHaveBeenCalledOnce();
    await older;
    await newer;
    requests.invalidate();
    expect(second).not.toHaveBeenCalled();
  });

  it("does not revive an old request across an A to B to A context change", () => {
    const requests = new LatestRequest();
    const firstA = requests.begin();

    requests.invalidate(); // A -> B
    requests.invalidate(); // B -> A before the next request begins
    const secondA = requests.begin();

    expect(requests.isCurrent(firstA)).toBe(false);
    expect(requests.isCurrent(secondA)).toBe(true);
  });
});
