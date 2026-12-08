import type { Intent, ProjectDetail, TimelineEvent } from "@/lib/types";

export function isBootstrapIntent(intent: Intent | null | undefined): boolean {
  return Boolean(
    intent &&
      intent.description === "bootstrap" &&
      intent.creator === "dispatcher.bootstrap" &&
      intent.from.length === 1 &&
      intent.from[0] === "origin" &&
      intent.to === null,
  );
}

export function getProducingIntent(
  project: ProjectDetail | null,
  factId: string,
): Intent | null {
  return project ? (project.intents.find((intent) => intent.to === factId) ?? null) : null;
}

function resolveBucket(bucket: TimelineEvent[]): TimelineEvent[] {
  if (bucket.length <= 1) return bucket;

  const eventById = new Map(bucket.map((event) => [event.id, event]));
  const declareEventIdByIntent = new Map<string, string>();
  const produceEventIdByFact = new Map<string, string>();
  const outgoing = new Map(bucket.map((event) => [event.id, new Set<string>()]));
  const incomingCount = new Map(bucket.map((event) => [event.id, 0]));

  const addDependency = (beforeId?: string, afterId?: string) => {
    if (!beforeId || !afterId || beforeId === afterId) return;
    const deps = outgoing.get(beforeId);
    if (!deps || deps.has(afterId)) return;
    deps.add(afterId);
    incomingCount.set(afterId, (incomingCount.get(afterId) ?? 0) + 1);
  };

  for (const event of bucket) {
    if (event.type === "intent_declared" && event.intentId) {
      declareEventIdByIntent.set(event.intentId, event.id);
    }
    if (event.producedFactId) produceEventIdByFact.set(event.producedFactId, event.id);
  }

  for (const event of bucket) {
    if ((event.type === "intent_concluded" || event.type === "project_completed") && event.intentId) {
      addDependency(declareEventIdByIntent.get(event.intentId), event.id);
    }
    for (const factId of event.sourceFactIds) {
      addDependency(produceEventIdByFact.get(factId), event.id);
    }
  }

  // Binary min-heap keyed by Number(event.order) for O(K log K) topological sort.
  const heap: TimelineEvent[] = [];
  const pushHeap = (item: TimelineEvent) => {
    heap.push(item);
    let idx = heap.length - 1;
    const itemOrder = Number(item.order);
    while (idx > 0) {
      const parent = (idx - 1) >> 1;
      if (Number(heap[parent].order) <= itemOrder) break;
      heap[idx] = heap[parent];
      heap[parent] = item;
      idx = parent;
    }
  };
  const popHeap = (): TimelineEvent | undefined => {
    if (heap.length === 0) return undefined;
    const top = heap[0];
    const last = heap.pop()!;
    if (heap.length > 0) {
      heap[0] = last;
      const lastOrder = Number(last.order);
      let idx = 0;
      const len = heap.length;
      while (true) {
        const left = (idx << 1) + 1;
        const right = left + 1;
        let smallest = idx;
        let smallestOrder = lastOrder;
        if (left < len) {
          const leftOrder = Number(heap[left].order);
          if (leftOrder < smallestOrder) {
            smallest = left;
            smallestOrder = leftOrder;
          }
        }
        if (right < len && Number(heap[right].order) < smallestOrder) {
          smallest = right;
        }
        if (smallest === idx) break;
        heap[idx] = heap[smallest];
        heap[smallest] = last;
        idx = smallest;
      }
    }
    return top;
  };

  for (const event of bucket) {
    if ((incomingCount.get(event.id) ?? 0) === 0) pushHeap(event);
  }
  const ordered: TimelineEvent[] = [];

  while (heap.length > 0) {
    const event = popHeap();
    if (!event) break;
    ordered.push(event);
    for (const nextId of outgoing.get(event.id) ?? []) {
      const remaining = (incomingCount.get(nextId) ?? 0) - 1;
      incomingCount.set(nextId, remaining);
      if (remaining === 0) {
        const next = eventById.get(nextId);
        if (next) pushHeap(next);
      }
    }
  }

  if (ordered.length === bucket.length) return ordered;
  const placed = new Set(ordered.map((event) => event.id));
  return [
    ...ordered,
    ...bucket
      .filter((event) => !placed.has(event.id))
      .sort((a, b) => Number(a.order) - Number(b.order)),
  ];
}

