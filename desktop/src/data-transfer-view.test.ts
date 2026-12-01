import { afterEach, expect, it, vi } from "vitest";
import { DataTransferView } from "./data-transfer-view";
import type { DataState } from "./data-transfer";
const { request } = vi.hoisted(() => ({ request: vi.fn() }));
vi.mock("./api", async () => ({
  ...(await vi.importActual<typeof import("./api")>("./api")),
  api: request,
}));

// A minimal DOM adapter exercises actual view events without a browser/runtime API.
class Control {
  hidden = false;
  disabled = false;
  value = "";
  textContent = "";
  innerHTML = "";
  files: { size: number; name: string; text: () => Promise<string> }[] = [];
  attributes = new Map<string, string>();
  listeners = new Map<string, ((event: { preventDefault(): void }) => void)[]>();
  classList = { contains: () => false, toggle: vi.fn() };
  reset = vi.fn();
  focus() {}
  scrollIntoView() {}
  setAttribute(name: string, value: string) {
    this.attributes.set(name, value);
  }
  addEventListener(name: string, handler: (event: { preventDefault(): void }) => void) {
    this.listeners.set(name, [...(this.listeners.get(name) ?? []), handler]);
  }
  fire(name: string) {
    for (const handler of this.listeners.get(name) ?? []) handler({ preventDefault() {} });
  }
  querySelectorAll() {
    return [];
  }
}
function fixture() {
  const controls = new Map<string, Control>();
  const q = (selector: string) => {
    if (!controls.has(selector)) controls.set(selector, new Control());
    return controls.get(selector)!;
  };
  const root = new Control();
  const target = Object.assign(root, {
    querySelector: q,
    querySelectorAll: () => [...controls.values()],
  });
  const storage = new Map<string, string>();
  vi.stubGlobal(
    "MutationObserver",
    class {
      observe() {}
    },
  );
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
  });
  vi.stubGlobal("document", { querySelector: q });
  const f = {
    q,
    root,
    storage,
    offline: false,
    lostImport: false,
    state: { importId: "", backupId: "", uiPreferences: {} } as DataState,
    refresh: vi.fn(async () => {}),
  };
  request.mockReset();
  request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/api/data/state") {
      if (f.offline) throw new TypeError("offline");
      return f.state;
    }
    if (path === "/api/data/backups") return [];
    if (path === "/api/data/preview")
      return {
        token: "preview-token",
        createdAt: "2026-12-01T00:00:00Z",
        requiresReconnect: false,
        currentEventHistoryLimit: 500,
        changes: {
          domains: { added: 0, changed: 0, removed: 0, unchanged: 0, items: [] },
          apps: { added: 0, changed: 0, removed: 0, unchanged: 0, items: [] },
          subscriptions: { added: 0, changed: 0, removed: 0, unchanged: 0, items: [] },
          preferences: [],
          nodes: 0,
          eventHistoryLimit: 500,
        },
      };
    if (path === "/api/data/import" && init?.method === "POST") {
      if (f.lostImport) {
        f.offline = true;
        throw new TypeError("response lost");
      }
      f.state = { importId: "preview-token", backupId: "backup", uiPreferences: {} };
      return f.state;
    }
    throw new Error("unexpected API call");
  });
  let onClose = () => {};
  new DataTransferView(
    target as unknown as HTMLElement,
    {
      open: (_title, _html, close) => {
        onClose = close ?? (() => {});
      },
      close: () => onClose(),
    },
    f.refresh,
  );
  return f;
}
afterEach(() => vi.unstubAllGlobals());
async function settled(f: ReturnType<typeof fixture>) {
  await vi.waitFor(() => expect(f.root.attributes.get("aria-busy")).toBe("false"));
}
async function importFile(f: ReturnType<typeof fixture>) {
  await settled(f);
  f.q("#data-file").files = [{ size: 12, name: "backup.routebox", text: async () => "fixture" }];
  f.q("#data-import-password").value = "fixture-passphrase";
  f.q("#data-import-form").fire("submit");
  await settled(f);
  f.q("#data-apply").fire("click");
  f.q("#data-confirm-yes").fire("click");
  await settled(f);
}
it("does not offer an unexplained recovery action before an import", async () => {
  const f = fixture();
  await settled(f);
  expect(f.q("#data-recovery").hidden).toBe(true);
  expect(request.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
});
it("offers recovery after an API read fails and gives feedback on retry", async () => {
  const f = fixture();
  f.offline = true;
  // Initial read already returned; a manual retry simulates a later failed refresh.
  await settled(f);
  f.q("#data-state-retry").fire("click");
  await settled(f);
  expect(f.q("#data-recovery").hidden).toBe(false);
  f.offline = false;
  f.q("#data-state-retry").fire("click");
  await settled(f);
  expect(f.q("#data-recovery").hidden).toBe(true);
  expect(f.q("#data-status").textContent).toContain("Импорт ещё не выполнялся");
});
it("hides recovery after a confirmed import", async () => {
  const f = fixture();
  await importFile(f);
  expect(f.q("#data-status").textContent).toContain("Данные применены");
  expect(f.q("#data-recovery").hidden).toBe(true);
});
it("reconciles an ambiguous result without sending another import", async () => {
  const f = fixture();
  f.lostImport = true;
  await importFile(f);
  expect(f.q("#data-recovery").hidden).toBe(false);
  expect(f.q("#data-recovery-help").textContent).toContain("без повторного применения");
  expect(f.q("#data-apply").disabled).toBe(true);
  f.offline = false;
  f.state = { importId: "preview-token", backupId: "backup", uiPreferences: {} };
  f.q("#data-state-retry").fire("click");
  await settled(f);
  expect(request.mock.calls.filter(([path]) => path === "/api/data/import")).toHaveLength(1);
  expect(f.q("#data-recovery").hidden).toBe(true);
  expect(f.q("#data-preview").hidden).toBe(true);
  expect(f.q("#data-status").textContent).toContain("Данные применены");
});
