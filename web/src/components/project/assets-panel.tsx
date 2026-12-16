import { useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight, Plus, Server, Trash2 } from "lucide-react";

import { ConfirmDialog } from "@/components/confirm-dialog";
import { Badge } from "@/components/ui/badge";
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
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select, SelectItem, SelectPopup, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useToast } from "@/hooks/use-toast";
import { api } from "@/lib/api";
import { ASSET_KINDS, coverageVariant, groupAssetsByKind, summarizeAssetCoverage } from "@/lib/assets";
import type { Asset, AssetKind, ProjectDetail } from "@/lib/types";

export interface AssetsPanelProps {
  project: ProjectDetail;
  onSelectIntent: (intentId: string) => void;
  onSelectFact: (factId: string) => void;
  onChanged: () => void;
}

export function AssetsPanel({
  project,
  onSelectIntent,
  onSelectFact,
  onChanged,
}: AssetsPanelProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const assets = useMemo(() => project.assets ?? [], [project.assets]);
  const coverage = useMemo(() => summarizeAssetCoverage(assets), [assets]);
  const groups = useMemo(() => groupAssetsByKind(assets), [assets]);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [addOpen, setAddOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Asset | null>(null);
  const [deleting, setDeleting] = useState(false);

  const toggle = (assetId: string) =>
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(assetId)) next.delete(assetId);
      else next.add(assetId);
      return next;
    });

  async function removeAsset() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api("DELETE", `/projects/${project.project.id}/assets/${deleteTarget.id}`);
      setDeleteTarget(null);
      onChanged();
      toast.show(t("project.assets.toast.deleted", { value: deleteTarget.value }));
    } catch (error) {
      toast.show((error as Error).message, "error");
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="space-y-3">
      <section className="rounded-xl border bg-card p-3 shadow-xs/5">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            {t("project.assets.coverage.title")}
          </h3>
          <span className="font-mono text-xs tabular-nums text-foreground">
            {t("project.assets.coverage.percent", { percent: coverage.percent })}
          </span>
        </div>
        <progress
          className="asset-coverage mt-2 w-full"
          max={Math.max(coverage.total, 1)}
          value={coverage.tested}
          aria-label={t("project.assets.coverage.label", {
            tested: coverage.tested,
            total: coverage.total,
          })}
        />
        <dl className="mt-2.5 grid grid-cols-3 gap-2 text-xs">
          <div>
            <dt className="text-muted-foreground">{t("project.assets.coverage.tested")}</dt>
            <dd className="font-mono tabular-nums text-foreground">{coverage.tested}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t("project.assets.coverage.inProgress")}</dt>
            <dd className="font-mono tabular-nums text-foreground">{coverage.inProgress}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t("project.assets.coverage.untested")}</dt>
            <dd className="font-mono tabular-nums text-foreground">{coverage.untested}</dd>
          </div>
        </dl>
        <Button size="xs" variant="outline" className="mt-3 w-full" onClick={() => setAddOpen(true)}>
          <Plus />
          {t("project.assets.add.action")}
        </Button>
      </section>

      {groups.length === 0 ? (
        <Empty className="rounded-xl border border-dashed px-4 py-10">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <Server />
            </EmptyMedia>
            <EmptyTitle className="text-sm">{t("project.assets.empty")}</EmptyTitle>
          </EmptyHeader>
        </Empty>
      ) : (
        groups.map((group) => (
          <section key={group.kind} className="space-y-1.5">
            <h3 className="px-1 text-xs font-medium text-muted-foreground">
              {t(`project.assets.kinds.${group.kind}`)}
              <span className="ml-1 tabular-nums">({group.assets.length})</span>
            </h3>
            <ul className="space-y-1.5">
              {group.assets.map((asset) => (
                <AssetRow
                  key={asset.id}
                  asset={asset}
                  project={project}
                  expanded={expanded.has(asset.id)}
                  onToggle={() => toggle(asset.id)}
                  onSelectIntent={onSelectIntent}
                  onSelectFact={onSelectFact}
                  onDelete={() => setDeleteTarget(asset)}
                />
              ))}
            </ul>
          </section>
        ))
      )}

      <AddAssetDialog
        open={addOpen}
        projectId={project.project.id}
        onOpenChange={setAddOpen}
        onCreated={(asset) => {
          onChanged();
          toast.show(t("project.assets.toast.added", { value: asset.value }));
        }}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title={t("project.assets.remove.title")}
        description={t("project.assets.remove.body", { value: deleteTarget?.value ?? "" })}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={removeAsset}
        confirmDisabled={deleting}
      />
    </div>
  );
}

