import {
  type Dispatch,
  type FormEvent,
  type RefObject,
  type SetStateAction,
  useRef,
  useState,
} from "react";
import { GitFork, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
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
import { Textarea } from "@/components/ui/textarea";

export interface ForkHintDraft {
  key: string;
  sourceId?: string;
  content: string;
  creator: string;
  createdAt?: string;
  included: boolean;
}

export interface ForkFormState {
  title: string;
  origin: string;
  goal: string;
  hints: ForkHintDraft[];
}

interface ForkProjectDialogProps {
  forking: { id: string; title: string } | null;
  onClose: () => void;
  forkForm: ForkFormState;
  setForkForm: Dispatch<SetStateAction<ForkFormState>>;
  nextHintId: { current: number };
  actorName: string;
  forkLoading: boolean;
  forkLoadFailed: boolean;
  forkingBusy: boolean;
  forkProject: () => void;
}

interface ForkRequiredTextareaProps {
  id: string;
  name: string;
  label: string;
  placeholder: string;
  value: string;
  invalid: boolean;
  errorMessage: string;
  textareaRef: RefObject<HTMLTextAreaElement | null>;
  onChange: (value: string) => void;
  onBlur: () => void;
}

function ForkRequiredTextarea({
  id,
  name,
  label,
  placeholder,
  value,
  invalid,
  errorMessage,
  textareaRef,
  onChange,
  onBlur,
}: ForkRequiredTextareaProps) {
  const errorId = `${id}-error`;
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Textarea
        ref={textareaRef}
        id={id}
        name={name}
        required
        aria-invalid={invalid || undefined}
        aria-describedby={invalid ? errorId : undefined}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        onBlur={onBlur}
        placeholder={placeholder}
        rows={2}
      />
      {invalid && (
        <p id={errorId} role="alert" className="text-xs text-destructive-foreground">
          {errorMessage}
        </p>
      )}
    </Field>
  );
}

interface ForkHintRowProps {
  hint: ForkHintDraft;
  onToggle: (key: string) => void;
  onChangeContent: (key: string, content: string) => void;
  onRemove: (key: string) => void;
}

function ForkHintRow({ hint, onToggle, onChangeContent, onRemove }: ForkHintRowProps) {
  const { t } = useTranslation();

  if (hint.sourceId !== undefined) {
    return (
      <div className="flex items-start gap-2.5">
        <Checkbox
          className="mt-2"
          checked={hint.included}
          aria-label={t("projects.fork.toggleHint")}
          onCheckedChange={() => onToggle(hint.key)}
        />
        <div className="grid flex-1 gap-1">
          <Input
            value={hint.content}
            disabled={!hint.included}
            aria-label={t("projects.fork.hintInputLabel")}
            placeholder={t("projects.new.hintPlaceholder")}
            onChange={(event) => onChangeContent(hint.key, event.target.value)}
          />
          <span className="text-xs text-muted-foreground">
            {hint.creator}
            {hint.createdAt ? ` · ${hint.createdAt}` : ""}
          </span>
        </div>
      </div>
    );
  }

  return (
    <div className="flex items-center gap-2">
      <Input
        value={hint.content}
        aria-label={t("projects.fork.hintInputLabel")}
        placeholder={t("projects.new.hintPlaceholder")}
        onChange={(event) => onChangeContent(hint.key, event.target.value)}
      />
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        aria-label={t("projects.fork.removeHint")}
        onClick={() => onRemove(hint.key)}
      >
        <Trash2 className="size-3.5" />
      </Button>
    </div>
  );
}

interface ForkHintsSectionProps {
  hints: ForkHintDraft[];
  actorName: string;
  onToggleSourceHint: (key: string) => void;
  onSetAllSourceHints: (included: boolean) => void;
  onChangeHintContent: (key: string, content: string) => void;
  onAddHint: () => void;
  onRemoveHint: (key: string) => void;
}

