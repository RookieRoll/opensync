import { Fragment, useRef, useState, type ReactNode } from "react";

import { Button, cx } from "./base";
import { Icon } from "./icons";
import { t } from "@/i18n";

/* ---------------- table ---------------- */

export interface Column<T> {
  key: string;
  title: ReactNode;
  render: (row: T, index: number) => ReactNode;
  className?: string;
  align?: "left" | "center" | "right";
}

export interface TableProps<T> {
  columns: Column<T>[];
  data: T[];
  rowKey: (row: T) => string | number;
  empty?: ReactNode;
  expandable?: (row: T) => boolean;
  expandedRender?: (row: T) => ReactNode;
  expandedKeys?: Set<string | number>;
  onToggleExpand?: (key: string | number) => void;
  expandHeader?: ReactNode;
  caption?: string;
}

export function Table<T>({
  columns,
  data,
  rowKey,
  empty,
  expandable,
  expandedRender,
  expandedKeys,
  onToggleExpand,
  expandHeader,
  caption,
}: TableProps<T>) {
  return (
    <div className="ui-table-wrap">
      <table className="ui-table">
        {caption ? <caption className="ui-visually-hidden">{caption}</caption> : null}
        <thead>
          <tr>
            {expandable ? <th scope="col" className="ui-table__expand">{expandHeader}</th> : null}
            {columns.map((column) => (
              <th key={column.key} scope="col" style={{ textAlign: column.align ?? "left" }}>
                {column.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {data.map((row, index) => {
            const key = rowKey(row);
            const canExpand = Boolean(expandable?.(row) && expandedRender);
            const expanded = Boolean(expandedKeys?.has(key));
            return (
              <Fragment key={key}>
                <tr>
                  {expandable ? (
                    <td className="ui-table__expand">
                      {canExpand ? (
                        <button
                          type="button"
                          className={cx("ui-expand-toggle", expanded && "is-expanded")}
                          aria-expanded={expanded}
                          aria-label={expanded ? t("a11y.collapse") : t("a11y.expand")}
                          onClick={() => onToggleExpand?.(key)}
                        >
                          <Icon name="chevron" />
                        </button>
                      ) : null}
                    </td>
                  ) : null}
                  {columns.map((column) => (
                    <td key={column.key} style={{ textAlign: column.align ?? "left" }} className={column.className}>
                      {column.render(row, index)}
                    </td>
                  ))}
                </tr>
                {canExpand && expanded ? (
                  <tr className="ui-table__expanded">
                    <td colSpan={columns.length + 1}>{expandedRender?.(row)}</td>
                  </tr>
                ) : null}
              </Fragment>
            );
          })}
          {!data.length ? <tr><td colSpan={columns.length + (expandable ? 1 : 0)} className="ui-table__empty">{empty ?? t("common.noData")}</td></tr> : null}
        </tbody>
      </table>
    </div>
  );
}

/* ---------------- pagination ---------------- */

export function Pagination({
  page,
  pageSize,
  total,
  pageSizes,
  onChange,
  onPageSizeChange,
  label,
}: {
  page: number;
  pageSize: number;
  total: number;
  pageSizes?: number[];
  onChange: (page: number) => void;
  onPageSizeChange?: (size: number) => void;
  label?: string;
}) {
  const pages = Math.max(1, Math.ceil(total / Math.max(1, pageSize)));
  const current = Math.min(Math.max(1, page), pages);
  const start = pages <= 9 || current <= 5 ? 1 : current >= pages - 4 ? pages - 6 : current - 2;
  const visibleCount = pages <= 9 ? pages : current <= 5 || current >= pages - 4 ? 7 : 5;
  const pageNumbers = [...new Set([1, ...Array.from({ length: visibleCount }, (_, index) => start + index), pages])].sort((a, b) => a - b);
  return (
    <div className="ui-pagination" aria-label={label}>
      <span className="ui-pagination__total">{t("a11y.totalRows", { count: total })}</span>
      <Button size="small" disabled={current <= 1} onClick={() => onChange(current - 1)} aria-label={t("a11y.previousPage")}>
        ‹
      </Button>
      <span className="ui-pagination__pages">
        {pageNumbers.map((number, index) => <Fragment key={number}>
          {index > 0 && number > pageNumbers[index - 1] + 1 ? <span className="ui-pagination__ellipsis">…</span> : null}
          <button type="button" className={cx("ui-pagination__number", number === current && "is-active")} aria-label={t("a11y.pageNumber", { page: number })} aria-current={number === current ? "page" : undefined} onClick={() => onChange(number)}>{number}</button>
        </Fragment>)}
      </span>
      <span className="ui-visually-hidden">{current} / {pages}</span>
      <Button size="small" disabled={current >= pages} onClick={() => onChange(current + 1)} aria-label={t("a11y.nextPage")}>
        ›
      </Button>
      {pageSizes && onPageSizeChange ? (
        <select
          className="ui-input ui-input--small ui-select"
          aria-label={t("a11y.pageSize")}
          value={pageSize}
          onChange={(event) => onPageSizeChange(Number(event.target.value))}
        >
          {pageSizes.map((size) => (
            <option key={size} value={size}>
              {size} / {t("a11y.pageSizeUnit")}
            </option>
          ))}
        </select>
      ) : null}
      <label className="ui-pagination__jump">
        {t("a11y.goToPage")}
        <input className="ui-input" type="number" min={1} max={pages} key={current} defaultValue={current} aria-label={t("a11y.goToPage")}
          onKeyDown={(event) => { if (event.key === "Enter") event.currentTarget.blur(); }}
          onBlur={(event) => { const next = Number(event.target.value); if (next >= 1 && next <= pages) onChange(next); else event.target.value = String(current); }} />
      </label>
    </div>
  );
}

/* ---------------- tabs ---------------- */

export function Tabs({
  value,
  options,
  onChange,
  label,
}: {
  value: string;
  options: Array<{ label: ReactNode; value: string; disabled?: boolean }>;
  onChange: (value: string) => void;
  label: string;
}) {
  return (
    <div className="ui-tabs" role="tablist" aria-label={label}>
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          role="tab"
          aria-selected={option.value === value}
          disabled={option.disabled}
          className={cx("ui-tab", option.value === value && "is-active")}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

/* ---------------- upload ---------------- */

export function Upload({
  id,
  accept,
  onFile,
  label,
  hint,
  disabled,
}: {
  id?: string;
  accept?: string;
  onFile: (file: File) => void;
  label: string;
  hint?: string;
  disabled?: boolean;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [dragging, setDragging] = useState(false);
  const [fileName, setFileName] = useState("");

  const pick = (file?: File | null) => {
    if (!file) return;
    setFileName(file.name);
    onFile(file);
  };

  return (
    <div
      className={cx("ui-upload", dragging && "is-dragging", disabled && "is-disabled")}
      onDragOver={(event) => {
        event.preventDefault();
        if (!disabled) setDragging(true);
      }}
      onDragLeave={() => setDragging(false)}
      onDrop={(event) => {
        event.preventDefault();
        setDragging(false);
        if (!disabled) pick(event.dataTransfer.files?.[0]);
      }}
    >
      <input
        ref={inputRef}
        type="file"
        accept={accept}
        className="ui-upload__input"
        tabIndex={-1}
        aria-hidden="true"
        onChange={(event) => {
          pick(event.target.files?.[0]);
          event.target.value = "";
        }}
      />
      <Button id={id} className="ui-upload__picker" disabled={disabled} onClick={() => inputRef.current?.click()}>
        <Icon name="upload" /><span>{t("common.dropFile")} <span className="ui-upload__choose">{label}</span></span>
      </Button>
      <span className="ui-upload__hint">{fileName || hint}</span>
    </div>
  );
}

/* ---------------- loading mask ---------------- */

export function LoadingMask({ visible, label }: { visible: boolean; label?: string }) {
  if (!visible) return null;
  return (
    <div className="ui-loading" role="status" aria-live="polite">
      <span className="ui-spinner ui-spinner--lg" aria-hidden="true" />
      <span className="ui-visually-hidden">{label ?? "加载中"}</span>
    </div>
  );
}