export function buildTimeline(project: ProjectDetail | null): TimelineEvent[] {
  if (!project) return [];
  const events: TimelineEvent[] = [];
  let order = 0;
  const factsById = new Map(project.facts.map((fact) => [fact.id, fact]));
  const origin = factsById.get("origin");
  const goal = factsById.get("goal");

  events.push({
    id: `project-created-${project.project.id}`,
    type: "project_created",
    timestamp: project.project.created_at,
    actor: "system",
    title: project.project.title,
    meta: [origin?.description ?? null, goal ? `goal: ${goal.description}` : null].filter(
      (item): item is string => Boolean(item),
    ),
    targetType: "fact",
    targetId: "origin",
    order: order++,
    intentId: null,
    producedFactId: null,
    sourceFactIds: [],
  });

  for (const hint of project.hints) {
    events.push({
      id: `hint-${hint.id}`,
      type: "hint_added",
      timestamp: hint.created_at,
      actor: hint.creator,
      title: hint.content,
      meta: [],
      targetType: "hints",
      targetId: hint.id,
      order: order++,
      intentId: null,
      producedFactId: null,
      sourceFactIds: [],
    });
  }

  for (const intent of project.intents) {
    events.push({
      id: `intent-declared-${intent.id}`,
      type: "intent_declared",
      timestamp: intent.created_at,
      actor: intent.creator,
      title: intent.description,
      meta: [intent.id, `from ${intent.from.join(", ")}`],
      targetType: "intent",
      targetId: intent.id,
      order: order++,
      intentId: intent.id,
      producedFactId: null,
      sourceFactIds: [...intent.from],
    });

    if (!intent.concluded_at || !intent.to) continue;

    if (intent.to === "goal") {
      events.push({
        id: `project-completed-${intent.id}`,
        type: "project_completed",
        timestamp: intent.concluded_at,
        actor: intent.worker ?? intent.creator,
        title: intent.description,
        meta: [intent.id, `from ${intent.from.join(", ")}`],
        targetType: "fact",
        targetId: "goal",
        order: order++,
        intentId: intent.id,
        producedFactId: "goal",
        sourceFactIds: [...intent.from],
      });
      continue;
    }

    const fact = factsById.get(intent.to);
    events.push({
      id: `intent-concluded-${intent.id}`,
      type: "intent_concluded",
      timestamp: intent.concluded_at,
      actor: intent.worker ?? intent.creator,
      title: fact ? fact.description : intent.description,
      meta: [intent.id, `produced ${intent.to}`, `from ${intent.from.join(", ")}`],
      targetType: "fact",
      targetId: intent.to,
      order: order++,
      intentId: intent.id,
      producedFactId: intent.to,
      sourceFactIds: [...intent.from],
    });
  }

  const chronological = [...events].sort(
    (a, b) => a.timestamp.localeCompare(b.timestamp) || Number(a.order) - Number(b.order),
  );

  const resolved: TimelineEvent[] = [];
  for (let index = 0; index < chronological.length; ) {
    const bucket = [chronological[index]];
    let cursor = index + 1;
    while (cursor < chronological.length && chronological[cursor].timestamp === chronological[index].timestamp) {
      bucket.push(chronological[cursor]);
      cursor += 1;
    }
    resolved.push(...resolveBucket(bucket));
    index = cursor;
  }

  return resolved.map((entry, index) => ({ ...entry, isLast: index === resolved.length - 1 }));
}

export function timelineEventBadge(entry: TimelineEvent): string {
  const labels: Record<string, string> = {
    project_created: "project.timeline.badge.project",
    hint_added: "project.timeline.badge.hint",
    reason_started: "project.timeline.badge.reason",
    intent_declared: "project.timeline.badge.intent",
    intent_running: "project.timeline.badge.execute",
    intent_concluded: "project.timeline.badge.conclude",
    project_completed: "project.timeline.badge.complete",
  };
  return labels[entry.type] ?? "project.timeline.badge.event";
}

export function timelineEventBadgeClass(entry: TimelineEvent): string {
  const classes: Record<string, string> = {
    project_created: "bg-secondary text-secondary-foreground",
    hint_added: "bg-warning/12 text-warning-foreground dark:bg-warning/16",
    reason_started: "bg-info/12 text-info-foreground dark:bg-info/16",
    intent_declared: "bg-violet-500/12 text-violet-700 dark:bg-violet-500/20 dark:text-violet-300",
    intent_running: "bg-warning/12 text-warning-foreground dark:bg-warning/16",
    intent_concluded: "bg-success/12 text-success-foreground dark:bg-success/16",
    project_completed: "bg-destructive/12 text-destructive-foreground dark:bg-destructive/20",
  };
  return classes[entry.type] ?? "bg-secondary text-secondary-foreground";
}

export function timelineEventDotClass(entry: TimelineEvent): string {
  const classes: Record<string, string> = {
    project_created: "bg-slate-400",
    hint_added: "bg-amber-400",
    reason_started: "bg-sky-400",
    intent_declared: "bg-violet-400",
    intent_running: "bg-amber-400",
    intent_concluded: "bg-teal-400",
    project_completed: "bg-rose-400",
  };
  return classes[entry.type] ?? "bg-slate-300";
}

export function timelineEventIsInteractive(entry: TimelineEvent | null): boolean {
  if (!entry) return false;
  return ["fact", "intent", "hints", "reason"].includes(entry.targetType);
}

export function timelineEventTriggersGraphFocus(entry: TimelineEvent | null): boolean {
  if (!entry) return false;
  return entry.targetType === "fact" || entry.targetType === "intent";
}
