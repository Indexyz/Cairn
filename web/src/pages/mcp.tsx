import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Pencil, Plug, Plus, Search, Trash2 } from "lucide-react";

import { ConfirmDialog } from "@/components/confirm-dialog";
import {
  type MCPForm,
  MCPServerDialog,
  type PairRow,
} from "@/components/mcp/mcp-server-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Frame, FrameFooter, FramePanel } from "@/components/ui/frame";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tooltip, TooltipPopup, TooltipTrigger } from "@/components/ui/tooltip";
import { useToast } from "@/hooks/use-toast";
import { api } from "@/lib/api";
import type { MCPServer, MCPTransport } from "@/lib/types";

export const MCP_TRANSPORTS: MCPTransport[] = ["stdio", "http", "sse"];

const NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/;

let nextPairId = 1;

function emptyForm(): MCPForm {
  return { name: "", type: "stdio", command: "", args: "", url: "", env: [], headers: [] };
}

function pairsOf(values: Record<string, string>): PairRow[] {
  return Object.entries(values).map(([key, value]) => ({ id: nextPairId++, key, value }));
}

function toForm(server: MCPServer): MCPForm {
  return {
    name: server.name,
    type: server.type,
    command: server.command,
    args: server.args.join("\n"),
    url: server.url,
    env: pairsOf(server.env),
    headers: pairsOf(server.headers),
  };
}

function toRecord(rows: PairRow[]): Record<string, string> {
  const record: Record<string, string> = {};
  for (const row of rows) {
    const key = row.key.trim();
    if (key) record[key] = row.value;
  }
  return record;
}

function payloadOf(form: MCPForm) {
  const stdio = form.type === "stdio";
  return {
    name: form.name.trim(),
    type: form.type,
    command: stdio ? form.command.trim() : "",
    args: stdio
      ? form.args
          .split("\n")
          .map((line) => line.trim())
          .filter(Boolean)
      : [],
    url: stdio ? "" : form.url.trim(),
    env: toRecord(form.env),
    headers: stdio ? {} : toRecord(form.headers),
  };
}

export function useMCPPage() {
  const toast = useToast();
  const { t } = useTranslation();
  const [servers, setServers] = useState<MCPServer[]>([]);
  const [query, setQuery] = useState("");
  const [form, setForm] = useState<MCPForm | null>(null);
  const [originalName, setOriginalName] = useState<string | null>(null);
  const [removal, setRemoval] = useState<MCPServer | null>(null);
  const [saving, setSaving] = useState(false);

  async function load() {
    try {
      setServers(await api<MCPServer[]>("GET", "/mcp"));
    } catch (error) {
      toast.show((error as Error).message, "error");
    }
  }

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 5000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return servers;
    return servers.filter(
      (server) =>
        server.name.toLowerCase().includes(needle) ||
        server.command.toLowerCase().includes(needle) ||
        server.url.toLowerCase().includes(needle),
    );
  }, [servers, query]);

  function openCreate() {
    setOriginalName(null);
    setForm(emptyForm());
  }

  function openEdit(server: MCPServer) {
    setOriginalName(server.name);
    setForm(toForm(server));
  }

  function updatePair(list: "env" | "headers", id: number, patch: Partial<PairRow>) {
    setForm((current) =>
      current
        ? {
            ...current,
            [list]: current[list].map((row) => (row.id === id ? { ...row, ...patch } : row)),
          }
        : current,
    );
  }

  function addPair(list: "env" | "headers") {
    setForm((current) =>
      current
        ? { ...current, [list]: [...current[list], { id: nextPairId++, key: "", value: "" }] }
        : current,
    );
  }

  function removePair(list: "env" | "headers", id: number) {
    setForm((current) =>
      current ? { ...current, [list]: current[list].filter((row) => row.id !== id) } : current,
    );
  }

  async function save() {
    if (!form || saving) return;
    const payload = payloadOf(form);
    setSaving(true);
    try {
      if (originalName === null) await api("POST", "/mcp", payload);
      else await api("PUT", `/mcp/${encodeURIComponent(originalName)}`, payload);
      toast.show(
        t(originalName === null ? "mcp.toast.created" : "mcp.toast.updated"),
        "success",
      );
      setForm(null);
      setOriginalName(null);
      await load();
    } catch (error) {
      toast.show((error as Error).message, "error");
    } finally {
      setSaving(false);
    }
  }

  async function remove() {
    if (!removal) return;
    try {
      await api("DELETE", `/mcp/${encodeURIComponent(removal.name)}`);
      toast.show(t("mcp.toast.deleted", { name: removal.name }), "success");
      setRemoval(null);
      await load();
    } catch (error) {
      toast.show((error as Error).message, "error");
    }
  }

  const valid = Boolean(
    form &&
      NAME_PATTERN.test(form.name.trim()) &&
      (form.type === "stdio" ? form.command.trim() : /^https?:\/\/.+/.test(form.url.trim())),
  );

  return {
    addPair,
    filtered,
    form,
    load,
    openCreate,
    openEdit,
    originalName,
    query,
    removal,
    remove,
    removePair,
    save,
    saving,
    servers,
    setForm,
    setQuery,
    setRemoval,
    updatePair,
    valid,
  };
}

