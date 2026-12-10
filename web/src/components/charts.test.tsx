import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { LatencyBucket } from "../api/types";
import { availabilityLevel, AvailabilityChart, latencyPath } from "./charts";

function bucket(p50: number, samples = 1): LatencyBucket {
  return {
    from: `2026-12-10T00:0${p50 % 10}:00Z`,
    to: "",
    sample_count: samples,
    average_ms: p50,
    min_ms: p50,
    max_ms: p50,
    p50_ms: p50,
    p95_ms: p50,
    p99_ms: p50,
  };
}

describe("charts", () => {
  it("breaks the latency line at empty buckets instead of dropping to zero", () => {
    const path = latencyPath([bucket(100), bucket(0, 0), bucket(50), bucket(100)], (b) => b.p50_ms, 100, 100);
    // Two segments: the first point, then a new move after the gap.
    expect(path.match(/M/g)).toHaveLength(2);
    expect(path.startsWith("M125.0,0.0")).toBe(true);
    expect(path).toContain("M625.0,50.0 L875.0,0.0");
  });

  it("colours availability by level", () => {
    expect(availabilityLevel(null)).toBe("empty");
    expect(availabilityLevel(100)).toBe("ok");
    expect(availabilityLevel(99)).toBe("degraded");
    expect(availabilityLevel(80)).toBe("bad");
  });

  it("gives every availability bar a tooltip", () => {
    const { container } = render(
      <AvailabilityChart
        buckets={[
          { from: "2026-12-10T00:00:00Z", to: "", total_checks: 4, success_checks: 3, failed_checks: 1, availability_rate: 75 },
          { from: "2026-12-10T00:15:00Z", to: "", total_checks: 0, success_checks: 0, failed_checks: 0, availability_rate: null },
        ]}
      />,
    );
    const titles = [...container.querySelectorAll("rect title")].map((t) => t.textContent);
    expect(titles[0]).toContain("75.00% of 4 checks");
    expect(titles[1]).toContain("no checks");
    expect(container.querySelector(".bar-bad")).not.toBeNull();
  });
});