function ForkHintsSection({
  hints,
  actorName,
  onToggleSourceHint,
  onSetAllSourceHints,
  onChangeHintContent,
  onAddHint,
  onRemoveHint,
}: ForkHintsSectionProps) {
  const { t } = useTranslation();
  const sourceHints = hints.filter((hint) => hint.sourceId !== undefined);
  const selectedSourceCount = sourceHints.filter((hint) => hint.included).length;
  const includedHintCount = hints.filter(
    (hint) => hint.included && hint.content.trim().length > 0,
  ).length;
  const hasNewHints = hints.some((hint) => hint.sourceId === undefined);

  return (
    <div className="grid gap-2">
      <div className="flex items-center justify-between gap-2">
        <Label>{t("projects.fork.hintsLabel")}</Label>
        <div className="flex items-center gap-2 text-xs">
          {sourceHints.length > 0 && (
            <>
              <Button
                type="button"
                variant="link"
                size="xs"
                disabled={selectedSourceCount === sourceHints.length}
                onClick={() => onSetAllSourceHints(true)}
              >
                {t("projects.fork.selectAll")}
              </Button>
              <Button
                type="button"
                variant="link"
                size="xs"
                disabled={selectedSourceCount === 0}
                onClick={() => onSetAllSourceHints(false)}
              >
                {t("projects.fork.selectNone")}
              </Button>
            </>
          )}
          <Button type="button" variant="ghost" size="xs" onClick={onAddHint}>
            <Plus className="size-3.5" />
            {t("projects.fork.addHint")}
          </Button>
        </div>
      </div>
      <div className="grid max-h-60 gap-2 overflow-y-auto rounded-lg border bg-muted/32 p-2">
        {hints.length === 0 ? (
          <p className="p-1 text-xs text-muted-foreground">{t("projects.fork.noHints")}</p>
        ) : (
          hints.map((hint) => (
            <ForkHintRow
              key={hint.key}
              hint={hint}
              onToggle={onToggleSourceHint}
              onChangeContent={onChangeHintContent}
              onRemove={onRemoveHint}
            />
          ))
        )}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <span>{t("projects.fork.hintsSummary", { count: includedHintCount })}</span>
        {hasNewHints && <span>{t("projects.new.hintCreator", { actor: actorName })}</span>}
      </div>
    </div>
  );
}

interface ForkDialogFieldsProps {
  forkForm: ForkFormState;
  setForkForm: Dispatch<SetStateAction<ForkFormState>>;
  nextHintId: { current: number };
  actorName: string;
  forkLoading: boolean;
  forkLoadFailed: boolean;
  originInvalid: boolean;
  goalInvalid: boolean;
  originRef: RefObject<HTMLTextAreaElement | null>;
  goalRef: RefObject<HTMLTextAreaElement | null>;
  onFieldInvalid: (field: "origin" | "goal", invalid: boolean) => void;
}

function ForkDialogFields({
  forkForm,
  setForkForm,
  nextHintId,
  actorName,
  forkLoading,
  forkLoadFailed,
  originInvalid,
  goalInvalid,
  originRef,
  goalRef,
  onFieldInvalid,
}: ForkDialogFieldsProps) {
  const { t } = useTranslation();

  if (forkLoading) {
    return (
      <p className="rounded-lg border bg-muted/32 p-3 text-xs text-muted-foreground">
        {t("common.loading")}
      </p>
    );
  }

  if (forkLoadFailed) {
    return (
      <p className="rounded-lg border bg-muted/32 p-3 text-xs text-muted-foreground">
        {t("projects.fork.detailFailed")}
      </p>
    );
  }

  return (
    <>
      <ForkRequiredTextarea
        id="fork-origin"
        name="origin"
        label={t("projects.fork.originLabel")}
        placeholder={t("projects.new.origin")}
        value={forkForm.origin}
        invalid={originInvalid}
        errorMessage={t("projects.fork.fieldRequired")}
        textareaRef={originRef}
        onChange={(value) => {
          setForkForm((form) => ({ ...form, origin: value }));
          if (originInvalid && value.trim()) onFieldInvalid("origin", false);
        }}
        onBlur={() => {
          if (!forkForm.origin.trim()) onFieldInvalid("origin", true);
        }}
      />

      <ForkRequiredTextarea
        id="fork-goal"
        name="goal"
        label={t("projects.fork.goalLabel")}
        placeholder={t("projects.new.goal")}
        value={forkForm.goal}
        invalid={goalInvalid}
        errorMessage={t("projects.fork.fieldRequired")}
        textareaRef={goalRef}
        onChange={(value) => {
          setForkForm((form) => ({ ...form, goal: value }));
          if (goalInvalid && value.trim()) onFieldInvalid("goal", false);
        }}
        onBlur={() => {
          if (!forkForm.goal.trim()) onFieldInvalid("goal", true);
        }}
      />

      <ForkHintsSection
        hints={forkForm.hints}
        actorName={actorName}
        onToggleSourceHint={(key) =>
          setForkForm((form) => ({
            ...form,
            hints: form.hints.map((hint) =>
              hint.key === key ? { ...hint, included: !hint.included } : hint,
            ),
          }))
        }
        onSetAllSourceHints={(included) =>
          setForkForm((form) => ({
            ...form,
            hints: form.hints.map((hint) =>
              hint.sourceId !== undefined ? { ...hint, included } : hint,
            ),
          }))
        }
        onChangeHintContent={(key, content) =>
          setForkForm((form) => ({
            ...form,
            hints: form.hints.map((hint) => (hint.key === key ? { ...hint, content } : hint)),
          }))
        }
        onAddHint={() => {
          const key = `new-${nextHintId.current++}`;
          setForkForm((form) => ({
            ...form,
            hints: [...form.hints, { key, content: "", creator: actorName, included: true }],
          }));
        }}
        onRemoveHint={(key) =>
          setForkForm((form) => ({
            ...form,
            hints: form.hints.filter((hint) => hint.key !== key),
          }))
        }
      />
    </>
  );
}

