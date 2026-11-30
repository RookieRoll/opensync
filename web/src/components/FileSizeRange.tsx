import { bytesFromFileSize, fileSizeInputFromBytes, FILE_SIZE_UNITS, isFileSizeBoundaryValid, isFileSizeRangeValid } from "@/utils/fileSizeFilter";
import { Input, Select } from "@/ui";
import { t } from "@/i18n";

export interface FileSizeValue {
  value: number | null;
  unit: string;
}

export function toFileSizeValue(bytes: number | null | undefined): FileSizeValue {
  return fileSizeInputFromBytes(bytes ?? null);
}

/** Mirrors the frozen filter: null means "no boundary", invalid input blocks saving. */
export function validateFileSizeRange(min: number | null, max: number | null) {
  if (!isFileSizeBoundaryValid(min) || !isFileSizeBoundaryValid(max)) {
    return t("home.fileSizeInvalid");
  }
  if (!isFileSizeRangeValid(min, max)) {
    return t("home.fileSizeRangeInvalid");
  }
  return null;
}

export function FileSizeRange({
  min,
  max,
  onChange,
  idPrefix,
}: {
  min: number | null;
  max: number | null;
  onChange: (next: { min: number | null; max: number | null }) => void;
  idPrefix: string;
}) {
  const minValue = toFileSizeValue(min);
  const maxValue = toFileSizeValue(max);

  const commit = (side: "min" | "max", value: number | null, unit: string) => {
    const bytes = value === null ? null : Number.isNaN(value) ? Number.NaN : bytesFromFileSize(value, unit);
    onChange({ min: side === "min" ? bytes : min, max: side === "max" ? bytes : max });
  };

  const unitOptions = FILE_SIZE_UNITS.map((unit) => ({ label: unit.value, value: unit.value }));

  return (
    <div className="file-size-range">
      <div className="row">
        <span className="muted small">{t("home.excludeBelow")}</span>
        <Input
          id={`${idPrefix}-min`}
          type="number"
          min={0}
          style={{ width: 110 }}
          value={minValue.value ?? ""}
          onChange={(event) =>
            commit("min", event.target.value === "" ? null : Number(event.target.value), minValue.unit)
          }
        />
        <Select
          aria-label={t("home.fileSizeUnit")}
          style={{ width: 80 }}
          options={unitOptions}
          value={minValue.unit}
          onChange={(event) => commit("min", minValue.value, event.target.value)}
        />
      </div>
      <div className="row">
        <span className="muted small">{t("home.excludeAbove")}</span>
        <Input
          id={`${idPrefix}-max`}
          type="number"
          min={0}
          style={{ width: 110 }}
          value={maxValue.value ?? ""}
          onChange={(event) =>
            commit("max", event.target.value === "" ? null : Number(event.target.value), maxValue.unit)
          }
        />
        <Select
          aria-label={t("home.fileSizeUnit")}
          style={{ width: 80 }}
          options={unitOptions}
          value={maxValue.unit}
          onChange={(event) => commit("max", maxValue.value, event.target.value)}
        />
      </div>
      <p className="ui-form-hint">{t("home.fileSizeFilterTip")}</p>
    </div>
  );
}
