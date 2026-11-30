import type { NetworkSocket } from "./api";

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
