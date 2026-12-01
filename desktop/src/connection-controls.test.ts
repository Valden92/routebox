import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, type RulesResponse, type api } from "./api";
import {
  appDenies,
  ConnectionRuleControls,
  denyReview,
  domainDenies,
  type DenyCommand,
} from "./connection-controls";
const rules: RulesResponse = {
  domains: [
    { id: "wide", pattern: "*.example.test", path: "block", enabled: true },
    { id: "exact", pattern: "ads.example.test", path: "block", enabled: true },
    { id: "off", pattern: "ads.example.test", path: "block", enabled: false },
  ],
  apps: [
    { id: "old-route", processName: "Browser", path: "personal", enabled: true },
    { id: "app-deny", processName: "Browser", path: "block", enabled: true },
  ],
};
it("matches only enabled denies and respects exact/domain suffix boundaries", () => {
  expect(domainDenies(rules.domains, "ads.example.test").map((r) => r.id)).toEqual([
    "wide",
    "exact",
  ]);
  expect(domainDenies(rules.domains, "other.test")).toEqual([]);
  expect(domainDenies(rules.domains, "badexample.test")).toEqual([]);
  expect(domainDenies(rules.domains, "example.test").map((r) => r.id)).toEqual(["wide"]);
  expect(appDenies(rules.apps, "Browser").map((r) => r.id)).toEqual(["app-deny"]);
  expect(appDenies(rules.apps, "Other")).toEqual([]);
});
it("reviews the true scope and escapes targets instead of claiming active sessions closed", () => {
  const command: DenyCommand = {
    kind: "domain",
    target: "ads.example.test",
    operation: "disable",
    expected: { id: "wide", target: "*.example.test", path: "block", enabled: true },
  };
  expect(denyReview(command).html).toContain("всю эту группу сайтов");
  expect(denyReview(command).html).toContain("Другие запреты продолжат действовать");
  const review = denyReview({ kind: "app", target: "<img src=x>", operation: "block" });
  expect(review.html).toContain("включая другие PID");
  expect(review.html).not.toContain("<img");
  expect(review.html).toContain("Уже открытые соединения не закрываются");
});
function fixture() {
  const handlers = new Map<string, () => void>();
  let onClose = () => {};
  vi.stubGlobal("HTMLElement", class {});
  vi.stubGlobal("document", {
    activeElement: null,
    querySelector: (selector: string) => ({
      addEventListener: (_event: string, handler: () => void) => handlers.set(selector, handler),
      focus() {},
    }),
  });
  const request = vi.fn().mockImplementation(async (path: string) => {
    if (path === "/api/rules") return structuredClone(rules);
    return { status: "saved" };
  });
  const notify = vi.fn(),
    refresh = vi.fn(async () => {}),
    render = vi.fn();
  const controls = new ConnectionRuleControls(
    {
      open: (_title, _html, close) => {
        onClose = close ?? (() => {});
      },
      close: () => onClose(),
    },
    notify,
    refresh,
    render,
    request as typeof api,
  );
  return { controls, request, notify, refresh, handlers };
}
afterEach(() => vi.unstubAllGlobals());
describe("confirmed connection deny changes", () => {
  it("cancels without sending a mutation and retains rule controls", async () => {
    const f = fixture();
    await f.controls.refresh();
    const action = f.controls.execute({ kind: "app", target: "Browser", operation: "block" });
    f.handlers.get("#connection-deny-cancel")!();
    await action;
    expect(f.request.mock.calls.filter(([path]) => path === "/api/connection-rules")).toHaveLength(
      0,
    );
    expect(f.controls.appMarkup("Browser")).toContain("Сохранён запрет приложения");
  });
  it("sends exactly one selected rule snapshot and prevents double clicks", async () => {
    const f = fixture();
    await f.controls.refresh();
    const command: DenyCommand = {
      kind: "domain",
      target: "ads.example.test",
      operation: "disable",
      expected: { id: "wide", target: "*.example.test", path: "block", enabled: true },
    };
    const first = f.controls.execute(command);
    await f.controls.execute(command);
    f.handlers.get("#connection-deny-confirm")!();
    await first;
    const calls = f.request.mock.calls.filter(([path]) => path === "/api/connection-rules");
    expect(calls).toHaveLength(1);
    expect(JSON.parse((calls[0][1] as RequestInit).body as string)).toEqual({
      ...command,
      confirm: true,
    });
    expect(f.refresh).toHaveBeenCalledOnce();
  });
  it("reports stale confirmation and reloads current rules without retrying the mutation", async () => {
    const f = fixture();
    await f.controls.refresh();
    f.request.mockImplementation(async (path: string) => {
      if (path === "/api/rules") return rules;
      throw new ApiError(409, "connection_rule_changed", "Правило изменилось");
    });
    const action = f.controls.execute({ kind: "app", target: "Browser", operation: "block" });
    f.handlers.get("#connection-deny-confirm")!();
    await action;
    expect(f.notify).toHaveBeenCalledWith("Правило изменилось", true);
    expect(f.refresh).not.toHaveBeenCalled();
    expect(f.request.mock.calls.filter(([path]) => path === "/api/connection-rules")).toHaveLength(
      1,
    );
  });
  it("does not offer an active mutation if saved rules could not be loaded", async () => {
    const f = fixture();
    f.request.mockRejectedValue(new Error("offline"));
    await f.controls.refresh();
    expect(f.controls.domainMarkup("example.test")).toContain("disabled");
    await f.controls.execute({ kind: "app", target: "Browser", operation: "block" });
    expect(f.handlers.size).toBe(0);
  });
});
