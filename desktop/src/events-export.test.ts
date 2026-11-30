import { beforeEach, expect, it, vi } from "vitest";
import type { EventsResponse } from "./api";
const mocks = vi.hoisted(() => ({ invoke: vi.fn(), isTauri: vi.fn(() => true) }));
vi.mock("@tauri-apps/api/core", () => mocks);
import { saveEventsExport } from "./events-view";
const data: EventsResponse = { version: 1, limit: 500, events: [], persistenceWarning: false };
beforeEach(() => {
  mocks.invoke.mockReset();
});
it("exports all events through a native save command without a caller-provided path", async () => {
  mocks.invoke.mockResolvedValue("/Downloads/router-box-events-test.json");
  expect(await saveEventsExport(data)).toContain("/Downloads/router-box-events-test.json");
  const [command, args] = mocks.invoke.mock.calls[0];
  expect(command).toBe("save_event_export");
  expect(Object.keys(args)).toEqual(["content"]);
  expect(JSON.parse(args.content)).toEqual({ ...data, exportedAt: expect.any(String) });
});
it("does not report successful export when native writing fails", async () => {
  mocks.invoke.mockRejectedValue(new Error("no permission"));
  await expect(saveEventsExport(data)).rejects.toThrow("no permission");
});
