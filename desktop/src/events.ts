import type { EventsResponse, EventKind, JournalEvent } from "./api";
import { escapeHtml } from "./ui-labels";

export const eventKinds: Record<EventKind, string> = {
  application: "Приложение",
  configuration: "Конфигурация",
  personal: "Личный VPN",
  server: "Подписки и серверы",
  system: "Системный VPN",
  rules: "Правила",
};

export interface EventFilters {
  query: string;
  kind: string;
  level: string;
}

export function filterEvents(events: JournalEvent[], filters: EventFilters): JournalEvent[] {
  const query = filters.query.trim().toLocaleLowerCase("ru");
  return events.filter(
    (event) =>
      (filters.kind === "all" || event.kind === filters.kind) &&
      (filters.level === "all" || event.level === filters.level) &&
      (!query ||
        `${event.title} ${event.detail} ${eventKinds[event.kind]}`
          .toLocaleLowerCase("ru")
          .includes(query)),
  );
}

export function eventTime(value: string): string {
  const date = new Date(value);
  return Number.isFinite(date.getTime())
    ? date.toLocaleString("ru-RU", {
        day: "2-digit",
        month: "2-digit",
        year: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
      })
    : "Время неизвестно";
}

export function eventsMarkup(events: JournalEvent[]): string {
  return events
    .map(
      (
        event,
      ) => `<li class="event-row${event.level === "error" ? " event-error" : ""}" data-event-id="${escapeHtml(event.id)}">
    <div class="event-meta"><time datetime="${escapeHtml(event.at)}">${escapeHtml(eventTime(event.at))}</time><span>${escapeHtml(eventKinds[event.kind] ?? "Событие")}</span></div>
    <div class="event-content"><div class="event-title"><strong>${escapeHtml(event.title)}</strong>${event.level === "error" ? '<span class="badge badge-err">Ошибка</span>' : ""}</div><p>${escapeHtml(event.detail)}</p></div>
  </li>`,
    )
    .join("");
}

export interface EventsState {
  data: EventsResponse | null;
  pending: boolean;
  error: boolean;
}

export class EventsController {
  private generation = 0;
  private state: EventsState = { data: null, pending: false, error: false };
  constructor(
    private readonly load: () => Promise<EventsResponse>,
    private readonly changed: (state: EventsState) => void,
  ) {}

  async refresh(): Promise<void> {
    if (this.state.pending) return;
    const generation = ++this.generation;
    this.state = { ...this.state, pending: true };
    this.changed(this.state);
    try {
      const data = await this.load();
      if (generation !== this.generation) return;
      this.state = { data, pending: false, error: false };
    } catch {
      if (generation !== this.generation) return;
      // Keep the last successful snapshot; raw API diagnostics may contain secrets.
      this.state = { ...this.state, pending: false, error: true };
    }
    this.changed(this.state);
  }

  accept(data: EventsResponse): void {
    // A poll started before a retention change must not restore its old limit.
    this.generation++;
    this.state = { data, pending: false, error: false };
    this.changed(this.state);
  }
}