export function ForkProjectDialog(props: ForkProjectDialogProps) {
  const {
    forking,
    onClose,
    forkForm,
    setForkForm,
    nextHintId,
    actorName,
    forkLoading,
    forkLoadFailed,
    forkingBusy,
    forkProject,
  } = props;
  const { t } = useTranslation();
  const originRef = useRef<HTMLTextAreaElement>(null);
  const goalRef = useRef<HTMLTextAreaElement>(null);
  const [invalidState, setInvalidState] = useState<{
    projectId: string;
    origin: boolean;
    goal: boolean;
  } | null>(null);

  const activeInvalid = forking && invalidState?.projectId === forking.id ? invalidState : null;

  function setFieldInvalid(field: "origin" | "goal", invalid: boolean) {
    if (!forking) return;
    setInvalidState((current) => {
      const base =
        current && current.projectId === forking.id
          ? current
          : { projectId: forking.id, origin: false, goal: false };
      return { ...base, [field]: invalid };
    });
  }

  function handleClose() {
    setInvalidState(null);
    onClose();
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!forking || forkingBusy || forkLoading) return;
    if (!forkLoadFailed) {
      const missingOrigin = forkForm.origin.trim().length === 0;
      const missingGoal = forkForm.goal.trim().length === 0;
      if (missingOrigin || missingGoal) {
        setInvalidState({ projectId: forking.id, origin: missingOrigin, goal: missingGoal });
        (missingOrigin ? originRef : goalRef).current?.focus();
        return;
      }
    }
    setInvalidState(null);
    forkProject();
  }

  return (
    <Dialog open={!!forking} onOpenChange={(open) => !open && handleClose()}>
      <DialogPopup className="sm:max-w-xl">
        <form className="flex min-h-0 flex-1 flex-col" onSubmit={handleSubmit} noValidate>
          <DialogHeader>
            <DialogTitle>{t("projects.fork.title")}</DialogTitle>
            <DialogDescription>
              {t("projects.fork.description", {
                label: forking ? `${forking.id} - ${forking.title}` : "",
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogPanel className="grid gap-4">
            <Field>
              <FieldLabel htmlFor="fork-title">{t("projects.fork.titleLabel")}</FieldLabel>
              <Input
                id="fork-title"
                name="title"
                value={forkForm.title}
                onChange={(event) =>
                  setForkForm((form) => ({ ...form, title: event.target.value }))
                }
              />
            </Field>
            <ForkDialogFields
              forkForm={forkForm}
              setForkForm={setForkForm}
              nextHintId={nextHintId}
              actorName={actorName}
              forkLoading={forkLoading}
              forkLoadFailed={forkLoadFailed}
              originInvalid={Boolean(activeInvalid?.origin)}
              goalInvalid={Boolean(activeInvalid?.goal)}
              originRef={originRef}
              goalRef={goalRef}
              onFieldInvalid={setFieldInvalid}
            />
          </DialogPanel>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={handleClose} disabled={forkingBusy}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={forkingBusy || forkLoading} loading={forkingBusy}>
              <GitFork className="size-4" />
              {forkingBusy ? t("common.saving") : t("projects.fork.confirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogPopup>
    </Dialog>
  );
}
