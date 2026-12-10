import type { AvailabilityBucket, LatencyBucket } from "../api/types";
import { formatDateTime, formatMs, formatPercent } from "../format";

// Plain SVG charts (ADR-0007). Each draws in a fixed viewBox and scales to
// the container width; every bar or point has a <title> as its tooltip.

const WIDTH = 1000;

export function availabilityLevel(rate: number | null): "empty" | "ok" | "degraded" | "bad" {
  if (rate === null) return "empty";
  if (rate >= 99.9) return "ok";
  if (rate >= 95) return "degraded";
  return "bad";
}

export function AvailabilityChart({ buckets }: { buckets: AvailabilityBucket[] }) {
  const height = 48;
  const step = WIDTH / Math.max(buckets.length, 1);
  return (
    <svg
      className="chart"
      viewBox={`0 0 ${WIDTH} ${height}`}
      preserveAspectRatio="none"
      role="img"
      aria-label="Availability per interval"
    >
      {buckets.map((bucket, index) => (
        <rect
          key={bucket.from}
          x={index * step}
          y={0}
          width={Math.max(step - 1, 1)}
          height={height}
          className={`bar bar-${availabilityLevel(bucket.availability_rate)}`}
        >
          <title>
            {`${formatDateTime(bucket.from)}: ${
              bucket.total_checks === 0
                ? "no checks"
                : `${formatPercent(bucket.availability_rate)} of ${bucket.total_checks} checks`
            }`}
          </title>
        </rect>
      ))}
    </svg>
  );
}

// latencyPath returns an SVG path through the buckets that have samples;
// empty buckets break the line instead of drawing a drop to zero.
export function latencyPath(
  buckets: LatencyBucket[],
  value: (bucket: LatencyBucket) => number,
  maxMs: number,
  height: number,
): string {
  const step = WIDTH / Math.max(buckets.length, 1);
  let path = "";
  let drawing = false;
  buckets.forEach((bucket, index) => {
    if (bucket.sample_count === 0) {
      drawing = false;
      return;
    }
    const x = (index + 0.5) * step;
    const y = height - (value(bucket) / maxMs) * height;
    path += `${drawing ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)} `;
    drawing = true;
  });
  return path.trim();
}

export function LatencyChart({ buckets }: { buckets: LatencyBucket[] }) {
  const height = 160;
  const withSamples = buckets.filter((bucket) => bucket.sample_count > 0);
  if (withSamples.length === 0) return <p className="muted">No latency data in this range.</p>;

  // Headroom above the highest p95, so the line does not touch the top.
  const maxMs = Math.max(...withSamples.map((bucket) => bucket.p95_ms), 1) * 1.1;
  const step = WIDTH / buckets.length;

  return (
    <figure className="latency">
      <svg
        className="chart"
        viewBox={`0 0 ${WIDTH} ${height}`}
        preserveAspectRatio="none"
        role="img"
        aria-label="Latency p50 and p95 per interval"
      >
        <line x1={0} x2={WIDTH} y1={height / 2} y2={height / 2} className="grid" />
        <path d={latencyPath(buckets, (b) => b.p95_ms, maxMs, height)} className="line line-p95" />
        <path d={latencyPath(buckets, (b) => b.p50_ms, maxMs, height)} className="line line-p50" />
        {buckets.map((bucket, index) =>
          bucket.sample_count === 0 ? null : (
            <rect key={bucket.from} x={index * step} y={0} width={step} height={height} className="hover">
              <title>
                {`${formatDateTime(bucket.from)}: p50 ${formatMs(bucket.p50_ms)}, p95 ${formatMs(
                  bucket.p95_ms,
                )}, max ${formatMs(bucket.max_ms)} (${bucket.sample_count} checks)`}
              </title>
            </rect>
          ),
        )}
      </svg>
      <figcaption>
        <span className="legend legend-p50">p50</span>
        <span className="legend legend-p95">p95</span>
        <span className="muted">top of chart ≈ {formatMs(maxMs)}</span>
      </figcaption>
    </figure>
  );
}
