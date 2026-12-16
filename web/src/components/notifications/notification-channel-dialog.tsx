import { type Dispatch, type SetStateAction, useMemo } from "react";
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
import { Switch } from "@/components/ui/switch";
import type { NotificationEvent, NotificationKind } from "@/lib/types";

export interface ChannelForm {
  name: string;
  kind: NotificationKind;
  enabled: boolean;
  events: NotificationEvent[];
  config: Record<string, string>;
}

interface NotificationChannelDialogProps {
  form: ChannelForm | null;
  editing: boolean;
  kinds: NotificationKind[];
  events: NotificationEvent[];
  kindFields: Record<NotificationKind, string[]>;
  kindHints: Record<NotificationKind, string>;
  valid: boolean;
  saving: boolean;
  setForm: Dispatch<SetStateAction<ChannelForm | null>>;
  save: () => void;
}

export function NotificationChannelDialog({
  form,
  editing,
  kinds,
  events,
  kindFields,
  kindHints,
  valid,
  saving,
  setForm,
  save,
}: NotificationChannelDialogProps) {
  const { t } = useTranslation();
  const kindItems = useMemo(
    () => kinds.map((kind) => ({ value: kind, label: t(`notifications.kinds.${kind}`) })),
    [kinds, t],
  );
  const selectedEvents = useMemo(() => new Set(form?.events ?? []), [form?.events]);

  return (
    <Dialog open={!!form} onOpenChange={(open) => !open && setForm(null)}>
      <DialogPopup className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {t(editing ? "notifications.form.editTitle" : "notifications.form.newTitle")}
          </DialogTitle>
          <DialogDescription>{t("notifications.form.description")}</DialogDescription>
        </DialogHeader>
        {form && (
          <DialogPanel className="grid gap-4">
            <Field>
              <FieldLabel htmlFor="channel-name">{t("notifications.form.name")}</FieldLabel>
              <Input
                id="channel-name"
                value={form.name}
                placeholder={t("notifications.form.namePlaceholder")}
                onChange={(event) =>
                  setForm((current) =>
                    current ? { ...current, name: event.target.value } : current,
                  )
                }
              />
            </Field>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field>
                <FieldLabel>{t("notifications.form.kind")}</FieldLabel>
                <Select
                  items={kindItems}
                  value={form.kind}
                  onValueChange={(value) => {
                    if (!value) return;
                    setForm((current) => {
                      if (!current) return current;
                      const kind = value as NotificationKind;
                      return {
                        ...current,
                        kind,
                        config: Object.fromEntries(
                          kindFields[kind].map((key) => [key, current.config[key] ?? ""]),
                        ),
                      };
                    });
                  }}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectPopup>
                    {kindItems.map((item) => (
                      <SelectItem key={item.value} value={item.value}>
                        {item.label}
                      </SelectItem>
                    ))}
                  </SelectPopup>
                </Select>
              </Field>
              <Field>
                <FieldLabel htmlFor="channel-enabled">{t("notifications.form.enabled")}</FieldLabel>
                <div className="flex h-8.5 items-center sm:h-8">
                  <Switch
                    id="channel-enabled"
                    checked={form.enabled}
                    onCheckedChange={(checked) =>
                      setForm((current) =>
                        current ? { ...current, enabled: checked } : current,
                      )
                    }
                  />
                </div>
              </Field>
            </div>

            <div className="grid gap-3">
              {kindFields[form.kind].map((key) => (
                <Field key={key}>
                  <FieldLabel htmlFor={`channel-${key}`}>
                    {t(`notifications.fields.${key}`)}
                  </FieldLabel>
                  <Input
                    id={`channel-${key}`}
                    value={form.config[key] ?? ""}
                    placeholder={t(`notifications.placeholders.${key}`)}
                    className="font-mono text-xs"
                    onChange={(event) =>
                      setForm((current) =>
                        current
                          ? {
                              ...current,
                              config: { ...current.config, [key]: event.target.value },
                            }
                          : current,
                      )
                    }
                  />
                </Field>
              ))}
              <p className="text-xs text-muted-foreground">{t(kindHints[form.kind])}</p>
            </div>

            <div className="grid gap-2">
              <Label>{t("notifications.form.events")}</Label>
              <div className="flex flex-wrap gap-1.5">
                {events.map((event) => {
                  const checked = selectedEvents.has(event);
                  return (
                    <Button
                      key={event}
                      type="button"
                      size="sm"
                      variant={checked ? "default" : "outline"}
                      aria-pressed={checked}
                      onClick={() =>
                        setForm((current) =>
                          current
                            ? {
                                ...current,
                                events: checked
                                  ? current.events.filter((item) => item !== event)
                                  : [...current.events, event],
                              }
                            : current,
                        )
                      }
                    >
                      {t(`notifications.events.${event}`)}
                    </Button>
                  );
                })}
              </div>
              <p className="text-xs text-muted-foreground">{t("notifications.form.eventsNote")}</p>
            </div>
          </DialogPanel>
        )}
        <DialogFooter>
          <DialogClose render={<Button variant="outline" />}>{t("common.cancel")}</DialogClose>
          <Button onClick={save} disabled={!valid || saving} loading={saving}>
            {saving ? t("common.saving") : t("common.save")}
          </Button>
        </DialogFooter>
      </DialogPopup>
    </Dialog>
  );
}
