import { useEffect, useRef } from "react";
import { init, use, type ECharts } from "echarts/core";
import { PieChart } from "echarts/charts";
import { LegendComponent, TooltipComponent } from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import { t, useLocale } from "@/i18n";
import { useColorScheme } from "@/theme";
import { parseSize } from "@/utils/utils";

use([PieChart, LegendComponent, TooltipComponent, CanvasRenderer]);

export default function TaskDistribution({ counts, sizes }: { counts: Record<string, number>; sizes: Record<string, number> }) {
  const container = useRef<HTMLDivElement>(null);
  const chart = useRef<ECharts | null>(null);
  const locale = useLocale();
  const { isDark } = useColorScheme();

  useEffect(() => {
    const instance = init(container.current!);
    chart.current = instance;
    const observer = new ResizeObserver(() => instance.resize());
    observer.observe(container.current!);
    return () => { observer.disconnect(); instance.dispose(); chart.current = null; };
  }, []);

  useEffect(() => {
    const keys = ["wait", "running", "success", "fail", "other"];
    const data = (values: Record<string, number>) => keys.map(key => ({ name: t(`current.${key}`), value: values[key] || 0 }));
    chart.current?.setOption({
      color: ["#697386", "#2563eb", "#2f9e44", "#e03131", "#e67700"],
      tooltip: { trigger: "item" },
      legend: { top: "5%", left: "center", textStyle: { color: isDark ? "#c4ccd8" : "#606266" } },
      series: [
        { name: t("task.total"), type: "pie", radius: ["75%", "90%"], center: ["50%", "86%"], startAngle: 180, endAngle: 360, data: data(counts), label: { color: isDark ? "#c4ccd8" : "#303133" } },
        { name: t("taskDetail.fileSize"), type: "pie", radius: [0, "65%"], center: ["50%", "86%"], startAngle: 180, endAngle: 360, data: data(sizes), label: { position: "inside", color: "#fff" }, tooltip: { valueFormatter: (value: number) => parseSize(value) } },
      ],
    });
  }, [counts, sizes, locale, isDark]);

  return <div className="task-distribution" ref={container} role="img" aria-label={t("current.totalFiles")} />;
}
