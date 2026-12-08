import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { useToast } from "@/hooks/use-toast";
import { api } from "@/lib/api";
import {
  clone,
  EMPTY_REPLAY,
  replayEventWeight,
  type ReplayState,
} from "@/lib/replay";
import type { ProjectDetail, TimelineEvent } from "@/lib/types";

interface Options {
  project: ProjectDetail | null;
  projectId: string;
  getTimeline: () => TimelineEvent[];
  onStart: () => void;
  onExit: () => void;
  onFrame: (project: ProjectDetail) => void;
}

export function useProjectReplay({ project, projectId, getTimeline, onStart, onExit, onFrame }: Options) {
  const { t } = useTranslation();
  const toast = useToast();
  const [replay, setReplay] = useState<ReplayState>(EMPTY_REPLAY);
  const [replayVersion, setReplayVersion] = useState(0);
  const timer = useRef<number | null>(null);
  const stateRef = useRef(replay);
  const handlers = useRef({ onStart, onExit, onFrame });

  useEffect(() => {
    stateRef.current = replay;
  });
  useEffect(() => {
    handlers.current = { onStart, onExit, onFrame };
  });

  function stopReplayTimer() {
    if (timer.current !== null) {
      window.clearTimeout(timer.current);
      timer.current = null;
    }
  }

  const scheduleReplayTick = useCallback((state: ReplayState) => {
    if (!state.active || !state.playing) return;
    if (state.frameIndex >= state.frames.length - 1) {
      const stopped = { ...state, playing: false };
      stateRef.current = stopped;
      setReplay(stopped);
      return;
    }
    stopReplayTimer();
    const frame = state.frames[state.frameIndex];
    const delay = Math.round((Number(state.stepMs) || 1100) * replayEventWeight(frame.event));
    // The ref keeps the timer free of updater side effects.
    timer.current = window.setTimeout(() => {
      const current = stateRef.current;
      if (!current.active) return;
      const nextIndex = current.frameIndex + 1;
      const next =
        nextIndex >= current.frames.length
          ? { ...current, playing: false }
          : { ...current, frameIndex: nextIndex };
      stateRef.current = next;
      setReplay(next);
      scheduleReplayTick(next);
    }, delay);
  }, []);

  function buildReplayFrames(source: ProjectDetail): ReplayState["frames"] {
    const sourceFacts = new Map(source.facts.map((fact) => [fact.id, fact]));
    const sourceIntents = new Map(source.intents.map((intent) => [intent.id, intent]));
    const sourceHints = new Map(source.hints.map((hint) => [hint.id, hint]));

    const origin = sourceFacts.get("origin");
    const goal = sourceFacts.get("goal");
    let currentProject: ProjectDetail["project"] = {
      ...clone(source.project),
      status: "active",
      reason: null,
    };
    let currentFacts = [origin, goal].filter((fact): fact is NonNullable<typeof fact> => Boolean(fact));
    let currentIntents: ProjectDetail["intents"] = [];
    let currentHints: ProjectDetail["hints"] = [];

    const seenFacts = new Set(currentFacts.map((fact) => fact.id));
    const seenHints = new Set<string>();
    const intentIndexById = new Map<string, number>();

    const events: TimelineEvent[] = [];

    for (const event of getTimeline()) {
      if (event.type !== "intent_declared" || !event.intentId) {
        events.push(event);
        continue;
      }
      const intent = sourceIntents.get(event.intentId);
      events.push({
        ...event,
        id: `reason-started-${event.intentId}`,
        type: "reason_started",
        timestamp: intent?.created_at ?? event.timestamp,
        actor: intent?.creator ?? event.actor,
        targetType: "reason",
        order: `${event.order}.reason`,
      });
      events.push(event);
      if (!intent?.worker) continue;
      events.push({
        ...event,
        id: `intent-running-${intent.id}`,
        type: "intent_running",
        timestamp: intent.last_heartbeat_at ?? intent.created_at,
        actor: intent.worker,
        order: `${event.order}.run`,
      });
    }

    const frames: ReplayState["frames"] = [];
    for (const event of events) {
      const intent = event.intentId ? sourceIntents.get(event.intentId) : undefined;
      if (event.type === "project_created") {
        currentProject = { ...currentProject, title: source.project.title, status: "active" };
      } else if (event.type === "hint_added") {
        const hint = sourceHints.get(event.targetId);
        if (hint && !seenHints.has(hint.id)) {
          seenHints.add(hint.id);
          currentHints = [...currentHints, hint];
        }
      } else if (event.type === "reason_started") {
        currentProject = {
          ...currentProject,
          reason: {
            worker: event.actor,
            trigger: "new_facts",
            started_at: event.timestamp,
            last_heartbeat_at: event.timestamp,
          },
        };
      } else if (event.type === "intent_declared") {
        if (intent) {
          currentProject = { ...currentProject, reason: null };
          if (!intentIndexById.has(intent.id)) {
            intentIndexById.set(intent.id, currentIntents.length);
            currentIntents = [
              ...currentIntents,
              {
                id: intent.id,
                from: intent.from,
                to: null,
                description: intent.description,
                creator: intent.creator,
                worker: null,
                last_heartbeat_at: null,
                created_at: intent.created_at,
                concluded_at: null,
              },
            ];
          }
        }
      } else if (event.type === "intent_running") {
        if (intent) {
          const idx = intentIndexById.get(intent.id);
          if (idx !== undefined) {
            const nextIntents = currentIntents.slice();
            nextIntents[idx] = {
              ...nextIntents[idx],
              worker: intent.worker ?? intent.creator,
              last_heartbeat_at: intent.last_heartbeat_at ?? intent.created_at,
            };
            currentIntents = nextIntents;
          }
        }
      } else if (event.type === "intent_concluded" || event.type === "project_completed") {
        if (intent) {
          const idx = intentIndexById.get(intent.id);
          if (idx !== undefined) {
            const nextIntents = currentIntents.slice();
            nextIntents[idx] = {
              ...nextIntents[idx],
              to: intent.to,
              worker: intent.worker ?? intent.creator,
              last_heartbeat_at: intent.last_heartbeat_at,
              concluded_at: intent.concluded_at,
            };
            currentIntents = nextIntents;
          }
          if (event.type === "project_completed") {
            currentProject = { ...currentProject, status: "completed" };
          } else if (intent.to) {
            const produced = sourceFacts.get(intent.to);
            if (produced && !seenFacts.has(produced.id)) {
              seenFacts.add(produced.id);
              currentFacts = [...currentFacts, produced];
            }
          }
        }
      }

      frames.push({
        event,
        project: {
          project: currentProject,
          facts: currentFacts,
          intents: currentIntents,
          hints: currentHints,
        },
      });
    }
    if (frames.length > 0) {
      const last = frames[frames.length - 1];
      last.project = {
        ...last.project,
        project: {
          ...last.project.project,
          status: source.project.status,
          reason: source.project.reason,
        },
      };
    }
    return frames;
  }

  async function startReplay() {
    if (!project || replay.active) return;
    handlers.current.onStart();
    try {
      const source = await api<ProjectDetail>("GET", `/projects/${projectId}`);
      const frames = buildReplayFrames(source);
      if (frames.length === 0) {
        toast.show(t("project.replay.empty"), "error");
        return;
      }
      stopReplayTimer();
      const next: ReplayState = {
        active: true,
        playing: true,
        stepMs: replay.stepMs,
        frameIndex: 0,
        frames,
        selectedProject: source,
      };
      stateRef.current = next;
      setReplay(next);
      handlers.current.onFrame(frames[0].project);
      setReplayVersion((value) => value + 1);
      scheduleReplayTick(next);
    } catch (error) {
      toast.show((error as Error).message, "error");
    }
  }

  // Keep the displayed graph in sync with the replay frame.
  useEffect(() => {
    if (!replay.active) return;
    const frame = replay.frames[replay.frameIndex];
    if (frame) handlers.current.onFrame(frame.project);
  }, [replay.active, replay.frameIndex, replay.frames]);

  useEffect(() => {
    if (replay.active && replay.playing) scheduleReplayTick(replay);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [replay.stepMs]);

  useEffect(() => () => stopReplayTimer(), []);

  async function exitReplay() {
    stopReplayTimer();
    stateRef.current = EMPTY_REPLAY;
    setReplay(EMPTY_REPLAY);
    setReplayVersion((value) => value + 1);
    await handlers.current.onExit();
  }

  function toggleReplayPlayback() {
    if (replay.playing) {
      stopReplayTimer();
      const next = { ...replay, playing: false };
      stateRef.current = next;
      setReplay(next);
      return;
    }
    if (replay.frameIndex >= replay.frames.length - 1) {
      restartReplay();
      return;
    }
    const next = { ...replay, playing: true };
    stateRef.current = next;
    setReplay(next);
    scheduleReplayTick(next);
  }

  function restartReplay() {
    if (!replay.active || replay.frames.length === 0) return;
    stopReplayTimer();
    handlers.current.onStart();
    const next = { ...replay, playing: true, frameIndex: 0 };
    stateRef.current = next;
    setReplay(next);
    setReplayVersion((value) => value + 1);
    scheduleReplayTick(next);
  }

  function setReplaySpeed(stepMs: string) {
    setReplay((current) => ({ ...current, stepMs }));
  }

  function resetReplay() {
    stopReplayTimer();
    stateRef.current = EMPTY_REPLAY;
    setReplay(EMPTY_REPLAY);
    setReplayVersion((value) => value + 1);
  }

  return {
    replay,
    replayVersion,
    startReplay,
    exitReplay,
    toggleReplayPlayback,
    restartReplay,
    setReplaySpeed,
    resetReplay,
  };
}

export type { ReplayState };
