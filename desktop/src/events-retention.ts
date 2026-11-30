import type { EventsResponse } from "./api";

export const maxEventLimit = 10000;
const invalidLimitMessage = "Укажите целое число записей от 1 до 10 000";

export function parseEventLimit(value: string): number | null {
  const text = value.trim();
  const limit = Number(text);
  return /^\d+$/.test(text) && Number.isInteger(limit) && limit >= 1 && limit <= maxEventLimit
    ? limit
    : null;
}

export interface EventRetentionRequest {
  limit: number;
  expectedLimit: number;
  confirmedRemove: number;
}

export async function changeEventRetention(
  input: string,
  snapshot: EventsResponse,
  actions: {
    confirm(count: number): Promise<boolean>;
    save(request: EventRetentionRequest): Promise<EventsResponse>;
  },
): Promise<EventsResponse | null> {
  const limit = parseEventLimit(input);
  if (limit === null) throw new RangeError(invalidLimitMessage);
  if (limit === snapshot.limit) return null;
  const remove = Math.max(0, snapshot.events.length - limit);
  if (remove > 0 && !(await actions.confirm(remove))) return null;
  return actions.save({ limit, expectedLimit: snapshot.limit, confirmedRemove: remove });
}

export function eventRetentionError(error: unknown): string {
  if (error instanceof RangeError) return invalidLimitMessage;
  if (error && typeof error === "object" && "code" in error) {
    if (error.code === "event_history_changed") {
      return "История или её лимит изменились. Проверьте количество записей и подтвердите заново.";
    }
    if (error.code === "invalid_event_limit") return invalidLimitMessage;
    if (error.code === "event_history_write_failed") {
      return "Не удалось сохранить настройку. Прежний лимит и история сохранены.";
    }
  }
  return "Не удалось подтвердить сохранение настройки. Обновите историю и проверьте сохранённый лимит.";
}

export interface EventRetentionModal {
  open(title: string, html: string, onClose?: () => void): void;
  close(): void;
}

export function confirmEventRetention(count: number, modal: EventRetentionModal): Promise<boolean> {
  return new Promise((resolve) => {
    let confirmed = false;
    const previousFocus = document.activeElement;
    modal.open(
      "Уменьшить историю событий?",
      `<p>Будут удалены самые старые записи: <strong>${count}</strong>.</p>
      <p class="muted">Восстановить их из приложения нельзя. При необходимости сначала экспортируйте историю.</p>
      <div class="rules-clear-actions">
        <button type="button" id="events-retention-cancel" class="secondary">Отмена</button>
        <button type="button" id="events-retention-confirm" class="secondary btn-danger">Удалить записи (${count})</button>
      </div>`,
      () => {
        resolve(confirmed);
        if (previousFocus instanceof HTMLElement && previousFocus.isConnected)
          previousFocus.focus();
      },
    );
    const cancel = document.querySelector<HTMLButtonElement>("#events-retention-cancel")!;
    cancel.addEventListener("click", modal.close);
    cancel.focus();
    document.querySelector("#events-retention-confirm")!.addEventListener("click", () => {
      confirmed = true;
      modal.close();
    });
  });
}
