import { expect, test, vi } from "vitest";
import { render } from "vitest-browser-react";
import { MemoryRouter } from "react-router-dom";

import { PrefsProvider } from "@/hooks/use-prefs";
import { ToastProvider } from "@/hooks/use-toast";
import { ProjectsPage } from "@/pages/projects";

function project(id: string, title: string, scheduleId: string | null) {
  return {
    id,
    title,
    status: "completed",
    bootstrap_enabled: false,
    max_steps: null,
    schedule_id: scheduleId,
    created_at: "2026-01-01T00:00:00Z",
    reason: null,
    fact_count: 2,
    intent_count: 1,
    working_intent_count: 0,
    unclaimed_intent_count: 0,
    hint_count: 0,
  };
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "content-type": "application/json" },
  });
}

function stubRoutes(projects: unknown[], schedules: unknown[]) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/schedules")) return json(schedules);
      if (url.endsWith("/projects")) return json(projects);
      return json({});
    }),
  );
}

function mount() {
  render(
    <ToastProvider>
      <PrefsProvider>
        <MemoryRouter initialEntries={["/"]}>
          <ProjectsPage />
        </MemoryRouter>
      </PrefsProvider>
    </ToastProvider>,
  );
}

test("projects started by a schedule collapse into a group", async () => {
  stubRoutes(
    [project("proj_001", "manual", null), project("proj_002", "run a", "sch_1"), project("proj_003", "run b", "sch_1")],
    [{ id: "sch_1", name: "nightly" }],
  );

  mount();

  await vi.waitFor(() => expect(document.body.textContent).toContain("nightly"), { timeout: 5000 });
  expect(document.body.textContent).toContain("2 runs");
  expect(document.body.textContent).toContain("manual");
  // Members stay collapsed until the group is opened.
  expect(document.body.textContent).not.toContain("proj_002");

  const toggle = [...document.querySelectorAll("button")].find((button) =>
    button.getAttribute("title")?.includes("Show"),
  );
  expect(toggle).toBeTruthy();
  toggle!.click();

  await vi.waitFor(() => expect(document.body.textContent).toContain("proj_002"), { timeout: 5000 });
  expect(document.body.textContent).toContain("proj_003");
  expect(document.body.textContent).toContain("run a");
});

test("projects without a schedule stay flat", async () => {
  stubRoutes([project("proj_001", "manual", null)], []);

  mount();

  await vi.waitFor(() => expect(document.body.textContent).toContain("manual"), { timeout: 5000 });
  expect(document.body.textContent).toContain("proj_001");
  expect(document.body.textContent).not.toContain("runs");
});

function detail(hints: unknown[]) {
  return {
    project: project("proj_001", "manual", null),
    facts: [
      { id: "origin", description: "start" },
      { id: "goal", description: "finish" },
    ],
    intents: [],
    hints,
  };
}

function setFieldValue(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const proto =
    element instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")!.set!;
  setter.call(element, value);
  element.dispatchEvent(new Event("input", { bubbles: true }));
}

test("forking lets you edit origin, goal, and hints and add new hints", async () => {
  const bodies: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith("/schedules")) return json([]);
      if (url.endsWith("/projects")) return json([project("proj_001", "manual", null)]);
      if (url.endsWith("/projects/proj_001/fork")) {
        bodies.push(String(init?.body ?? ""));
        return json(detail([]));
      }
      if (url.endsWith("/projects/proj_001")) {
        return json(
          detail([
            { id: "h001", content: "keep clue", creator: "alice", created_at: "2026-01-01T00:00:00Z" },
            { id: "h002", content: "drop clue", creator: "bob", created_at: "2026-01-02T00:00:00Z" },
          ]),
        );
      }
      return json({});
    }),
  );

  mount();

  await vi.waitFor(() => expect(document.body.textContent).toContain("manual"), { timeout: 5000 });
  const fork = [...document.querySelectorAll("button")].find(
    (button) => button.getAttribute("title") === "Fork",
  );
  expect(fork).toBeTruthy();
  fork!.click();

  const originInput = await vi.waitFor(() => {
    const el = document.querySelector<HTMLTextAreaElement>("#fork-origin");
    expect(el?.value).toBe("start");
    return el!;
  }, { timeout: 5000 });
  const goalInput = document.querySelector<HTMLTextAreaElement>("#fork-goal")!;
  expect(goalInput.value).toBe("finish");

  setFieldValue(originInput, "updated start");
  setFieldValue(goalInput, "updated finish");

  const checkboxes = [...document.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')];
  expect(checkboxes.map((box) => box.checked)).toEqual([true, true]);

  // Drop the second source hint and edit the first one.
  checkboxes[1].click();
  await vi.waitFor(() => expect(checkboxes[1].checked).toBe(false));

  const hintInputs = [
    ...document.querySelectorAll<HTMLInputElement>('[role="dialog"] input[aria-label="Hint content"]'),
  ];
  expect(hintInputs.map((input) => input.value)).toEqual(["keep clue", "drop clue"]);
  setFieldValue(hintInputs[0], "edited clue");

  // Add a brand-new hint.
  const addButton = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (button) => button.textContent?.trim() === "Add",
  );
  expect(addButton).toBeTruthy();
  addButton!.click();

  const updatedHintInputs = await vi.waitFor(() => {
    const inputs = [
      ...document.querySelectorAll<HTMLInputElement>('[role="dialog"] input[aria-label="Hint content"]'),
    ];
    expect(inputs.length).toBe(3);
    return inputs;
  }, { timeout: 5000 });
  setFieldValue(updatedHintInputs[2], "fresh clue");

  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (button) => button.textContent?.trim() === "Fork",
  );
  confirm!.click();

  await vi.waitFor(() => expect(bodies.length).toBe(1), { timeout: 5000 });
  expect(JSON.parse(bodies[0])).toEqual({
    title: "manual (fork)",
    origin: "updated start",
    goal: "updated finish",
    hints: [
      { content: "edited clue", creator: "alice" },
      { content: "fresh clue", creator: "Human" },
    ],
  });
});

test("forking blocks blank origin and focuses the invalid field", async () => {
  const bodies: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith("/schedules")) return json([]);
      if (url.endsWith("/projects")) return json([project("proj_001", "manual", null)]);
      if (url.endsWith("/projects/proj_001/fork")) {
        bodies.push(String(init?.body ?? ""));
        return json(detail([]));
      }
      if (url.endsWith("/projects/proj_001")) {
        return json(detail([]));
      }
      return json({});
    }),
  );

  mount();

  await vi.waitFor(() => expect(document.body.textContent).toContain("manual"), { timeout: 5000 });
  const fork = [...document.querySelectorAll("button")].find(
    (button) => button.getAttribute("title") === "Fork",
  );
  fork!.click();

  const originInput = await vi.waitFor(() => {
    const el = document.querySelector<HTMLTextAreaElement>("#fork-origin");
    expect(el?.value).toBe("start");
    return el!;
  }, { timeout: 5000 });

  setFieldValue(originInput, "   ");
  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (button) => button.textContent?.trim() === "Fork",
  );
  confirm!.click();

  await vi.waitFor(() => expect(originInput.getAttribute("aria-invalid")).toBe("true"), { timeout: 5000 });
  expect(document.activeElement).toBe(originInput);
  expect(bodies).toEqual([]);
});
