import { useEffect, useState } from "react";

import { openListCreateDirectory, openListGetPath } from "@/api/job";
import { Button, Dialog, Input, message } from "@/ui";
import { t } from "@/i18n";

/**
 * Engine directory browser shared by the job editor and mount editor.
 * A physical root is selectable and writable; the virtual job root is neither.
 */
export function PathPicker({
  open,
  alistId,
  onClose,
  onSelect,
  physicalRoot = true,
  listFolders,
  makeFolder,
  title,
}: {
  open: boolean;
  alistId: number | null;
  onClose: () => void;
  onSelect: (path: string) => void;
  physicalRoot?: boolean;
  listFolders?: (path: string) => Promise<Array<{ label: string; path: string }>>;
  makeFolder?: (path: string, name: string) => Promise<{ label: string; path: string }>;
  title?: string;
}) {
  const [path, setPath] = useState("/");
  const [entries, setEntries] = useState<Array<{ label: string; path: string }>>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [newName, setNewName] = useState("");
  const [creating, setCreating] = useState(false);

  const load = (target: string) => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    const request = listFolders
      ? listFolders(target)
      : alistId == null
        ? Promise.resolve([])
        : openListGetPath(alistId, target, controller.signal).then((res) =>
            (res.data as Array<{ path: string }>).map((item) => ({
              label: item.path,
              path: `${target}${item.path}/`,
            }))
          );
    request
      .then((children) => {
        if (controller.signal.aborted) return;
        setEntries(children);
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        setError(String(err?.message ?? err));
        setEntries([]);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  };

  useEffect(() => {
    if (!open) return undefined;
    setPath("/");
    setNewName("");
    return load("/");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, alistId]);

  const go = (target: string) => {
    setPath(target);
    load(target);
  };

  const parentPath = path === "/" ? "/" : `${path.replace(/[^/]+\/$/, "")}`;

  const create = async () => {
    const name = newName.trim();
    if (!name || name === "." || name === ".." || /[/\\]/.test(name) || [...name].some((char) => char.charCodeAt(0) < 32)) {
      message.error(t("pathSelect.invalidName"));
      return;
    }
    setCreating(true);
    try {
      if (makeFolder) {
        await makeFolder(path, name);
      } else if (alistId != null) {
        await openListCreateDirectory(alistId, path, name);
      }
      setNewName("");
      load(path);
    } catch {
      /* reported globally */
    } finally {
      setCreating(false);
    }
  };

  return (
    <Dialog
      open={open}
      title={title ?? t("pathSelect.title")}
      onClose={onClose}
      size="md"
      footer={
        <>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button variant="primary" disabled={!physicalRoot} onClick={() => onSelect(path)}>
            {t("pathSelect.selectFirst")}
          </Button>
        </>
      }
    >
      <div className="row row--between" style={{ marginBottom: 10 }}>
        <div className="mono">{path}</div>
        <div className="row">
          <Button size="small" onClick={() => go(parentPath)} disabled={path === "/"}>
            {t("pathSelect.backToRoot")}
          </Button>
          <Button size="small" onClick={() => load(path)}>
            {t("common.refresh")}
          </Button>
        </div>
      </div>
      {error ? <p className="ui-form-error">{error}</p> : null}
      {loading ? <p className="muted">{t("loading")}</p> : null}
      <ul className="path-list" style={{ listStyle: "none", padding: 0, margin: "0 0 12px" }}>
        {entries.map((entry) => (
          <li key={entry.path}>
            <Button variant="text" onClick={() => go(entry.path)}>
              📁 {entry.label}
            </Button>
          </li>
        ))}
        {!loading && !entries.length ? <li className="muted">{t("engine.noSubdirectories")}</li> : null}
      </ul>
      <div className="row">
        <Input
          aria-label={t("pathSelect.newFolder")}
          placeholder={t("pathSelect.name")}
          value={newName}
          onChange={(event) => setNewName(event.target.value)}
        />
        <Button variant="primary" loading={creating} onClick={create}>
          {t("pathSelect.newFolder")}
        </Button>
      </div>
    </Dialog>
  );
}
