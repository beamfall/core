import { Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { displayString } from "@/lib/display";
import type { HomeFilterField, SmartRuleGroup, SmartRuleNode } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";

interface HomeRuleBuilderProps {
  group: SmartRuleGroup;
  fields: HomeFilterField[];
  depth?: number;
  onChange: (next: SmartRuleGroup) => void;
  onRemoveGroup?: () => void;
}

const OP_LABELS = {
  is: "homeStudioOpIs",
  isNot: "homeStudioOpIsNot",
  contains: "homeStudioOpContains",
  notContains: "homeStudioOpNotContains",
  beginsWith: "homeStudioOpBeginsWith",
  in: "homeStudioOpIn",
  notIn: "homeStudioOpNotIn",
  between: "homeStudioOpBetween",
  inLast: "homeStudioOpInLast",
  notInLast: "homeStudioOpNotInLast",
  before: "homeStudioOpBefore",
  after: "homeStudioOpAfter",
  isTrue: "homeStudioOpIsTrue",
  isFalse: "homeStudioOpIsFalse",
} as const;

const OP_SYMBOLS: Record<string, string> = { gt: ">", gte: "≥", lt: "<", lte: "≤" };

const GROUP_LABELS = {
  general: "homeStudioGroupGeneral",
  activity: "homeStudioGroupActivity",
  metadata: "homeStudioGroupMetadata",
  entities: "homeStudioGroupEntities",
} as const satisfies Record<HomeFilterField["group"], string>;

const INPUT_CLS = "h-8 rounded-lg px-2.5 text-xs md:text-xs";

export function HomeRuleBuilder({
  group,
  fields,
  depth = 0,
  onChange,
  onRemoveGroup,
}: HomeRuleBuilderProps) {
  const t = useT();
  const locale = useDisplayLocale();
  const defaultField = fields[0];

  function updateCondition(index: number, nextNode: SmartRuleNode) {
    const next = [...group.conditions];
    next[index] = nextNode;
    onChange({ ...group, conditions: next });
  }

  function removeCondition(index: number) {
    onChange({
      ...group,
      conditions: group.conditions.filter((_, i) => i !== index),
    });
  }

  function addLeafRule() {
    if (!defaultField) return;
    const defaultOp = defaultField.operators[0] ?? "is";
    const defaultValue = defaultField.valueType === "number" ? 0 : "";
    onChange({
      ...group,
      conditions: [
        ...group.conditions,
        { field: defaultField.key, op: defaultOp, value: defaultValue },
      ],
    });
  }

  function addNestedGroup() {
    if (depth >= 1 || !defaultField) return;
    onChange({
      ...group,
      conditions: [
        ...group.conditions,
        {
          group: {
            match: "any",
            conditions: [
              {
                field: defaultField.key,
                op: defaultField.operators[0] ?? "is",
                value: defaultField.valueType === "number" ? 0 : "",
              },
            ],
          },
        },
      ],
    });
  }

  const groupedFields = (["general", "activity", "metadata", "entities"] as const)
    .map((g) => ({ group: g, items: fields.filter((f) => f.group === g) }))
    .filter((g) => g.items.length > 0);

  return (
    <div
      className={
        "flex flex-col gap-3 rounded-xl p-3.5 " +
        (depth > 0
          ? "border border-[var(--border-hairline)] bg-[var(--bg-surface)]/80"
          : "bg-[var(--bg-root)]/45")
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <div className="inline-flex rounded-lg bg-[var(--bg-surface)] p-0.5 text-xs">
          {(["all", "any", "none"] as const).map((mode) => (
            <button
              key={mode}
              type="button"
              onClick={() => onChange({ ...group, match: mode })}
              className={
                "rounded-md px-2.5 py-1 font-medium transition-colors " +
                (group.match === mode
                  ? "bg-primary text-primary-foreground shadow-xs"
                  : "text-[var(--text-secondary)] hover:text-foreground")
              }
            >
              {mode === "all"
                ? t("homeShelfMatchAll")
                : mode === "any"
                  ? t("homeShelfMatchAny")
                  : t("homeShelfMatchNone")}
            </button>
          ))}
        </div>

        <div className="ml-auto flex items-center gap-1.5">
          <Button type="button" variant="outline" size="sm" onClick={addLeafRule}>
            <Plus className="mr-1 size-3.5" aria-hidden />
            {t("homeShelfAddRule")}
          </Button>
          {depth === 0 && (
            <Button type="button" variant="outline" size="sm" onClick={addNestedGroup}>
              <Plus className="mr-1 size-3.5" aria-hidden />
              {t("homeShelfAddGroup")}
            </Button>
          )}
          {onRemoveGroup && (
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t("homeRuleRemoveGroup")}
              onClick={onRemoveGroup}
            >
              <Trash2 className="size-3.5" aria-hidden />
            </Button>
          )}
        </div>
      </div>

      {group.conditions.length === 0 ? (
        <p className="text-xs text-[var(--text-muted)]">
          No rules yet — matches all items in the selected libraries.
        </p>
      ) : (
        <div className="flex flex-col gap-2">
          {group.conditions.map((node, index) => {
            if (node.group) {
              return (
                <HomeRuleBuilder
                  key={`g-${index}`}
                  group={node.group}
                  fields={fields}
                  depth={depth + 1}
                  onChange={(sub) => updateCondition(index, { group: sub })}
                  onRemoveGroup={() => removeCondition(index)}
                />
              );
            }

            const fieldSpec = fields.find((f) => f.key === node.field) ?? defaultField;
            const ops = fieldSpec?.operators ?? ["is"];
            const currentOp = ops.includes(node.op ?? "") ? (node.op as string) : ops[0];
            const isBoolOp = currentOp === "isTrue" || currentOp === "isFalse";
            const isListOp = currentOp === "in" || currentOp === "notIn";
            const isBetweenOp = currentOp === "between";
            const isRelativeDate = currentOp === "inLast" || currentOp === "notInLast";

            return (
              <div
                key={`r-${index}`}
                className="flex flex-wrap items-center gap-2 rounded-lg bg-[var(--bg-surface)]/80 p-2.5"
              >
                <NativeSelect
                  aria-label={t("homeRuleField")}
                  size="sm"
                  value={node.field ?? fieldSpec?.key ?? ""}
                  onChange={(e) => {
                    const nextField = fields.find((f) => f.key === e.target.value);
                    const nextOp = nextField?.operators[0] ?? "is";
                    updateCondition(index, {
                      field: e.target.value,
                      op: nextOp,
                      value: nextField?.valueType === "number" ? 0 : "",
                    });
                  }}
                  className="rounded-lg px-2.5 text-xs"
                >
                  {groupedFields.map((grp) => (
                    <optgroup key={grp.group} label={t(GROUP_LABELS[grp.group])}>
                      {grp.items.map((f) => (
                        <option key={f.key} value={f.key}>
                          {displayString(f.label, locale) || f.key}
                        </option>
                      ))}
                    </optgroup>
                  ))}
                </NativeSelect>

                <NativeSelect
                  aria-label={t("homeRuleOperator")}
                  size="sm"
                  value={currentOp}
                  onChange={(e) => {
                    const nextOp = e.target.value;
                    let nextVal: unknown = node.value;
                    if (nextOp === "in" || nextOp === "notIn") {
                      nextVal = Array.isArray(node.value)
                        ? node.value
                        : typeof node.value === "string" && node.value
                          ? [node.value]
                          : [];
                    } else if (nextOp === "between") {
                      nextVal = [0, 10];
                    } else if (nextOp === "inLast" || nextOp === "notInLast") {
                      nextVal = 30;
                    } else if (nextOp === "isTrue" || nextOp === "isFalse") {
                      nextVal = undefined;
                    }
                    updateCondition(index, { field: node.field, op: nextOp, value: nextVal });
                  }}
                  className="rounded-lg px-2.5 text-xs"
                >
                  {ops.map((op) => (
                    <option key={op} value={op}>
                      {op in OP_LABELS
                        ? t(OP_LABELS[op as keyof typeof OP_LABELS])
                        : (OP_SYMBOLS[op] ?? op)}
                    </option>
                  ))}
                </NativeSelect>

                {!isBoolOp && isBetweenOp && (
                  <div className="flex items-center gap-1.5">
                    <Input
                      type="number"
                      aria-label={t("homeRuleMinValue")}
                      value={Array.isArray(node.value) ? Number(node.value[0] ?? 0) : 0}
                      onChange={(e) => {
                        const arr = Array.isArray(node.value) ? [...node.value] : [0, 10];
                        arr[0] = Number(e.target.value);
                        updateCondition(index, { ...node, value: arr });
                      }}
                      className={`${INPUT_CLS} w-20`}
                    />
                    <span className="text-xs text-[var(--text-muted)]">–</span>
                    <Input
                      type="number"
                      aria-label={t("homeRuleMaxValue")}
                      value={Array.isArray(node.value) ? Number(node.value[1] ?? 10) : 10}
                      onChange={(e) => {
                        const arr = Array.isArray(node.value) ? [...node.value] : [0, 10];
                        arr[1] = Number(e.target.value);
                        updateCondition(index, { ...node, value: arr });
                      }}
                      className={`${INPUT_CLS} w-20`}
                    />
                  </div>
                )}

                {!isBoolOp && isListOp && (
                  <div className="flex min-w-44 flex-1 flex-col gap-1.5">
                    <Input
                      type="text"
                      aria-label={t("homeStudioListValues")}
                      placeholder={t("homeStudioListExample")}
                      value={
                        Array.isArray(node.value) ? node.value.join(", ") : String(node.value ?? "")
                      }
                      onChange={(e) => {
                        const list = e.target.value
                          .split(",")
                          .map((s) => s.trim())
                          .filter(Boolean);
                        updateCondition(index, { ...node, value: list });
                      }}
                      className={`${INPUT_CLS} w-full`}
                    />
                    {fieldSpec?.suggestions && fieldSpec.suggestions.length > 0 && (
                      <div className="flex flex-wrap gap-1">
                        {fieldSpec.suggestions.slice(0, 12).map((s) => {
                          const current = Array.isArray(node.value) ? node.value.map(String) : [];
                          const active = current.some((v) => v.toLowerCase() === s.toLowerCase());
                          return (
                            <button
                              key={s}
                              type="button"
                              onClick={() => {
                                const next = active
                                  ? current.filter((v) => v.toLowerCase() !== s.toLowerCase())
                                  : [...current, s];
                                updateCondition(index, { ...node, value: next });
                              }}
                              className={
                                "rounded-full px-2.5 py-0.5 text-xs font-medium transition-colors " +
                                (active
                                  ? "bg-primary/15 text-primary ring-1 ring-primary/40"
                                  : "bg-[var(--control-bg)] text-[var(--text-secondary)] hover:bg-[var(--control-bg-hover)] hover:text-foreground")
                              }
                            >
                              {s}
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                )}

                {!isBoolOp && isRelativeDate && (
                  <div className="flex items-center gap-1">
                    <Input
                      type="number"
                      min={1}
                      max={36500}
                      aria-label={t("homeRuleDays")}
                      value={Number(node.value ?? 30)}
                      onChange={(e) =>
                        updateCondition(index, {
                          ...node,
                          value: Math.max(1, Number(e.target.value)),
                        })
                      }
                      className={`${INPUT_CLS} w-20`}
                    />
                    {[7, 30, 90, 365].map((days) => (
                      <button
                        key={days}
                        type="button"
                        onClick={() => updateCondition(index, { ...node, value: days })}
                        className="rounded-md bg-[var(--control-bg)] px-2 py-1 text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--control-bg-hover)] hover:text-foreground"
                      >
                        {days}d
                      </button>
                    ))}
                  </div>
                )}

                {!isBoolOp && !isBetweenOp && !isListOp && !isRelativeDate && (
                  <>
                    <Input
                      type={
                        fieldSpec?.valueType === "number"
                          ? "number"
                          : fieldSpec?.valueType === "date"
                            ? "date"
                            : "text"
                      }
                      list={
                        fieldSpec?.suggestions?.length ? `rule-sugg-${depth}-${index}` : undefined
                      }
                      aria-label={t("homeRuleValue")}
                      value={String(node.value ?? "")}
                      onChange={(e) => {
                        const v =
                          fieldSpec?.valueType === "number"
                            ? Number(e.target.value)
                            : e.target.value;
                        updateCondition(index, { ...node, value: v });
                      }}
                      className={`${INPUT_CLS} w-auto min-w-36 flex-1`}
                    />
                    {fieldSpec?.suggestions && fieldSpec.suggestions.length > 0 && (
                      <datalist id={`rule-sugg-${depth}-${index}`}>
                        {fieldSpec.suggestions.map((s) => (
                          <option key={s} value={s} />
                        ))}
                      </datalist>
                    )}
                  </>
                )}

                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("homeRuleRemove")}
                  className="text-[var(--text-muted)] hover:text-foreground"
                  onClick={() => removeCondition(index)}
                >
                  <Trash2 className="size-3.5" aria-hidden />
                </Button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
