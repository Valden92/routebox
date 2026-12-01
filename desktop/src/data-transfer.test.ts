import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import {
  acceptImportedUI,
  applyAndReconcile,
  ImportOutcomeUnknown,
  previewMarkup,
  readTransferUI,
  validExportPassword,
  type DataState,
  type DataPreview,
  type TransferStorage,
} from "./data-transfer";
function storage(): TransferStorage {
  const map = new Map<string, string>();
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => {
      map.set(key, value);
    },
    removeItem: (key) => {
      map.delete(key);
    },
  };
}
const state: DataState = {
  importId: "new-import",
  backupId: "backup",
  uiPreferences: { "vpn-router-autoselect-sites": "https://example.invalid" },
};
describe("portable UI preferences", () => {
  it("exports only allowlisted keys and removes missing imported values", () => {
    const store = storage();
    store.setItem("secret-token", "never export");
    store.setItem("vpn-router-node-sort", "old");
    expect(readTransferUI(store)).toEqual({ "vpn-router-node-sort": "old" });
    expect(
      acceptImportedUI(
        { ...state, uiPreferences: { ...state.uiPreferences, "secret-token": "untrusted" } },
        store,
      ),
    ).toBe(true);
    expect(store.getItem("secret-token")).toBe("never export");
    expect(store.getItem("vpn-router-node-sort")).toBeNull();
    store.setItem("vpn-router-autoselect-sites", "user changed it later");
    expect(acceptImportedUI(state, store)).toBe(false);
    expect(store.getItem("vpn-router-autoselect-sites")).toBe("user changed it later");
  });
  it("restores old preferences and allows retry after quota failure", () => {
    const store = storage();
    store.setItem("vpn-router-autoselect-sites", "before");
    store.setItem("vpn-router-node-sort", "sort");
    const set = store.setItem;
    let fail = true;
    store.setItem = (key, value) => {
      if (fail && key === "routebox.data.import-applied") {
        fail = false;
        throw new Error("quota");
      }
      set(key, value);
    };
    expect(() => acceptImportedUI(state, store)).toThrow();
    expect(store.getItem("vpn-router-autoselect-sites")).toBe("before");
    expect(store.getItem("vpn-router-node-sort")).toBe("sort");
    expect(acceptImportedUI(state, store)).toBe(true);
  });
  it("does not erase preferences on an empty import marker", () => {
    const store = storage();
    store.setItem("vpn-router-node-sort", "current");
    expect(acceptImportedUI({ ...state, importId: "" }, store)).toBe(false);
    expect(store.getItem("vpn-router-node-sort")).toBe("current");
  });
});
describe("import outcome reconciliation", () => {
  it("accepts a persisted completion after the response is lost", async () => {
    let calls = 0;
    expect(
      await applyAndReconcile(
        state.importId,
        async () => {
          calls++;
          throw new TypeError("connection lost");
        },
        async () => state,
      ),
    ).toEqual(state);
    expect(calls).toBe(1);
  });
  it("never retries blindly or claims rollback when the server is unavailable", async () => {
    await expect(
      applyAndReconcile(
        state.importId,
        async () => {
          throw Error();
        },
        async () => {
          throw Error();
        },
      ),
    ).rejects.toBeInstanceOf(ImportOutcomeUnknown);
  });
  it("reports a completed rejection if the serialized server state has another token", async () => {
    await expect(
      applyAndReconcile(
        "other",
        async () => {
          throw Error();
        },
        async () => state,
      ),
    ).rejects.toMatchObject({ code: "data_import_not_completed" });
  });
  it("preserves an explicit backend failure without a second request", async () => {
    const failure = new ApiError(500, "data_restore_failed", "restore failed");
    let reads = 0;
    await expect(
      applyAndReconcile(
        "id",
        async () => {
          throw failure;
        },
        async () => {
          reads++;
          return state;
        },
      ),
    ).rejects.toBe(failure);
    expect(reads).toBe(0);
  });
});
it("validates password confirmation including Unicode and byte bounds", () => {
  expect(validExportPassword("пароль12", "пароль12")).toBe(true);
  expect(validExportPassword("short", "short")).toBe(false);
  expect(validExportPassword("12345678", "87654321")).toBe(false);
  expect(validExportPassword("😀".repeat(300), "😀".repeat(300))).toBe(false);
});
it("escapes imported labels and shows deletion, history and reconnect consequences", () => {
  const changes = {
    added: 1,
    changed: 0,
    removed: 2,
    unchanged: 3,
    items: [{ label: "<img src=x onerror=alert(1)>", kind: "added" }],
  };
  const preview: DataPreview = {
    token: "id",
    createdAt: "2026-11-30T00:00:00Z",
    requiresReconnect: true,
    currentEventHistoryLimit: 1000,
    changes: {
      domains: changes,
      apps: changes,
      subscriptions: changes,
      preferences: ["<script>"],
      nodes: 12,
      eventHistoryLimit: 500,
      geoipDisabled: 2,
    },
  };
  const html = previewMarkup(preview);
  expect(html).not.toContain("<img");
  expect(html).not.toContain("<script>");
  expect(html).toContain("удалится 2");
  expect(html).toContain("1000 → 500");
  expect(html).toContain("VPN может переподключиться");
  expect(html).toContain("отключит автоматические правила: 2");
  expect(previewMarkup({ ...preview, requiresReconnect: false })).toContain(
    "Выключенный VPN останется выключенным",
  );
});
