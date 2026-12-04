import { useEffect, useRef, useState, type ReactNode } from "react";
import { openListCreateDirectory, openListGetPath } from "@/api/job";
import { Button, Dialog, FormItem, Icon, Input } from "@/ui";
import { t } from "@/i18n";

interface Folder { label: string; path: string }

export function PathPicker({ open, openlistId, onClose, onSelect, physicalRoot = true, canCreate = true, listFolders, makeFolder, title }: {
  open: boolean;
  openlistId: number | null;
  onClose: () => void;
  onSelect: (path: string) => void;
  physicalRoot?: boolean;
  canCreate?: boolean;
  listFolders?: (path: string) => Promise<Folder[]>;
  makeFolder?: (path: string, name: string) => Promise<Folder>;
  title?: string;
}) {
  const [children, setChildren] = useState<Record<string, Folder[]>>({});
  const [expanded, setExpanded] = useState<Set<string>>(new Set(["/"]));
  const [selected, setSelected] = useState<string | null>(null);
  const [loading, setLoading] = useState<Set<string>>(new Set());
  const [error, setError] = useState("");
  const [createParent, setCreateParent] = useState<string | null>(null);
  const [newName, setNewName] = useState("");
  const [nameError, setNameError] = useState("");
  const [creating, setCreating] = useState(false);
  const generation = useRef(0);

  const load = async (path: string) => {
    const ticket = generation.current;
    setLoading(current => new Set(current).add(path));
    setError("");
    try {
      const folders = listFolders ? await listFolders(path) : openlistId == null ? [] :
        (await openListGetPath(openlistId, path)).data.map((item: { path: string }) => ({ label: item.path, path: `${path}${item.path}/` }));
      if (ticket === generation.current) setChildren(current => ({ ...current, [path]: folders }));
    } catch (err) {
      if (ticket === generation.current) setError(String((err as Error).message));
    } finally {
      if (ticket === generation.current) setLoading(current => { const next = new Set(current); next.delete(path); return next; });
    }
  };

  useEffect(() => {
    if (!open) return;
    generation.current += 1;
    setChildren({});
    setLoading(new Set());
    setExpanded(new Set(["/"]));
    setSelected(null);
    setCreateParent(null);
    void load("/");
    return () => { generation.current += 1; };
  }, [open, openlistId]);

  const toggle = (path: string) => {
    setExpanded(current => { const next = new Set(current); if (next.has(path)) next.delete(path); else next.add(path); return next; });
    if (!children[path] && !loading.has(path)) void load(path);
  };

  const create = async () => {
    const name = newName.trim();
    if (!name || name === "." || name === ".." || /[/\\]/.test(name) || [...name].some(char => char.charCodeAt(0) < 32)) {
      setNameError(t("pathSelect.invalidName"));
      return;
    }
    if (createParent == null) return;
    setCreating(true);
    try {
      const folder = makeFolder ? await makeFolder(createParent, name) : {
        label: name,
        path: (await openListCreateDirectory(openlistId!, createParent, name)).data,
      };
      await load(createParent);
      setExpanded(current => new Set(current).add(createParent));
      setSelected(folder.path);
      setCreateParent(null);
    } catch {
      // The request interceptor reports the error; keep the name for retry.
    } finally {
      setCreating(false);
    }
  };

  const renderFolder = (folder: Folder, level: number): ReactNode => <li key={folder.path}>
    <div className={`directory-tree-row${selected === folder.path ? " is-selected" : ""}`} style={{ paddingInlineStart: level * 18 }}>
      <button className={`directory-tree-toggle${expanded.has(folder.path) ? " is-expanded" : ""}`} aria-label={`${t(expanded.has(folder.path) ? "a11y.collapse" : "a11y.expand")} ${folder.label}`} aria-expanded={expanded.has(folder.path)} disabled={loading.has(folder.path)} onClick={() => toggle(folder.path)}><Icon name="chevron" /></button>
      <button className="directory-tree-label" title={folder.path} aria-pressed={selected === folder.path} onClick={() => setSelected(physicalRoot || folder.path !== "/" ? folder.path : null)}>{folder.label}</button>
      {canCreate && (physicalRoot || folder.path !== "/") ? <Button icon="folderAdd" variant="text" size="small" aria-label={`${t("pathSelect.newFolder")} ${folder.label}`} title={t("pathSelect.newFolder")} disabled={loading.has(folder.path)} onClick={() => { setCreateParent(folder.path); setNewName(""); setNameError(""); }} /> : null}
    </div>
    {expanded.has(folder.path) ? <ul>{children[folder.path]?.map(child => renderFolder(child, level + 1))}</ul> : null}
  </li>;

  return <>
    <Dialog open={open} title={title ?? t("pathSelect.title")} onClose={onClose} className="path-picker-dialog" footer={<>
      <Button onClick={onClose}>{t("common.cancel")}</Button>
      <Button variant="primary" disabled={selected == null} onClick={() => selected != null && onSelect(selected)}>{t(selected == null ? "pathSelect.selectFirst" : "common.confirm")}</Button>
    </>}>
      {error ? <p className="ui-form-error">{error}</p> : null}
      <ul className="directory-tree" aria-label={t("pathSelect.title")} aria-busy={loading.size > 0}>{renderFolder({ label: t("engine.rootPath"), path: "/" }, 0)}</ul>
    </Dialog>
    <Dialog open={createParent != null} title={t("pathSelect.newFolder")} size="sm" onClose={() => { if (!creating) setCreateParent(null); }} footer={<>
      <Button disabled={creating} onClick={() => setCreateParent(null)}>{t("common.cancel")}</Button>
      <Button variant="primary" loading={creating} onClick={create}>{t("common.confirm")}</Button>
    </>}>
      <form onSubmit={event => { event.preventDefault(); void create(); }}><FormItem label={t("pathSelect.name")} error={nameError} htmlFor="path-new-folder"><Input id="path-new-folder" autoFocus value={newName} disabled={creating} onChange={event => { setNewName(event.target.value); setNameError(""); }} /></FormItem></form>
    </Dialog>
  </>;
}
