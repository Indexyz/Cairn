import type { Asset, AssetCoverage, AssetKind } from "@/lib/types";

/** Asset kinds, widest scope first, mirroring the server order. */
export const ASSET_KINDS: AssetKind[] = [
  "root_domain",
  "subdomain",
  "ip",
  "service",
  "app",
  "endpoint",
];

export interface AssetCoverageSummary {
  total: number;
  tested: number;
  inProgress: number;
  untested: number;
  /** Share of assets with at least one concluded intent, 0-100. */
  percent: number;
}

export interface AssetGroup {
  kind: AssetKind;
  assets: Asset[];
}

export function summarizeAssetCoverage(assets: Asset[]): AssetCoverageSummary {
  let tested = 0;
  let inProgress = 0;
  for (const asset of assets) {
    if (asset.coverage === "tested") tested += 1;
    else if (asset.coverage === "in_progress") inProgress += 1;
  }
  const total = assets.length;
  return {
    total,
    tested,
    inProgress,
    untested: total - tested - inProgress,
    percent: total === 0 ? 0 : Math.round((tested / total) * 100),
  };
}

/** Groups assets by kind in hierarchy order, sorting values inside each group. */
export function groupAssetsByKind(assets: Asset[]): AssetGroup[] {
  const groups: AssetGroup[] = [];
  for (const kind of ASSET_KINDS) {
    const ofKind = assets
      .filter((asset) => asset.kind === kind)
      .sort((left, right) => left.value.localeCompare(right.value));
    if (ofKind.length > 0) groups.push({ kind, assets: ofKind });
  }
  // Keep unknown kinds visible instead of dropping observations the server added.
  const known = new Set<string>(ASSET_KINDS);
  const unknown = assets.filter((asset) => !known.has(asset.kind));
  if (unknown.length > 0) groups.push({ kind: unknown[0].kind, assets: unknown });
  return groups;
}

export function coverageVariant(coverage: AssetCoverage): "success" | "warning" | "secondary" {
  if (coverage === "tested") return "success";
  if (coverage === "in_progress") return "warning";
  return "secondary";
}
