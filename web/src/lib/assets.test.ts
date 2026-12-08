import { expect, test } from "vitest";

import { coverageVariant, groupAssetsByKind, summarizeAssetCoverage } from "@/lib/assets";
import type { Asset, AssetCoverage, AssetKind } from "@/lib/types";

function asset(id: string, kind: AssetKind, value: string, coverage: AssetCoverage): Asset {
  return {
    id,
    kind,
    value,
    parent_id: null,
    attrs: {},
    source: "test",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    intent_ids: [],
    fact_ids: [],
    coverage,
  };
}

test("summarizeAssetCoverage counts every state", () => {
  const summary = summarizeAssetCoverage([
    asset("a001", "ip", "10.0.0.1", "tested"),
    asset("a002", "ip", "10.0.0.2", "in_progress"),
    asset("a003", "ip", "10.0.0.3", "untested"),
    asset("a004", "ip", "10.0.0.4", "untested"),
  ]);
  expect(summary).toEqual({ total: 4, tested: 1, inProgress: 1, untested: 2, percent: 25 });
});

test("summarizeAssetCoverage handles an empty project", () => {
  expect(summarizeAssetCoverage([])).toEqual({
    total: 0,
    tested: 0,
    inProgress: 0,
    untested: 0,
    percent: 0,
  });
});

test("groupAssetsByKind follows the kind hierarchy and sorts values", () => {
  const groups = groupAssetsByKind([
    asset("a003", "endpoint", "https://b.example.com/login", "untested"),
    asset("a002", "subdomain", "b.example.com", "untested"),
    asset("a001", "subdomain", "a.example.com", "tested"),
  ]);
  expect(groups.map((group) => group.kind)).toEqual(["subdomain", "endpoint"]);
  expect(groups[0].assets.map((item) => item.value)).toEqual(["a.example.com", "b.example.com"]);
});

test("coverageVariant maps states to badge variants", () => {
  expect(coverageVariant("tested")).toBe("success");
  expect(coverageVariant("in_progress")).toBe("warning");
  expect(coverageVariant("untested")).toBe("secondary");
});