function AssetRow({
  asset,
  project,
  expanded,
  onToggle,
  onSelectIntent,
  onSelectFact,
  onDelete,
}: {
  asset: Asset;
  project: ProjectDetail;
  expanded: boolean;
  onToggle: () => void;
  onSelectIntent: (intentId: string) => void;
  onSelectFact: (factId: string) => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation();
  const panelId = `asset-panel-${asset.id}`;
  const intents = asset.intent_ids
    .map((id) => project.intents.find((intent) => intent.id === id))
    .filter((intent): intent is NonNullable<typeof intent> => Boolean(intent));
  const facts = asset.fact_ids
    .map((id) => project.facts.find((fact) => fact.id === id))
    .filter((fact): fact is NonNullable<typeof fact> => Boolean(fact));

  return (
    <li className="rounded-xl border bg-card shadow-xs/5">
      <div className="flex items-start gap-1 p-2">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          aria-controls={panelId}
          aria-label={t(expanded ? "project.assets.collapse" : "project.assets.expand", {
            value: asset.value,
          })}
          className="mt-0.5 rounded-md p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          {expanded ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
        </button>
        <div className="min-w-0 flex-1">
          <p className="font-mono text-xs break-all text-foreground">{asset.value}</p>
          <div className="mt-1 flex flex-wrap items-center gap-1">
            <Badge variant="outline" size="sm" className="font-mono">
              {asset.id}
            </Badge>
            <Badge variant={coverageVariant(asset.coverage)} size="sm">
              {t(`project.assets.coverage.${asset.coverage}`)}
            </Badge>
            <span className="text-[11px] text-muted-foreground">
              {t("project.assets.counts", { intents: intents.length, facts: facts.length })}
            </span>
          </div>
        </div>
        <Button
          variant="ghost"
          size="icon-xs"
          onClick={onDelete}
          aria-label={t("project.assets.remove.action", { value: asset.value })}
        >
          <Trash2 />
        </Button>
      </div>

      {expanded && (
        <div id={panelId} className="space-y-2 border-t px-2.5 py-2">
          {intents.length === 0 && facts.length === 0 && (
            <p className="text-xs text-muted-foreground">{t("project.assets.noLinks")}</p>
          )}
          {intents.length > 0 && (
            <div className="space-y-1">
              <h4 className="text-[11px] font-medium text-muted-foreground">
                {t("project.assets.intents")}
              </h4>
              <ul className="space-y-1">
                {intents.map((intent) => (
                  <li key={intent.id}>
                    <button
                      type="button"
                      onClick={() => onSelectIntent(intent.id)}
                      className="w-full rounded-lg border bg-background px-2 py-1.5 text-left transition-colors hover:bg-accent/50"
                    >
                      <span className="font-mono text-[11px] text-muted-foreground">{intent.id}</span>
                      <p className="line-clamp-2 text-xs break-words text-foreground">
                        {intent.description}
                      </p>
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {facts.length > 0 && (
            <div className="space-y-1">
              <h4 className="text-[11px] font-medium text-muted-foreground">
                {t("project.assets.facts")}
              </h4>
              <ul className="space-y-1">
                {facts.map((fact) => (
                  <li key={fact.id}>
                    <button
                      type="button"
                      onClick={() => onSelectFact(fact.id)}
                      className="w-full rounded-lg border bg-background px-2 py-1.5 text-left transition-colors hover:bg-accent/50"
                    >
                      <span className="font-mono text-[11px] text-muted-foreground">{fact.id}</span>
                      <p className="line-clamp-2 text-xs break-words text-foreground">
                        {fact.description}
                      </p>
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {Object.keys(asset.attrs ?? {}).length > 0 && (
            <dl className="grid grid-cols-2 gap-y-1 text-[11px]">
              {Object.entries(asset.attrs).map(([key, value]) => (
                <div key={key} className="contents">
                  <dt className="text-muted-foreground">{key}</dt>
                  <dd className="text-right font-mono break-all text-foreground">{value}</dd>
                </div>
              ))}
            </dl>
          )}
        </div>
      )}
    </li>
  );
}

function AddAssetDialog({
  open,
  projectId,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  projectId: string;
  onOpenChange: (open: boolean) => void;
  onCreated: (asset: Asset) => void;
}) {
  const { t } = useTranslation();
  const [kind, setKind] = useState<AssetKind>("subdomain");
  const [value, setValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const valueRef = useRef<HTMLInputElement | null>(null);

  const kindItems = useMemo(
    () => ASSET_KINDS.map((item) => ({ value: item, label: t(`project.assets.kinds.${item}`) })),
    [t],
  );

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const asset = await api<Asset>("POST", `/projects/${projectId}/assets`, { kind, value });
      setValue("");
      onOpenChange(false);
      onCreated(asset);
    } catch (submitError) {
      setError((submitError as Error).message);
      valueRef.current?.focus();
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogPopup>
        <form onSubmit={submit} noValidate={false}>
          <DialogHeader>
            <DialogTitle>{t("project.assets.add.title")}</DialogTitle>
            <DialogDescription>{t("project.assets.add.description")}</DialogDescription>
          </DialogHeader>
          <DialogPanel className="space-y-3">
            <Field>
              <FieldLabel htmlFor="asset-kind">{t("project.assets.add.kind")}</FieldLabel>
              <Select
                items={kindItems}
                value={kind}
                onValueChange={(next) => {
                  if (next) setKind(next as AssetKind);
                }}
              >
                <SelectTrigger aria-label={t("project.assets.add.kind")}>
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
              <FieldLabel htmlFor="asset-value">{t("project.assets.add.value")}</FieldLabel>
              <Input
                id="asset-value"
                ref={valueRef}
                nativeInput
                required
                maxLength={512}
                value={value}
                onChange={(event) => {
                  setValue(event.target.value);
                  if (error) setError(null);
                }}
                placeholder={t("project.assets.add.placeholder")}
                aria-invalid={error ? true : undefined}
                aria-describedby="asset-value-hint"
              />
              <FieldDescription id="asset-value-hint">
                {t("project.assets.add.hint")}
              </FieldDescription>
            </Field>
            {error && (
              <p role="alert" className="text-xs text-destructive-foreground">
                {error}
              </p>
            )}
          </DialogPanel>
          <DialogFooter>
            <DialogClose render={<Button variant="outline" type="button" />}>
              {t("common.cancel")}
            </DialogClose>
            <Button type="submit" loading={submitting} disabled={submitting}>
              {t("project.assets.add.submit")}
            </Button>
          </DialogFooter>
        </form>
      </DialogPopup>
    </Dialog>
  );
}
