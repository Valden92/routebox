import { describe, expect, it } from "vitest";
import type { EventsResponse, JournalEvent } from "./api";
import { EventsController, eventTime, eventsMarkup, filterEvents } from "./events";
const events: JournalEvent[] = [
  {
    id: "1",
    at: "2026-11-30T10:00:00Z",
    kind: "rules",
    level: "info",
    reason: "rules_changed",
    outcome: "rules_published",
    title: "Обновление правил",
    detail: "Без перезапуска VPN",
  },
  {
    id: "2",
    at: "2026-11-30T09:00:00Z",
    kind: "server",
    level: "error",
    reason: "subscription_changed",
    outcome: "rolled_back",
    title: "Применение сервера",
    detail: "Выполнен откат",
  },
];
const response: EventsResponse = { version: 1, limit: 500, events, persistenceWarning: false };
describe("event journal", () => {
  it("combines search, type and error filters without changing stored order", () => {
    expect(filterEvents(events, { query: "", kind: "all", level: "all" })).toEqual(events);
    expect(filterEvents(events, { query: " ОТКАТ ", kind: "server", level: "error" })).toEqual([
      events[1],
    ]);
    expect(filterEvents(events, { query: "", kind: "rules", level: "error" })).toEqual([]);
    expect(filterEvents(events, { query: "подписки", kind: "all", level: "all" })).toEqual([
      events[1],
    ]);
    expect(filterEvents(events, { query: "", kind: "all", level: "info" })).toEqual([events[0]]);
    expect(events[0].id).toBe("1");
  });
  it("escapes every dynamic field and distinguishes failures", () => {
    const html = eventsMarkup([
      {
        ...events[1],
        title: '<img src=x onerror="x">',
        detail: "<script>secret</script>",
        id: '" onclick="x',
        at: '" onfocus="x',
      },
    ]);
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script>");
    expect(html).toContain("&lt;img");
    expect(html).toContain("event-error");
    expect(html).toContain("Ошибка");
    expect(html).toContain("Время неизвестно");
    expect(eventTime(events[0].at)).toContain("30.11.2026");
  });
  it("deduplicates overlapping loads and retains history on failure with a safe error flag", async () => {
    let resolve!: (value: EventsResponse) => void;
    let calls = 0;
    const states: { pending: boolean; error: boolean; count: number }[] = [];
    const controller = new EventsController(
      () => {
        calls++;
        if (calls === 1)
          return new Promise((done) => {
            resolve = done;
          });
        return Promise.reject(new Error("secret-api-token"));
      },
      (state) =>
        states.push({
          pending: state.pending,
          error: state.error,
          count: state.data?.events.length ?? 0,
        }),
    );
    const first = controller.refresh();
    await controller.refresh();
    expect(calls).toBe(1);
    resolve(response);
    await first;
    await controller.refresh();
    expect(states[states.length - 1]).toEqual({ pending: false, error: true, count: 2 });
    expect(JSON.stringify(states)).not.toContain("secret");
  });
  it("can recover after a first failed load", async () => {
    let last: EventsResponse | null = null;
    let calls = 0;
    const controller = new EventsController(
      async () => {
        if (++calls === 1) throw new Error("offline");
        return response;
      },
      (state) => {
        last = state.data;
      },
    );
    await controller.refresh();
    expect(last).toBeNull();
    await controller.refresh();
    expect(last).toEqual(response);
  });
});

it.each([false, true])(
  "a stale poll cannot overwrite a saved retention change (reject=%s)",
  async (reject) => {
    let resolve!: (data: EventsResponse) => void;
    let fail!: (error: Error) => void;
    let last: EventsResponse | null = null;
    const controller = new EventsController(
      () =>
        new Promise((ok, bad) => {
          resolve = ok;
          fail = bad;
        }),
      (state) => {
        last = state.data;
      },
    );
    const pending = controller.refresh();
    const saved = { ...response, limit: 1000 };
    controller.accept(saved);
    if (reject) fail(new Error("old request"));
    else resolve(response);
    await pending;
    expect(last).toEqual(saved);
  },
);
