import { type Dispatch, type SetStateAction, useMemo } from "react";
import { Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogPanel,
  DialogPopup,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectItem,
  SelectPopup,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import type { MCPTransport } from "@/lib/types";

export interface PairRow {
  id: number;
  key: string;
  value: string;
}

export interface MCPForm {
  name: string;
  type: MCPTransport;
  command: string;
  args: string;
  url: string;
  env: PairRow[];
  headers: PairRow[];
}

interface KeyValueSectionProps {
  label: string;
  rows: PairRow[];
  onAdd: () => void;
  onUpdate: (id: number, patch: Partial<PairRow>) => void;
  onRemove: (id: number) => void;
}

function KeyValueSection({ label, rows, onAdd, onUpdate, onRemove }: KeyValueSectionProps) {
  const { t } = useTranslation();
  return (
    <div className="grid gap-2">
      <div className="flex items-center justify-between">
        <Label>{label}</Label>
        <Button type="button" variant="ghost" size="xs" onClick={onAdd}>
          <Plus className="size-3.5" />
          {t("common.add")}
        </Button>
      </div>
      {rows.map((row) => (
        <div key={row.id} className="flex items-center gap-2">
          <Input
            value={row.key}
            placeholder={t("mcp.form.keyPlaceholder")}
            className="font-mono text-xs"
            onChange={(event) => onUpdate(row.id, { key: event.target.value })}
          />
          <Input
            value={row.value}
            placeholder={t("mcp.form.valuePlaceholder")}
            className="font-mono text-xs"
            onChange={(event) => onUpdate(row.id, { value: event.target.value })}
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("common.remove")}
            onClick={() => onRemove(row.id)}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      ))}
    </div>
  );
}

interface MCPServerDialogProps {
  form: MCPForm | null;
  originalName: string | null;
  transports: MCPTransport[];
  namePattern: RegExp;
  valid: boolean;
  saving: boolean;
  setForm: Dispatch<SetStateAction<MCPForm | null>>;
  addPair: (field: "env" | "headers") => void;
  updatePair: (field: "env" | "headers", id: number, patch: Partial<PairRow>) => void;
  removePair: (field: "env" | "headers", id: number) => void;
  save: () => Promise<void>;
}

export function MCPServerDialog({
  form,
  originalName,
  transports,
  namePattern,
  valid,
  saving,
  setForm,
  addPair,
  updatePair,
  removePair,
  save,
}: MCPServerDialogProps) {
  const { t } = useTranslation();
  const transportItems = useMemo(
    () => transports.map((item) => ({ value: item, label: item })),
    [transports],
  );
  const nameInvalid = Boolean(
    form && form.name.trim() !== "" && !namePattern.test(form.name.trim()),
  );

  return (
    <Dialog open={!!form} onOpenChange={(open) => !open && setForm(null)}>
      <DialogPopup className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {t(originalName ? "mcp.form.editTitle" : "mcp.form.newTitle")}
          </DialogTitle>
          <DialogDescription>{t("mcp.form.description")}</DialogDescription>
        </DialogHeader>

        {form && (
          <DialogPanel className="grid gap-4">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field>
                <FieldLabel htmlFor="mcp-name">{t("mcp.form.name")}</FieldLabel>
                <Input
                  id="mcp-name"
                  value={form.name}
                  placeholder="filesystem"
                  aria-invalid={nameInvalid}
                  onChange={(event) =>
                    setForm((current) =>
                      current ? { ...current, name: event.target.value } : current,
                    )
                  }
                />
                {nameInvalid && (
                  <p className="text-xs text-destructive-foreground">{t("mcp.form.nameHint")}</p>
                )}
              </Field>
              <Field>
                <FieldLabel>{t("mcp.form.type")}</FieldLabel>
                <Select
                  items={transportItems}
                  value={form.type}
                  onValueChange={(value) => {
                    if (!value) return;
                    setForm((current) =>
                      current ? { ...current, type: value as MCPTransport } : current,
                    );
                  }}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectPopup>
                    {transportItems.map((item) => (
                      <SelectItem key={item.value} value={item.value}>
                        {item.label}
                      </SelectItem>
                    ))}
                  </SelectPopup>
                </Select>
              </Field>
            </div>

            {form.type === "stdio" ? (
              <>
                <Field>
                  <FieldLabel htmlFor="mcp-command">{t("mcp.form.command")}</FieldLabel>
                  <Input
                    id="mcp-command"
                    value={form.command}
                    placeholder="npx"
                    onChange={(event) =>
                      setForm((current) =>
                        current ? { ...current, command: event.target.value } : current,
                      )
                    }
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="mcp-args">{t("mcp.form.args")}</FieldLabel>
                  <Textarea
                    id="mcp-args"
                    value={form.args}
                    placeholder={t("mcp.form.argsPlaceholder")}
                    className="min-h-20 font-mono text-xs"
                    onChange={(event) =>
                      setForm((current) =>
                        current ? { ...current, args: event.target.value } : current,
                      )
                    }
                  />
                </Field>
              </>
            ) : (
              <Field>
                <FieldLabel htmlFor="mcp-url">{t("mcp.form.url")}</FieldLabel>
                <Input
                  id="mcp-url"
                  value={form.url}
                  placeholder="https://mcp.example.com/sse"
                  onChange={(event) =>
                    setForm((current) =>
                      current ? { ...current, url: event.target.value } : current,
                    )
                  }
                />
              </Field>
            )}

            <KeyValueSection
              label={t("mcp.form.env")}
              rows={form.env}
              onAdd={() => addPair("env")}
              onUpdate={(id, patch) => updatePair("env", id, patch)}
              onRemove={(id) => removePair("env", id)}
            />

            {form.type !== "stdio" && (
              <KeyValueSection
                label={t("mcp.form.headers")}
                rows={form.headers}
                onAdd={() => addPair("headers")}
                onUpdate={(id, patch) => updatePair("headers", id, patch)}
                onRemove={(id) => removePair("headers", id)}
              />
            )}
          </DialogPanel>
        )}

        <DialogFooter>
          <DialogClose render={<Button variant="outline" />} disabled={saving}>
            {t("common.cancel")}
          </DialogClose>
          <Button onClick={() => void save()} disabled={!valid || saving} loading={saving}>
            {saving ? t("common.saving") : t("common.save")}
          </Button>
        </DialogFooter>
      </DialogPopup>
    </Dialog>
  );
}
