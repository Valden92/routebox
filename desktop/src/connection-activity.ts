import type { NetworkApp, NetworkSocket } from "./api";
import { connectionKind } from "./connection-details";

export interface SocketActivity {
  state: "exchange" | "idle" | "unavailable";
  reason?: string;
  upload: number;
  download: number;
  seconds: number;
}
export interface ActivityReport {
  sockets: Map<string, SocketActivity>;
  measured: number;
  total: number;
  missingAtEnd: number;
  requestedSeconds: number;
}

export interface ActivityPhase {
  seconds: number;
  phase: "starting" | "waiting" | "finishing";
}

export function activityStatus(state: {
  measurement: ActivityPhase | null;
  activity: ActivityReport | null;
  notice: string;
}): string {
  if (state.measurement)
    return {
      starting: "Получаем начальные счётчики…",
      waiting: `Наблюдаем ${state.measurement.seconds} с…`,
      finishing: "Получаем итоговые счётчики…",
    }[state.measurement.phase];
  if (state.notice) return state.notice;
  const report = state.activity;
  return report
    ? `Замер завершён · измерено ${report.measured} из ${report.total} записей итогового снимка · исчезли или сменили сессию: ${report.missingAtEnd}`
    : "";
}

export function activityKey(app: NetworkApp, socket: NetworkSocket): string {
  return JSON.stringify([
    app.pid,
    app.processName,
    app.execPath ?? "",
    socket.protocol,
    socket.localAddress,
    socket.remoteAddress,
  ]);
}

function validCounters(traffic: NetworkSocket["traffic"]): boolean {
  return Boolean(
    traffic &&
    traffic.id &&
    [traffic.upload, traffic.download, traffic.sampledAt].every(
      (value) => Number.isSafeInteger(value) && value >= 0,
    ) &&
    traffic.sampledAt > 0,
  );
}

export function measureActivity(
  first: NetworkApp[],
  last: NetworkApp[],
  requestedSeconds: number,
): ActivityReport {
  const initial = new Map<string, NetworkSocket>();
  const duplicate = new Set<string>();
  for (const app of first)
    for (const socket of app.sockets ?? []) {
      if (connectionKind(socket) !== "connections") continue;
      const key = activityKey(app, socket);
      if (initial.has(key)) duplicate.add(key);
      initial.set(key, socket);
    }
  const finalCounts = new Map<string, number>();
  for (const app of last)
    for (const socket of app.sockets ?? []) {
      if (connectionKind(socket) === "connections") {
        const key = activityKey(app, socket);
        finalCounts.set(key, (finalCounts.get(key) ?? 0) + 1);
      }
    }
  const sockets = new Map<string, SocketActivity>();
  const retained = new Set<string>();
  let measured = 0;
  for (const app of last)
    for (const socket of app.sockets ?? []) {
      if (connectionKind(socket) !== "connections") continue;
      const key = activityKey(app, socket);
      if (sockets.has(key)) continue;
      const before = initial.get(key);
      const start = before?.traffic,
        end = socket.traffic;
      let reason = "";
      if (finalCounts.get(key)! > 1) reason = "Неоднозначный итоговый снимок";
      else if (!validCounters(end)) reason = "Нет счётчиков для этого соединения";
      else if (!before) reason = "Соединение не наблюдалось в начале замера";
      else if (duplicate.has(key) || !validCounters(start))
        reason = "Нет однозначного начального снимка счётчиков";
      else if (start!.id !== end!.id) reason = "Сессия изменилась между снимками";
      else if (end!.sampledAt <= start!.sampledAt) reason = "Некорректный период измерения";
      else if (end!.upload < start!.upload || end!.download < start!.download)
        reason = "Счётчики сброшены между снимками";
      if (before && start?.id === end?.id) retained.add(key);
      if (reason) {
        sockets.set(key, { state: "unavailable", reason, upload: 0, download: 0, seconds: 0 });
        continue;
      }
      const upload = end!.upload - start!.upload,
        download = end!.download - start!.download;
      sockets.set(key, {
        state: upload || download ? "exchange" : "idle",
        upload,
        download,
        seconds: (end!.sampledAt - start!.sampledAt) / 1000,
      });
      measured++;
    }
  return {
    sockets,
    measured,
    total: sockets.size,
    missingAtEnd: [...initial.keys()].filter((key) => !retained.has(key)).length,
    requestedSeconds,
  };
}

export function formatTraffic(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes > 0 && bytes < 1) return "<1 Б";
  const units = ["Б", "КиБ", "МиБ", "ГиБ", "ТиБ"];
  let unit = 0;
  while (bytes >= 1024 && unit < units.length - 1) {
    bytes /= 1024;
    unit++;
  }
  return `${bytes.toLocaleString("ru-RU", { maximumFractionDigits: unit ? 1 : 0 })} ${units[unit]}`;
}

export function activitySummary(app: NetworkApp, report: ActivityReport): string {
  const connections = (app.sockets ?? []).filter(
    (socket) => connectionKind(socket) === "connections",
  );
  const measured = connections
    .map((socket) => report.sockets.get(activityKey(app, socket)))
    .filter((value): value is SocketActivity => Boolean(value && value.state !== "unavailable"));
  if (!measured.length) return "Активность: нет данных для показанных соединений";
  const down = measured.reduce((sum, value) => sum + value.download / value.seconds, 0);
  const up = measured.reduce((sum, value) => sum + value.upload / value.seconds, 0);
  const download = measured.reduce((sum, value) => sum + value.download, 0);
  const upload = measured.reduce((sum, value) => sum + value.upload, 0);
  return `Измерено ${measured.length} из ${connections.length} показанных соединений · за окно ↓ ${formatTraffic(download)}, ↑ ${formatTraffic(upload)} · в среднем ↓ ${formatTraffic(down)}/с, ↑ ${formatTraffic(up)}/с`;
}

export function socketActivityText(value: SocketActivity | undefined): string {
  if (!value || value.state === "unavailable")
    return `Активность: нет данных${value?.reason ? ` · ${value.reason}` : ""}`;
  const seconds = value.seconds.toLocaleString("ru-RU", { maximumFractionDigits: 1 });
  return `${value.state === "exchange" ? "Идёт обмен" : "Простой в окне"} · за ${seconds} с: ↓ ${formatTraffic(value.download)}, ↑ ${formatTraffic(value.upload)} · в среднем ↓ ${formatTraffic(value.download / value.seconds)}/с, ↑ ${formatTraffic(value.upload / value.seconds)}/с`;
}
