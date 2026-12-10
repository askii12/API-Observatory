import { describe, expect, it } from "vitest";
import { formatDuration, formatMs, formatPercent } from "./format";

describe("format", () => {
  it("never rounds availability up", () => {
    expect(formatPercent(99.999)).toBe("99.99%");
    expect(formatPercent(100)).toBe("100.00%");
    expect(formatPercent(null)).toBe("–");
  });

  it("formats latency", () => {
    expect(formatMs(87.4)).toBe("87 ms");
    expect(formatMs(1534)).toBe("1.53 s");
  });

  it("formats incident durations, open ones up to now", () => {
    const now = new Date("2026-12-10T12:00:00Z");
    expect(formatDuration("2026-12-10T11:15:00Z", null, now)).toBe("45 min");
    expect(formatDuration("2026-12-10T09:30:00Z", "2026-12-10T11:00:00Z")).toBe("1 h 30 min");
    expect(formatDuration("2026-12-07T10:00:00Z", null, now)).toBe("3 d 2 h");
  });
});
