import type { NetworkApp, NetworkSocket } from "./api";
import {
  activityKey,
  formatTraffic,
  type ActivityReport,
  type SocketActivity,
} from "./connection-activity";
import { connectionKind, splitAddress } from "./connection-details";
import { escapeHtml } from "./ui-labels";

export interface ConnectionSignal {
  id: "listener" | "plaintext-port" | "temporary-executable" | "upload";
  title: string;
  reason: string;
  source: "Снимок ОС" | "Ручной замер";
}

type HostKind = "loopback" | "unspecified" | "address" | "unknown";

function hostKind(raw: string): HostKind {
  const host = raw.toLowerCase().replace(/%.+$/, "");
  if (["*", "0.0.0.0", "::"].includes(host)) return "unspecified";
  if (/^\d+\.\d+\.\d+\.\d+$/.test(host)) {
    const bytes = host.split(".").map(Number);
    if (bytes.some((value) => value > 255)) return "unknown";
    return bytes[0] === 127 ? "loopback" : "address";
  }
  if (host.includes(":")) {
    try {
      // URL normalises IPv6 locally; it does not resolve or contact this host.
      const canonical = new URL(`http://[${host}]/`).hostname.slice(1, -1);
      if (canonical === "::" || canonical === "::ffff:0:0") return "unspecified";
      if (canonical === "::1" || /^::ffff:7f[\da-f]{2}:[\da-f]{1,4}$/.test(canonical))
        return "loopback";
      return "address";
    } catch {
      return "unknown";
    }
  }
  return "unknown";
}

/** Local review hints, never a malware verdict or proof of the wire protocol. */
export function connectionSignals(
  app: NetworkApp,
  socket: NetworkSocket,
  activity?: SocketActivity,
): ConnectionSignal[] {
  const kind = connectionKind(socket);
  if (kind === "closing" || kind === "unknown") return [];
  const signals: ConnectionSignal[] = [];
  const local = splitAddress(socket.localAddress);
  const remote = splitAddress(socket.remoteAddress);
  const remoteHost = hostKind(remote.host);
  const listening = socket.protocol === "tcp" && socket.state === "LISTEN";
  const exposedListener = Boolean(
    listening && local.port && ["address", "unspecified"].includes(hostKind(local.host)),
  );
  const outsideLoopback = kind === "connections" && remoteHost === "address";
  if (exposedListener) {
    signals.push({
      id: "listener",
      title: "Входящий порт вне localhost",
      reason: `TCP-порт ${local.port} привязан к ${local.host} и не ограничен localhost. Доступ с других устройств зависит от интерфейсов и межсетевого экрана. Локальный сервер тоже может делать это намеренно.`,
      source: "Снимок ОС",
    });
  }
  const services: Record<number, string> = { 21: "FTP", 23: "Telnet", 80: "HTTP" };
  if (
    outsideLoopback &&
    socket.protocol === "tcp" &&
    socket.state === "ESTAB" &&
    remote.port &&
    services[remote.port]
  ) {
    signals.push({
      id: "plaintext-port",
      title: "Возможно соединение без шифрования",
      reason: `Удалённый TCP-порт ${remote.port} обычно используют для ${services[remote.port]}. Это подсказка по номеру порта: протокол и наличие шифрования не проверялись.`,
      source: "Снимок ОС",
    });
  }
  if (
    (outsideLoopback || exposedListener) &&
    /^\/(?:tmp|var\/tmp|dev\/shm)\//.test(app.execPath ?? "")
  ) {
    signals.push({
      id: "temporary-executable",
      title: "Сетевой процесс из временной папки",
      reason: `Файл программы: ${app.execPath}. Запуск из временной папки стоит проверить; установщики и переносимые приложения также могут работать оттуда.`,
      source: "Снимок ОС",
    });
  }
  if (
    outsideLoopback &&
    activity?.state === "exchange" &&
    Number.isFinite(activity.upload) &&
    Number.isFinite(activity.seconds) &&
    activity.seconds >= 5 &&
    activity.upload >= 10 * 1024 ** 2 &&
    activity.upload / activity.seconds >= 1024 ** 2
  ) {
    signals.push({
      id: "upload",
      title: "Интенсивная отправка данных",
      reason: `За ${activity.seconds.toLocaleString("ru-RU", { maximumFractionDigits: 1 })} с отправлено ${formatTraffic(activity.upload)}. Порог: от 10 МиБ и в среднем от 1 МиБ/с за окно не короче 5 с. Загрузка файлов или резервное копирование также дают такую активность.`,
      source: "Ручной замер",
    });
  }
  return signals;
}

export function suspiciousApps(apps: NetworkApp[], report: ActivityReport | null): NetworkApp[] {
  return apps.flatMap((app) => {
    const sockets = app.sockets?.filter(
      (socket) =>
        connectionSignals(app, socket, report?.sockets.get(activityKey(app, socket))).length > 0,
    );
    return sockets?.length ? [{ ...app, sockets }] : [];
  });
}

export function connectionRiskMarkup(signals: ConnectionSignal[]): string {
  if (!signals.length) return "";
  return `<div class="connection-risk"><span class="connection-risk-badge">Подозрительное · локальные признаки</span><ul>${signals.map((signal) => `<li><strong>${escapeHtml(signal.title)}</strong><p>${escapeHtml(signal.reason)}</p><small>${escapeHtml(signal.source)}</small></li>`).join("")}</ul></div>`;
}
