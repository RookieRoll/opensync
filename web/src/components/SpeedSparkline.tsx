import { useId } from "react";

import { parseSize } from "@/utils/utils";
import { t } from "@/i18n";

/**
 * Rolling sync-speed chart. Samples are bytes per second, oldest first.
 * Drawn as SVG so the bundle keeps no charting runtime.
 */
export function SpeedSparkline({ samples, width = 320, height = 64 }: { samples: number[]; width?: number; height?: number }) {
  const gradientId = useId();
  const points = samples.slice(-60);
  if (points.length === 0) {
    return (
      <div className="speed-chart speed-chart--empty" role="img" aria-label={t("current.speedTip")}>
        <span className="muted small">{t("current.speedTip")}</span>
      </div>
    );
  }

  const peak = Math.max(...points, 1);
  const step = points.length > 1 ? width / (points.length - 1) : width;
  const coordinates = points.map((value, index) => {
    const x = index * step;
    const y = height - (Math.max(0, value) / peak) * (height - 6) - 3;
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  const area = `0,${height} ${coordinates.join(" ")} ${width},${height}`;
  const current = points[points.length - 1];

  return (
    <figure className="speed-chart">
      <svg
        viewBox={`0 0 ${width} ${height}`}
        width="100%"
        height={height}
        role="img"
        aria-label={`${t("current.instantSpeed")} ${parseSize(current)}/s`}
        preserveAspectRatio="none"
      >
        <defs>
          <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--active-color)" stopOpacity="0.35" />
            <stop offset="100%" stopColor="var(--active-color)" stopOpacity="0" />
          </linearGradient>
        </defs>
        <polygon points={area} fill={`url(#${gradientId})`} />
        <polyline points={coordinates.join(" ")} fill="none" stroke="var(--active-color)" strokeWidth="1.6" />
      </svg>
      <figcaption className="row small muted" style={{ justifyContent: "space-between" }}>
        <span>
          {t("current.instantSpeed")}: {parseSize(current)}/s
        </span>
        <span>
          {t("current.avgSpeed")}: {parseSize(peak)}/s
        </span>
      </figcaption>
    </figure>
  );
}