export function MCPPage() {
  const {
    addPair,
    filtered,
    form,
    openCreate,
    openEdit,
    originalName,
    query,
    removal,
    remove,
    removePair,
    save,
    saving,
    servers,
    setForm,
    setQuery,
    setRemoval,
    updatePair,
    valid,
  } = useMCPPage();
  const { t } = useTranslation();

  return (
    <div className="flex h-full flex-col overflow-hidden">
      <header className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b bg-background px-6 py-4">
        <div className="min-w-0">
          <h1 className="font-heading text-lg font-semibold tracking-tight text-foreground">
            {t("mcp.title")}
          </h1>
          <p className="mt-0.5 text-xs text-muted-foreground">{t("mcp.subtitle")}</p>
        </div>
        <Button onClick={openCreate}>
          <Plus className="size-4" />
          {t("mcp.newServer")}
        </Button>
      </header>

      <div className="flex-1 overflow-y-auto p-6">
        <div className="mx-auto flex w-full max-w-5xl flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2">
            <InputGroup className="w-full max-w-xs">
              <InputGroupAddon align="inline-start">
                <Search className="size-4" />
              </InputGroupAddon>
              <InputGroupInput
                type="search"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                placeholder={t("mcp.searchPlaceholder")}
              />
            </InputGroup>
            <Badge variant="outline" className="ml-auto tabular-nums">
              {t("mcp.count", { shown: filtered.length, total: servers.length })}
            </Badge>
          </div>

          <Frame>
            <FramePanel className="overflow-hidden p-0">
              <Table>
                <TableHeader>
                  <TableRow className="hover:bg-transparent">
                    <TableHead className="w-48">{t("mcp.header.name")}</TableHead>
                    <TableHead className="w-24">{t("mcp.header.type")}</TableHead>
                    <TableHead>{t("mcp.header.target")}</TableHead>
                    <TableHead className="w-20 text-right">{t("mcp.header.env")}</TableHead>
                    <TableHead className="w-20 text-right">{t("mcp.header.headers")}</TableHead>
                    <TableHead className="w-24 text-right">{t("mcp.header.actions")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.length === 0 ? (
                    <TableRow className="hover:bg-transparent">
                      <TableCell colSpan={6} className="p-0">
                        <Empty className="py-12">
                          <EmptyHeader>
                            <EmptyMedia variant="icon">
                              <Plug />
                            </EmptyMedia>
                            <EmptyTitle>{t("mcp.empty")}</EmptyTitle>
                          </EmptyHeader>
                        </Empty>
                      </TableCell>
                    </TableRow>
                  ) : (
                    filtered.map((server) => (
                      <TableRow key={server.name}>
                        <TableCell className="font-mono text-xs font-medium text-foreground">
                          <span className="rounded-md border bg-muted/60 px-1.5 py-0.5">
                            {server.name}
                          </span>
                        </TableCell>
                        <TableCell>
                          <Badge variant="secondary">{server.type}</Badge>
                        </TableCell>
                        <TableCell className="max-w-md truncate font-mono text-xs text-muted-foreground">
                          {server.type === "stdio"
                            ? [server.command, ...server.args].join(" ")
                            : server.url}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {Object.keys(server.env).length}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {Object.keys(server.headers).length}
                        </TableCell>
                        <TableCell>
                          <div className="flex items-center justify-end gap-1">
                            <Tooltip>
                              <TooltipTrigger
                                render={
                                  <Button
                                    variant="ghost"
                                    size="icon-xs"
                                    title={t("common.edit")}
                                    aria-label={t("common.edit")}
                                    onClick={() => openEdit(server)}
                                  />
                                }
                              >
                                <Pencil className="size-3.5" />
                              </TooltipTrigger>
                              <TooltipPopup>{t("common.edit")}</TooltipPopup>
                            </Tooltip>
                            <Tooltip>
                              <TooltipTrigger
                                render={
                                  <Button
                                    variant="ghost"
                                    size="icon-xs"
                                    className="text-destructive-foreground hover:bg-destructive/8 hover:text-destructive-foreground"
                                    title={t("common.delete")}
                                    aria-label={t("common.delete")}
                                    onClick={() => setRemoval(server)}
                                  />
                                }
                              >
                                <Trash2 className="size-3.5" />
                              </TooltipTrigger>
                              <TooltipPopup>{t("common.delete")}</TooltipPopup>
                            </Tooltip>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </FramePanel>
            <FrameFooter className="py-2.5 text-xs text-muted-foreground">
              {t("mcp.footer")}
            </FrameFooter>
          </Frame>
        </div>
      </div>

      <MCPServerDialog
        form={form}
        originalName={originalName}
        transports={MCP_TRANSPORTS}
        namePattern={NAME_PATTERN}
        valid={valid}
        saving={saving}
        setForm={setForm}
        addPair={addPair}
        updatePair={updatePair}
        removePair={removePair}
        save={save}
      />

      <ConfirmDialog
        open={!!removal}
        title={t("mcp.removal.title")}
        description={t("mcp.removal.body", { name: removal?.name ?? "" })}
        onCancel={() => setRemoval(null)}
        onConfirm={() => void remove()}
      />
    </div>
  );
}
