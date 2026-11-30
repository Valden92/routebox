import { describe, expect, it, vi } from "vitest";
import type { EventsResponse } from "./api";
import {
  changeEventRetention,
  confirmEventRetention,
  eventRetentionError,
  parseEventLimit,
} from "./events-retention";
const snapshot: EventsResponse = {
  version: 1,
  limit: 500,
  events: Array.from({ length: 6 }, (_, i) => ({
    id: String(i),
    at: "2026-11-30T10:00:00Z",
    kind: "rules" as const,
    level: "info" as const,
    reason: "rules_changed",
    outcome: "rules_published",
    title: "Правила",
    detail: "Опубликованы",
  })),
  persistenceWarning: false,
};
describe("event retention", () => {
  it.each(["", "0", "-1", "1.5", "1e3", "10001", "Infinity", "abc"])(
    "rejects invalid setting %s",
    (text) => {
      expect(parseEventLimit(text)).toBeNull();
    },
  );
  it("accepts integer bounds and normalizes whitespace", () => {
    expect(parseEventLimit("1")).toBe(1);
    expect(parseEventLimit(" 10000 ")).toBe(10000);
  });
  it("does not write invalid or unchanged values", async () => {
    const actions = { confirm: vi.fn(), save: vi.fn() };
    await expect(changeEventRetention("0", snapshot, actions)).rejects.toThrow("от 1 до 10 000");
    expect(await changeEventRetention("500", snapshot, actions)).toBeNull();
    expect(actions.save).not.toHaveBeenCalled();
    expect(actions.confirm).not.toHaveBeenCalled();
  });
  it("increases capacity without deletion confirmation", async () => {
    const result = { ...snapshot, limit: 1000 };
    const actions = { confirm: vi.fn(), save: vi.fn(async () => result) };
    expect(await changeEventRetention("1000", snapshot, actions)).toBe(result);
    expect(actions.confirm).not.toHaveBeenCalled();
    expect(actions.save).toHaveBeenCalledWith({
      limit: 1000,
      expectedLimit: 500,
      confirmedRemove: 0,
    });
  });
  it("does not prompt when a smaller limit still holds all entries", async () => {
    const actions = { confirm: vi.fn(), save: vi.fn(async () => ({ ...snapshot, limit: 10 })) };
    await changeEventRetention("10", snapshot, actions);
    expect(actions.confirm).not.toHaveBeenCalled();
    expect(actions.save).toHaveBeenCalledTimes(1);
  });
  it("cancellation never saves or changes the snapshot", async () => {
    const actions = { confirm: vi.fn(async () => false), save: vi.fn() };
    expect(await changeEventRetention("2", snapshot, actions)).toBeNull();
    expect(actions.confirm).toHaveBeenCalledWith(4);
    expect(actions.save).not.toHaveBeenCalled();
    expect(snapshot.events).toHaveLength(6);
  });
  it("confirms exactly the removed count and preserves concurrency guards", async () => {
    const actions = {
      confirm: vi.fn(async () => true),
      save: vi.fn(async () => ({ ...snapshot, limit: 2, events: snapshot.events.slice(0, 2) })),
    };
    await changeEventRetention("2", snapshot, actions);
    expect(actions.save).toHaveBeenCalledWith({ limit: 2, expectedLimit: 500, confirmedRemove: 4 });
  });
  it("reports stale confirmation and write failures without leaking raw errors", () => {
    expect(eventRetentionError({ code: "event_history_changed" })).toContain("подтвердите заново");
    expect(eventRetentionError(new RangeError("secret"))).toContain("от 1 до 10 000");
    const text = eventRetentionError(new Error("token=secret"));
    expect(text).toContain("проверьте сохранённый лимит");
    expect(text).not.toContain("история сохранены");
    expect(text).not.toContain("secret");
    expect(eventRetentionError({ code: "event_history_write_failed" })).toContain(
      "Прежний лимит и история сохранены",
    );
    expect(eventRetentionError({ code: "invalid_event_limit" })).toContain("от 1 до 10 000");
  });
});

describe("retention confirmation", () => {
  it.each(["cancel", "confirm", "dismiss"])(
    "resolves %s through the shared modal lifecycle",
    async (choice) => {
      class Element {
        isConnected = true;
        focus = vi.fn();
        listeners = new Map<string, () => void>();
        addEventListener(event: string, action: () => void) {
          this.listeners.set(event, action);
        }
      }
      const cancel = new Element();
      const confirm = new Element();
      const previous = new Element();
      let onClose: (() => void) | undefined;
      const modal = {
        open: vi.fn((_title: string, _html: string, close?: () => void) => {
          onClose = close;
        }),
        close: vi.fn(() => onClose?.()),
      };
      vi.stubGlobal("HTMLElement", Element);
      vi.stubGlobal("document", {
        activeElement: previous,
        querySelector: (selector: string) =>
          selector === "#events-retention-cancel" ? cancel : confirm,
      });
      try {
        const pending = confirmEventRetention(4, modal);
        expect(modal.open.mock.calls[0][1]).toContain("<strong>4</strong>");
        expect(cancel.focus).toHaveBeenCalledOnce();
        if (choice === "dismiss") modal.close();
        else (choice === "cancel" ? cancel : confirm).listeners.get("click")!();
        expect(await pending).toBe(choice === "confirm");
        expect(previous.focus).toHaveBeenCalledOnce();
      } finally {
        vi.unstubAllGlobals();
      }
    },
  );
});
