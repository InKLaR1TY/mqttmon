import { useEffect, useRef } from "react";
import {
  Chart,
  LineController,
  LineElement,
  PointElement,
  LinearScale,
  Filler,
  Tooltip,
  Legend,
  type ChartDataset,
} from "chart.js";
import { fmtNumber, fmtTime } from "./format";

Chart.register(LineController, LineElement, PointElement, LinearScale, Filler, Tooltip, Legend);

/** Lightweight SVG sparkline for dashboard cards. */
export function Sparkline({ points, height = 36 }: { points: { t: number; v: number }[]; height?: number }) {
  if (points.length < 2) return <div className="spark-empty" style={{ height }} />;
  const w = 200;
  const t0 = points[0].t;
  const t1 = points[points.length - 1].t;
  let lo = Infinity;
  let hi = -Infinity;
  for (const p of points) {
    lo = Math.min(lo, p.v);
    hi = Math.max(hi, p.v);
  }
  const span = hi - lo || 1;
  const x = (t: number) => (t1 === t0 ? w : ((t - t0) / (t1 - t0)) * w);
  const y = (v: number) => height - 3 - ((v - lo) / span) * (height - 6);
  const d = points.map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`).join("");
  return (
    <svg className="spark" viewBox={`0 0 ${w} ${height}`} preserveAspectRatio="none" style={{ height }} aria-hidden="true">
      <path d={`${d}L${w},${height}L0,${height}Z`} className="spark-area" />
      <path d={d} className="spark-line" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

export interface SeriesData {
  avg: { x: number; y: number }[];
  min?: { x: number; y: number }[];
  max?: { x: number; y: number }[];
}

/** History chart: average line with a min–max band. */
export function HistoryChart({ data, unit, from, to }: { data: SeriesData; unit?: string; from: number; to: number }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const chart = useRef<Chart | null>(null);

  useEffect(() => {
    if (!canvas.current) return;
    const accent = cssVar("--accent");
    const band = cssVar("--accent-soft");
    const grid = cssVar("--grid");
    const text = cssVar("--muted");
    const showDate = to - from > 24 * 3600 * 1000;
    const datasets: ChartDataset<"line", { x: number; y: number }[]>[] = [];
    if (data.max && data.min) {
      datasets.push(
        { label: "максимум", data: data.max, borderWidth: 0, pointRadius: 0, fill: "+1", backgroundColor: band },
        { label: "минимум", data: data.min, borderWidth: 0, pointRadius: 0, fill: false },
      );
    }
    datasets.push({
      label: "среднее",
      data: data.avg,
      borderColor: accent,
      backgroundColor: accent,
      borderWidth: 2,
      pointRadius: data.avg.length < 60 ? 2 : 0,
      tension: 0.2,
    });
    chart.current?.destroy();
    chart.current = new Chart(canvas.current, {
      type: "line",
      data: { datasets },
      options: {
        animation: false,
        responsive: true,
        maintainAspectRatio: false,
        parsing: false,
        normalized: true,
        interaction: { mode: "index", intersect: false },
        scales: {
          x: {
            type: "linear",
            min: from,
            max: to,
            grid: { color: grid },
            ticks: { color: text, maxTicksLimit: 8, callback: (v) => fmtTime(Number(v), showDate).slice(0, showDate ? 11 : 5) },
          },
          y: {
            grid: { color: grid },
            ticks: { color: text, callback: (v) => fmtNumber(Number(v)) + (unit ? ` ${unit}` : "") },
          },
        },
        plugins: {
          legend: { display: false },
          tooltip: {
            callbacks: {
              title: (items) => (items.length ? fmtTime(items[0].parsed.x, true) : ""),
              label: (item) => `${item.dataset.label}: ${fmtNumber(item.parsed.y)}${unit ? " " + unit : ""}`,
            },
          },
        },
      },
    });
    return () => {
      chart.current?.destroy();
      chart.current = null;
    };
  }, [data, unit, from, to]);

  return (
    <div className="chart-box">
      <canvas ref={canvas} role="img" aria-label="График значений" />
    </div>
  );
}
