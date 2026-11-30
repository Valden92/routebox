import type { NetworkApp, NetworkSocket } from "./api";
import { connectionKind } from "./connection-details";

export interface Initiation {
  local: boolean;
  label: string;
  reason: string;
}

function cookie(socket: NetworkSocket): string {
  const value = socket.socketId ?? "";
  if (!/^[0-9a-fA-F]{1,16}$/.test(value)) return "";
  const normalized = value.toLowerCase().replace(/^0+/, "");
  return normalized && normalized !== "ffffffffffffffff" ? normalized : "";
}

export function observationKey(socket: NetworkSocket): string {
  const id = cookie(socket);
  return JSON.stringify([
    socket.protocol,
    socket.localAddress,
    socket.remoteAddress,
    id ? ["socket", id] : ["snapshot", socket.state],
  ]);
}

export function initiationInfo(socket: NetworkSocket, remembered = false): Initiation {
  if (connectionKind(socket) === "ports")
    return {
      local: false,
      label: "не применимо к открытому порту",
      reason: "Порт ожидает обращения; конкретного установленного соединения у этой записи нет.",
    };
  if (socket.protocol !== "tcp")
    return {
      local: false,
      label: "не определён",
      reason:
        "Снимок UDP не показывает, какая сторона первой начала обмен. Выбранный адресат этого не доказывает.",
    };
  if (socket.state === "SYN-SENT" || remembered)
    return {
      local: true,
      label: "этот компьютер",
      reason:
        socket.state === "SYN-SENT"
          ? "Наблюдается исходящий запрос TCP (SYN-SENT). Это подтверждает начало с локальной стороны, но не исключает одновременную попытку удалённого узла."
          : "В одном из снимков текущего окна приложения наблюдался исходящий запрос TCP (SYN-SENT) для этого же идентификатора сокета и пары адресов. Направление текущих байтов не использовалось для вывода.",
    };
  return {
    local: false,
    label: "не определён",
    reason:
      socket.state === "SYN-RECV"
        ? "Получен TCP-запрос. SYN-RECV встречается и при одновременном открытии с двух сторон, поэтому единственный инициатор по нему не определяется."
        : "Начало TCP не попало в наблюдаемые снимки. Состояние, порт, приложение и направление байтов не доказывают, кто начал соединение.",
  };
}

/** Remembers only proven local starts for cookies still present in the snapshot. */
export class ConnectionObservations {
  private local = new Set<string>();
  constructor(private readonly limit = 4096) {}

  capture(apps: NetworkApp[]): Map<string, Initiation> {
    const started = new Set<string>();
    for (const app of apps)
      for (const socket of app.sockets ?? []) {
        if (socket.protocol === "tcp" && socket.state === "SYN-SENT" && cookie(socket))
          started.add(observationKey(socket));
      }
    const next = new Set<string>();
    const result = new Map<string, Initiation>();
    for (const app of apps)
      for (const socket of app.sockets ?? []) {
        const key = observationKey(socket);
        const known = Boolean(
          cookie(socket) &&
          socket.protocol === "tcp" &&
          (started.has(key) || this.local.has(key)) &&
          connectionKind(socket) !== "ports",
        );
        result.set(key, initiationInfo(socket, known));
        if (known && next.size < this.limit) next.add(key);
      }
    this.local = next;
    return result;
  }
}

export function timerDelay(raw: string): string {
  if (raw === "0") return "0 с";
  if (!/^(?:[0-9]+(?:\.[0-9]+)?(?:ms|sec|min|hr|day))+$/.test(raw)) return "не определено";
  const units: Record<string, string> = { ms: "мс", sec: "с", min: "мин", hr: "ч", day: "дн" };
  return [...raw.matchAll(/([0-9]+(?:\.[0-9]+)?)(ms|sec|min|hr|day)/g)]
    .map((match) => `${match[1].replace(".", ",")} ${units[match[2]]}`)
    .join(" ");
}

export function maintenanceInfo(socket: NetworkSocket): { label: string; reason: string } {
  const timer = socket.protocol === "tcp" ? socket.tcpTimer : undefined;
  if (!timer)
    return {
      label: "нет данных",
      reason:
        socket.protocol === "tcp"
          ? "В снимке нет сведений о TCP-таймере. Это не доказывает, что keepalive выключен. Heartbeat приложения и действия удалённой стороны здесь не определяются."
          : "Поддержание UDP/QUIC приложением и удалённой стороной по этому снимку не определяется.",
    };
  const labels: Record<string, string> = {
    keepalive: "таймер TCP keepalive",
    on: "повтор TCP / проверка доставки",
    timewait: "таймер завершённого TCP",
    persist: "проверка окна TCP",
    delack: "отложенное подтверждение TCP",
    unknown: "неизвестный TCP-таймер",
  };
  const label = labels[timer.kind] ?? "неизвестный TCP-таймер";
  return {
    label,
    reason: `ОС показывает локальный таймер; на момент снимка до срабатывания оставалось: ${timerDelay(timer.expires)}. Это не журнал отправленных пакетов и не подтверждение heartbeat приложения или удалённой стороны.`,
  };
}
