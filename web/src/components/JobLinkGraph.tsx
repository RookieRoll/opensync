import { useEffect, useMemo, useRef, useState } from "react";
import { buildJobLinkGraph, estimatePillWidth, getConnectedSubgraph, truncateDisplayText } from "@/utils/jobLinkGraph";
import { Button, Empty, Tag } from "@/ui";
import { t } from "@/i18n";
import "./job-link-graph.css";

export interface LinkRule { id?: number; source: number; targets: number[]; condition: "finished" | "success"; minutes: number }

export function JobLinkGraph({ rules, jobs, onEdit, onLogs, onRemove }: {
  rules: LinkRule[]; jobs: { id: number; remark: string }[];
  onEdit: (rule: LinkRule) => void; onLogs: (rule: LinkRule) => void; onRemove: (rule: LinkRule) => void;
}) {
  const graph = useMemo(() => buildJobLinkGraph(rules, jobs), [rules, jobs]);
  const viewport = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number; left: number; top: number } | null>(null);
  const [scale, setScale] = useState(1), [nodeId, setNodeId] = useState<number | null>(null), [edgeId, setEdgeId] = useState<string | null>(null), [hoverId, setHoverId] = useState<number | null>(null);
  const label = (id: number) => [jobs.find(job => job.id === id)?.remark, `#${id}`].filter(Boolean).join(" ");
  const roleLabel = (role: string) => t(`jobLinks.${({ root: "roleRoot", relay: "roleRelay", leaf: "roleLeaf" } as Record<string, string>)[role]}`);
  const selectedNode = graph.nodes.find((node: any) => node.id === nodeId), selectedEdge = graph.edges.find((edge: any) => edge.id === edgeId);
  const activeNode = hoverId ?? nodeId;
  const highlight = activeNode != null ? getConnectedSubgraph(graph, activeNode) : selectedEdge ? { nodeIds: new Set([selectedEdge.source, selectedEdge.target]), edgeIds: new Set([selectedEdge.id]) } : null;
  const zoom = (value: number) => setScale(Math.round(Math.max(0.5, Math.min(1.8, value)) * 100) / 100);
  const fit = () => { const el = viewport.current; if (el && graph.width && graph.height) zoom(Math.max(0.6, Math.min(1, Math.max(240, el.clientWidth - 20) / graph.width, Math.max(220, el.clientHeight - 20) / graph.height))); };
  useEffect(() => { setNodeId(null); setEdgeId(null); fit(); }, [graph]);
  useEffect(() => {
    const el = viewport.current;
    if (!el) return;
    const onWheel = (event: WheelEvent) => {
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      setScale(current => Math.round(Math.max(0.5, Math.min(1.8, current + (event.deltaY > 0 ? -0.1 : 0.1))) * 100) / 100);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [graph]);
  const clear = () => { setNodeId(null); setEdgeId(null); };
  const selectNode = (id: number) => { setEdgeId(null); setNodeId(nodeId === id ? null : id); };
  const selectEdge = (id: string) => { setNodeId(null); setEdgeId(edgeId === id ? null : id); };
  const ruleCard = (rule: LinkRule, upstream = false) => <div className="detail-rule" key={rule.id}>
    <div className="detail-rule-info"><div className="detail-rule-main">
      {upstream ? <strong>{label(rule.source)}</strong> : null}
      <Tag variant={rule.condition === "success" ? "success" : "default"}>{t(rule.condition === "success" ? "jobLinks.success" : "jobLinks.finished")}</Tag>
      <span className="detail-rule-meta">{rule.minutes ? t("jobLinks.afterMinutes", { minutes: rule.minutes }) : t("jobLinks.immediate")}</span>
    </div>{!upstream || rule.targets.length > 1 ? <div className="detail-rule-targets">{upstream ? <span className="detail-rule-meta">{t("jobLinks.ruleTargets")}:</span> : null}{rule.targets.map(id => <Tag key={id}>{label(id)}</Tag>)}</div> : null}</div>
    <div className="detail-rule-actions"><Button variant="text" size="small" icon="edit" onClick={() => onEdit(rule)}>{t("common.edit")}</Button><Button variant="text" size="small" icon="clock" onClick={() => onLogs(rule)}>{t("jobLinks.logs")}</Button><Button variant="text" className="text-danger" size="small" icon="remove" onClick={() => onRemove(rule)}>{t("common.delete")}</Button></div>
  </div>;
  return <div className="job-link-graph">{!graph.nodes.length ? <Empty>{t("jobLinks.empty")}</Empty> : <>
    <div className="graph-header"><div className="graph-meta"><span className="graph-summary">{t("jobLinks.overviewSummary", { nodes: graph.nodes.length, rules: rules.length })}</span><div className="graph-legend" aria-hidden="true">{["finished", "success", "delayed"].map(tone => <span key={tone} className="legend-item"><span className={`legend-line is-${tone}`} />{t(`jobLinks.${tone === "delayed" ? "delayedLegend" : tone}`)}</span>)}</div></div>
      <div className="graph-controls"><Button size="small" icon="zoomOut" aria-label={t("jobLinks.zoomOut")} disabled={scale <= 0.5} onClick={() => zoom(scale - 0.15)} /><Button size="small" aria-label={t("jobLinks.zoomReset")} onClick={() => setScale(1)}>{Math.round(scale * 100)}%</Button><Button size="small" icon="zoomIn" aria-label={t("jobLinks.zoomIn")} disabled={scale >= 1.8} onClick={() => zoom(scale + 0.15)} /><Button size="small" icon="aim" aria-label={t("jobLinks.zoomFit")} onClick={fit} /></div>
    </div>
    <div ref={viewport} className="graph-viewport" onPointerDown={event => { if (event.button !== 0 || (event.target as Element).closest(".graph-node,.graph-edge-group")) return; const el = event.currentTarget; drag.current = { x: event.clientX, y: event.clientY, left: el.scrollLeft, top: el.scrollTop }; el.setPointerCapture(event.pointerId); }} onPointerMove={event => { if (drag.current) { event.currentTarget.scrollLeft = drag.current.left - event.clientX + drag.current.x; event.currentTarget.scrollTop = drag.current.top - event.clientY + drag.current.y; } }} onPointerUp={() => { drag.current = null; }} onPointerCancel={() => { drag.current = null; }}>
      <div className="graph-stage" style={{ width: Math.ceil(graph.width * scale), height: Math.ceil(graph.height * scale) }}><svg className="graph-svg" width={Math.ceil(graph.width * scale)} height={Math.ceil(graph.height * scale)} viewBox={`0 0 ${graph.width} ${graph.height}`} role="img" aria-label={t("jobLinks.title")}>
        <defs>{["finished", "success", "mixed"].map(tone => <marker key={tone} id={`job-link-arrow-${tone}`} viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M 0 1.5 L 8.5 5 L 0 8.5 z" className={`arrow-${tone}`} /></marker>)}</defs>
        {graph.edges.map((edge: any) => { const badge = edge.rules.length > 1 ? t("jobLinks.ruleCountBadge", { count: edge.rules.length }) : `${t(edge.primaryRule.condition === "success" ? "jobLinks.shortSuccess" : "jobLinks.shortFinished")} · ${edge.primaryRule.minutes ? t("jobLinks.shortMinutes", { minutes: edge.primaryRule.minutes }) : t("jobLinks.shortImmediate")}`; const width = estimatePillWidth(badge); return <g key={edge.id} className={`graph-edge-group tone-${edge.tone}${edge.hasDelay ? " is-delayed" : ""}${edgeId === edge.id ? " is-selected" : ""}${highlight ? highlight.edgeIds.has(edge.id) ? " is-highlighted" : " is-dimmed" : ""}`} role="button" tabIndex={0} aria-label={`${label(edge.source)} → ${label(edge.target)} (${badge})`} onClick={() => selectEdge(edge.id)} onDoubleClick={() => { if (edge.rules.length === 1) onEdit(edge.rules[0]); }} onKeyDown={event => { if (["Enter", " "].includes(event.key)) { event.preventDefault(); selectEdge(edge.id); } }}>
          <path d={edge.path} className="edge-hit" /><path d={edge.path} className="edge-line" markerEnd={`url(#job-link-arrow-${edge.tone})`} /><g transform={`translate(${edge.labelX},${edge.labelY})`}><rect x={-width / 2} y={-11} width={width} height={22} rx={11} className="edge-badge-bg" /><text y={0.5} textAnchor="middle" dominantBaseline="central" className="edge-badge-text">{badge}</text></g>
        </g>; })}
        {graph.nodes.map((node: any) => <g key={node.id} className={`graph-node role-${node.role}${nodeId === node.id ? " is-selected" : ""}${highlight ? highlight.nodeIds.has(node.id) ? " is-highlighted" : " is-dimmed" : ""}`} transform={`translate(${node.x},${node.y})`} role="button" tabIndex={0} aria-label={label(node.id)} onMouseEnter={() => setHoverId(node.id)} onMouseLeave={() => setHoverId(null)} onClick={() => selectNode(node.id)} onKeyDown={event => { if (["Enter", " "].includes(event.key)) { event.preventDefault(); selectNode(node.id); } }}>
          <title>{label(node.id)}</title><rect width={node.width} height={node.height} rx={10} className="node-card" /><rect x={0} y={8} width={4} height={node.height - 16} rx={2} className="node-accent" /><text x={14} y={23} className="node-id">#{node.id}</text><text x={node.width - 12} y={23} textAnchor="end" className="node-role">{roleLabel(node.role)}</text><text x={14} y={46} className="node-name">{truncateDisplayText(node.remark || `#${node.id}`, 20)}</text>
        </g>)}
      </svg></div>
    </div>
    <div className="graph-detail" aria-live="polite">{selectedNode || selectedEdge ? <>
      <div className="detail-head"><div className="detail-title"><strong>{label(selectedNode?.id ?? selectedEdge.source)}</strong>{selectedNode ? <Tag>{roleLabel(selectedNode.role)}</Tag> : <><span className="detail-arrow">→</span><strong>{label(selectedEdge.target)}</strong></>}</div><Button variant="text" size="small" icon="refresh" onClick={clear}>{t("jobLinks.clearSelection")}</Button></div>
      {selectedNode ? <div className="detail-columns">{[true, false].map(upstream => { const list = rules.filter(rule => upstream ? rule.targets.includes(nodeId!) : rule.source === nodeId); return <div className="detail-col" key={String(upstream)}><div className="detail-col-label">{t(upstream ? "jobLinks.upstream" : "jobLinks.downstream")}</div>{list.length ? list.map(rule => ruleCard(rule, upstream)) : <div className="detail-empty">{t(upstream ? "jobLinks.noUpstream" : "jobLinks.noDownstream")}</div>}</div>; })}</div> : <div className="detail-edge-rules">{selectedEdge.rules.map((rule: LinkRule) => ruleCard(rule))}</div>}
    </> : <p className="detail-hint">{t("jobLinks.overviewHint")}</p>}</div>
  </>}</div>;
}
