import { ApiError } from "./api";
import { escapeHtml } from "./ui-labels";

export const transferUIKeys = [
  "vpn-router-autoselect-sites",
  "vpn-router-node-sort",
  "routebox.rules.disclosure.v1",
] as const;
const appliedKey = "routebox.data.import-applied";
export const maxBackupBytes = 12 * 1024 * 1024;
export interface DataState {
  importId: string;
  backupId: string;
  uiPreferences: Record<string, string>;
}
export interface DataFile {
  file: string;
  fileName: string;
}
interface ChangeSet {
  added: number;
  changed: number;
  removed: number;
  unchanged: number;
  items: { label: string; kind: string }[];
}
export interface DataPreview {
  token: string;
  createdAt: string;
  requiresReconnect: boolean;
  currentEventHistoryLimit: number;
  changes: {
    geoipDisabled?: number;
    domains: ChangeSet;
    apps: ChangeSet;
    subscriptions: ChangeSet;
    preferences: string[];
    nodes: number;
    eventHistoryLimit: number;
  };
}
export type TransferStorage = Pick<Storage, "getItem" | "setItem" | "removeItem">;

export function readTransferUI(storage: TransferStorage): Record<string, string> {
  const result: Record<string, string> = {};
  for (const key of transferUIKeys) {
    const value = storage.getItem(key);
    if (value !== null) result[key] = value;
  }
  return result;
}

// The marker is written last. A storage failure leaves the persisted capsule
// available for another attempt, without overwriting later user choices on reload.
export function acceptImportedUI(state: DataState, storage: TransferStorage): boolean {
  if (!state.importId || storage.getItem(appliedKey) === state.importId) return false;
  const previous = readTransferUI(storage);
  try {
    for (const key of transferUIKeys) {
      const value = state.uiPreferences[key];
      if (typeof value === "string") storage.setItem(key, value);
      else storage.removeItem(key);
    }
    storage.setItem(appliedKey, state.importId);
  } catch (error) {
    for (const key of transferUIKeys) {
      try {
        if (previous[key] === undefined) storage.removeItem(key);
        else storage.setItem(key, previous[key]);
      } catch {
        /* The UI shows a retry action when browser storage is unavailable. */
      }
    }
    throw error;
  }
  return true;
}

export function validExportPassword(password: string, repeat: string): boolean {
  return (
    Array.from(password).length >= 8 &&
    new TextEncoder().encode(password).length <= 1024 &&
    password === repeat
  );
}

export class ImportOutcomeUnknown extends Error {}
export async function applyAndReconcile(
  token: string,
  apply: () => Promise<DataState>,
  state: () => Promise<DataState>,
): Promise<DataState> {
  try {
    return await apply();
  } catch (error) {
    if (error instanceof ApiError) throw error;
    try {
      const result = await state();
      if (result.importId === token) return result;
      throw new ApiError(
        409,
        "data_import_not_completed",
        "Импорт не завершился. Проверьте диагностику и постройте предпросмотр заново.",
      );
    } catch (stateError) {
      if (stateError instanceof ApiError && stateError.code === "data_import_not_completed")
        throw stateError;
    }
    throw new ImportOutcomeUnknown(
      "Не удалось определить результат импорта. Восстановите связь и нажмите «Проверить статус импорта».",
    );
  }
}

export function previewMarkup(preview: DataPreview): string {
  const titles = {
    domains: "Правила сайтов",
    apps: "Правила приложений",
    subscriptions: "Подписки и профили",
  } as const;
  const kinds: Record<string, string> = {
    added: "Добавится",
    changed: "Изменится",
    removed: "Удалится",
  };
  return `<p class="muted">Копия от ${escapeHtml(new Date(preview.createdAt).toLocaleString("ru-RU"))} · серверов: ${preview.changes.nodes}</p>
    <div class="transfer-changes">${Object.entries(titles)
      .map(([key, title]) => {
        const change = preview.changes[key as keyof typeof titles];
        return `<details class="transfer-change"><summary>${title}<span class="muted">+${change.added} · изменится ${change.changed} · удалится ${change.removed} · без изменений ${change.unchanged}</span></summary><ul>${change.items.map((item) => `<li><span class="muted">${kinds[item.kind] ?? "Изменится"}:</span> ${escapeHtml(item.label)}</li>`).join("") || '<li class="muted">Изменений нет</li>'}</ul></details>`;
      })
      .join("")}</div>
    <p>Настройки: ${preview.changes.preferences.map(escapeHtml).join(", ") || "без изменений"}.</p>
    ${preview.changes.geoipDisabled ? `<p class="transfer-warning">Географическая политика отключит автоматические правила: ${preview.changes.geoipDisabled}. Географию потребуется проверить заново; ручные правила сохранятся.</p>` : ""}
    <p class="transfer-warning">${preview.requiresReconnect ? "Изменения применятся сразу. VPN может переподключиться." : "Данные сохранятся сразу. Выключенный VPN останется выключенным."}</p>
    <p class="muted">Лимит истории событий: ${preview.currentEventHistoryLimit} → ${preview.changes.eventHistoryLimit}. Старые записи сверх нового лимита удалятся. Сама история событий в копию не входит.</p>`;
}
