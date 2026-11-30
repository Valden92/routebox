import {
  changeEventRetention,
  confirmEventRetention,
  eventRetentionError,
  parseEventLimit,
  type EventRetentionModal,
} from "./events-retention";
import { invoke, isTauri } from "@tauri-apps/api/core";
import { api, type EventsResponse } from "./api";
import { EventsController, eventsMarkup, filterEvents, type EventsState } from "./events";

export async function saveEventsExport(data: EventsResponse): Promise<string> {
  const content = JSON.stringify({ ...data, exportedAt: new Date().toISOString() }, null, 2);
  if (isTauri()) {
    const path = await invoke<string>("save_event_export", { content });
    return `Журнал сохранён: ${path}`;
  }
  const url = URL.createObjectURL(new Blob([content], { type: "application/json" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = "router-box-events.json";
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 60000);
  return "Файл журнала передан браузеру для скачивания";
}

export class EventsView {
  private readonly controller: EventsController;
  private state: EventsState = { data: null, pending: false, error: false };
  private exporting = false;
  private markup = "";
  private retentionPending = false;
  private retentionDirty = false;

  constructor(
    private readonly root: HTMLElement,
    private readonly notify: (message: string, error?: boolean) => void,
    private readonly modal: EventRetentionModal,
  ) {
    this.controller = new EventsController(
      () => api<EventsResponse>("/api/events"),
      (state) => {
        this.state = state;
        this.render();
      },
    );
    root.querySelector("#events-refresh")!.addEventListener("click", () => void this.refresh());
    root.querySelector("#events-export")!.addEventListener("click", () => void this.export());
    root.querySelector("#events-retention-form")!.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.saveRetention();
    });
    root.querySelector("#events-retention-limit")!.addEventListener("input", () => {
      this.retentionDirty = true;
      this.render();
    });
    for (const [selector, event] of [
      ["#events-search", "input"],
      ["#events-kind", "change"],
      ["#events-level", "change"],
    ]) {
      root.querySelector(selector)!.addEventListener(event, () => this.render());
    }
    // Includes programmatic tab changes, without changing existing navigation.
    new MutationObserver(() => {
      if (root.classList.contains("active")) void this.refresh();
    }).observe(root, { attributes: true, attributeFilter: ["class"] });
    window.setInterval(() => {
      if (!document.hidden && root.classList.contains("active")) void this.refresh();
    }, 5000);
  }

  refresh() {
    return this.controller.refresh();
  }

  private async export() {
    if (this.exporting) return;
    this.exporting = true;
    this.render();
    try {
      const data = await api<EventsResponse>("/api/events/export");
      this.notify(await saveEventsExport(data));
    } catch {
      this.notify(
        "Не удалось экспортировать журнал. Проверьте доступ к API и папке «Загрузки».",
        true,
      );
    } finally {
      this.exporting = false;
      this.render();
    }
  }

  private async saveRetention() {
    const snapshot = this.state.data;
    if (!snapshot || this.retentionPending) return;
    const input = this.root.querySelector<HTMLInputElement>("#events-retention-limit")!.value;
    this.retentionPending = true;
    this.render();
    try {
      const data = await changeEventRetention(input, snapshot, {
        confirm: (count) => confirmEventRetention(count, this.modal),
        save: (request) =>
          api<EventsResponse>("/api/events/retention", {
            method: "PUT",
            body: JSON.stringify(request),
          }),
      });
      if (data) {
        this.retentionDirty = false;
        this.controller.accept(data);
        this.notify(`Лимит истории сохранён: ${data.limit}`);
      }
    } catch (error) {
      this.notify(eventRetentionError(error), true);
      void this.controller.refresh();
    } finally {
      this.retentionPending = false;
      this.render();
    }
  }

  private render() {
    const button = this.root.querySelector<HTMLButtonElement>("#events-refresh")!;
    button.disabled = this.state.pending;
    button.textContent = this.state.pending ? "Обновляем…" : "Обновить";
    const exportButton = this.root.querySelector<HTMLButtonElement>("#events-export")!;
    exportButton.disabled = this.exporting;
    exportButton.textContent = this.exporting ? "Экспортируем…" : "Экспорт всей истории";
    const error = this.root.querySelector<HTMLElement>("#events-error")!;
    error.hidden = !this.state.error && !this.state.data?.persistenceWarning;
    error.textContent = this.state.error
      ? "Не удалось обновить журнал. Показана последняя полученная история, если она доступна."
      : "Часть истории не удалось прочитать или сохранить. Доступные события показаны ниже; после закрытия приложения новые события могут потеряться.";
    const data = this.state.data;
    const limitInput = this.root.querySelector<HTMLInputElement>("#events-retention-limit")!;
    if (data && !this.retentionDirty) limitInput.value = String(data.limit);
    limitInput.disabled = !data || this.retentionPending;
    const save = this.root.querySelector<HTMLButtonElement>("#events-retention-save")!;
    save.disabled =
      !data || this.retentionPending || parseEventLimit(limitInput.value) === data.limit;
    save.textContent = this.retentionPending ? "Сохраняем…" : "Сохранить";
    this.root.querySelector("#events-retention-status")!.textContent = data
      ? `Сохранённый лимит: ${data.limit}. Удалённые ранее записи не восстанавливаются при увеличении лимита.`
      : "Загрузите историю, чтобы изменить лимит.";
    const events = filterEvents(data?.events ?? [], {
      query: this.root.querySelector<HTMLInputElement>("#events-search")!.value,
      kind: this.root.querySelector<HTMLSelectElement>("#events-kind")!.value,
      level: this.root.querySelector<HTMLSelectElement>("#events-level")!.value,
    });
    this.root.querySelector("#events-count")!.textContent = data
      ? `Показано ${events.length} из ${data.events.length} · сначала новые · храним последние ${data.limit}`
      : this.state.pending
        ? "Загружаем историю…"
        : "История ещё не загружена";
    const empty = this.root.querySelector<HTMLElement>("#events-empty")!;
    empty.hidden = !data || events.length > 0;
    empty.textContent = data?.events.length
      ? "По выбранным фильтрам событий нет."
      : "Событий пока нет. Они появятся при работе приложения.";
    const list = this.root.querySelector<HTMLElement>("#events-list")!;
    const markup = eventsMarkup(events);
    if (markup !== this.markup) {
      const scroll = this.root.closest<HTMLElement>(".app-content");
      const top = scroll?.getBoundingClientRect().top ?? 0;
      const anchor = Array.from(list.children).find(
        (row) => row.getBoundingClientRect().bottom > top,
      ) as HTMLElement | undefined;
      const anchorID = anchor?.dataset.eventId;
      const offset = anchor?.getBoundingClientRect().top ?? 0;
      const reading = (scroll?.scrollTop ?? 0) > 0;
      list.innerHTML = markup;
      this.markup = markup;
      if (reading && anchorID && scroll) {
        const next = Array.from(list.children).find(
          (row) => (row as HTMLElement).dataset.eventId === anchorID,
        );
        if (next) scroll.scrollTop += next.getBoundingClientRect().top - offset;
      }
    }
  }
}
