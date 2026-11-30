import type { NetworkApp } from "./api";
import { ConnectionObservations, type Initiation } from "./connection-observation";
import { measureActivity, type ActivityReport, type ActivityPhase } from "./connection-activity";
import {
  connectionKind,
  connectionMeaning,
  serviceHint,
  type ConnectionKind,
} from "./connection-details";

const states: Record<string, string> = {
  ESTAB: "Установлено",
  LISTEN: "Ожидание подключений",
  UNCONN: "Без соединения",
  "SYN-SENT": "Подключение",
  "SYN-RECV": "Получен запрос",
  "FIN-WAIT-1": "Завершение",
  "FIN-WAIT-2": "Ожидание завершения",
  "TIME-WAIT": "Ожидание освобождения",
  "CLOSE-WAIT": "Ожидание закрытия",
  "LAST-ACK": "Ожидание подтверждения",
  CLOSING: "Закрытие",
  CLOSED: "Закрыто",
};

export function socketState(state: string): string {
  return states[state] ? `${states[state]} · ${state}` : state;
}

export function networkAppName(app: NetworkApp): string {
  return app.processName || (app.pid > 0 ? `Процесс #${app.pid}` : "Процесс не определён");
}

export interface ConnectionFilters {
  query: string;
  protocol: "all" | "tcp" | "udp";
  kind?: "all" | Exclude<ConnectionKind, "unknown">;
}

export function filterNetworkApps(apps: NetworkApp[], filters: ConnectionFilters): NetworkApp[] {
  const query = filters.query.trim().toLowerCase();
  return apps.flatMap((app) => {
    const processMatches = [networkAppName(app), app.execPath ?? "", String(app.pid)].some(
      (value) => value.toLowerCase().includes(query),
    );
    if (!app.sockets)
      return filters.protocol === "all" &&
        (!filters.kind || filters.kind === "all") &&
        processMatches
        ? [app]
        : [];
    const sockets = app.sockets.filter(
      (socket) =>
        (filters.protocol === "all" || socket.protocol === filters.protocol) &&
        (!filters.kind || filters.kind === "all" || connectionKind(socket) === filters.kind) &&
        (processMatches ||
          [
            socket.localAddress,
            socket.remoteAddress,
            socket.protocol,
            socketState(socket.state),
            socket.domain ?? "",
            connectionMeaning(socket).title,
            serviceHint(socket),
          ].some((value) => value.toLowerCase().includes(query))),
    );
    return sockets.length ? [{ ...app, sockets }] : [];
  });
}

export interface ConnectionsState {
  apps: NetworkApp[] | null;
  pending: boolean;
  receivedAt: Date | null;
  error: string;
  activity: ActivityReport | null;
  measurement: ActivityPhase | null;
  notice: string;
  origins: Map<string, Initiation>;
}

/** A failed scan preserves the last snapshot and its original timestamp. */
export class ConnectionsController {
  private state: ConnectionsState = {
    apps: null,
    pending: false,
    receivedAt: null,
    error: "",
    activity: null,
    measurement: null,
    notice: "",
    origins: new Map(),
  };
  private readonly observations = new ConnectionObservations();
  private generation = 0;
  private abort: AbortController | null = null;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private finishWait: (() => void) | null = null;
  private previous: ConnectionsState | null = null;

  constructor(
    private readonly scan: (signal?: AbortSignal) => Promise<NetworkApp[] | null>,
    private readonly changed: (state: ConnectionsState) => void,
  ) {}

  async refresh(): Promise<void> {
    if (this.state.pending) return;
    this.state = { ...this.state, pending: true, error: "" };
    this.changed(this.state);
    try {
      const apps = await this.scan();
      const values = apps ?? [];
      this.state = {
        ...this.state,
        origins: this.observations.capture(values),
        apps: values,
        receivedAt: new Date(),
        activity: null,
        notice: "",
      };
    } catch (error) {
      this.state = {
        ...this.state,
        error: error instanceof Error ? error.message : "Не удалось получить сетевой снимок",
      };
    } finally {
      this.state = { ...this.state, pending: false };
      this.changed(this.state);
    }
  }

  async measure(seconds: number): Promise<void> {
    if (this.state.pending || ![5, 10, 30].includes(seconds)) return;
    const generation = ++this.generation;
    const previous = this.state;
    this.previous = previous;
    const abort = new AbortController();
    this.abort = abort;
    this.state = {
      ...previous,
      activity: null,
      pending: true,
      measurement: { seconds, phase: "starting" },
      error: "",
      notice: "",
    };
    this.changed(this.state);
    try {
      const first = (await this.scan(abort.signal)) ?? [];
      if (generation !== this.generation) return;
      this.observations.capture(first);
      this.state = { ...this.state, measurement: { seconds, phase: "waiting" } };
      this.changed(this.state);
      await new Promise<void>((resolve) => {
        this.finishWait = resolve;
        this.timer = setTimeout(resolve, seconds * 1000);
      });
      if (generation !== this.generation) return;
      this.state = { ...this.state, measurement: { seconds, phase: "finishing" } };
      this.changed(this.state);
      const last = (await this.scan(abort.signal)) ?? [];
      if (generation !== this.generation) return;
      this.state = {
        ...this.state,
        apps: last,
        origins: this.observations.capture(last),
        activity: measureActivity(first, last, seconds),
        receivedAt: new Date(),
      };
    } catch (error) {
      if (generation !== this.generation) return;
      this.state = {
        ...previous,
        pending: true,
        measurement: this.state.measurement,
        notice: "Не удалось завершить замер",
        error: error instanceof Error ? error.message : "Не удалось измерить активность",
      };
    } finally {
      if (generation === this.generation) {
        this.clearWait();
        this.abort = null;
        this.previous = null;
        this.state = { ...this.state, pending: false, measurement: null };
        this.changed(this.state);
      }
    }
  }

  cancelMeasurement(): void {
    if (!this.state.measurement) return;
    this.generation++;
    this.abort?.abort();
    this.abort = null;
    this.clearWait();
    this.state = {
      ...this.previous!,
      pending: false,
      measurement: null,
      notice: this.previous!.activity
        ? "Измерение отменено · показан предыдущий результат"
        : "Измерение отменено",
    };
    this.previous = null;
    this.changed(this.state);
  }

  private clearWait(): void {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.finishWait?.();
    this.finishWait = null;
  }
}
