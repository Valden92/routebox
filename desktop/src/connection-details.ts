import type { NetworkSocket } from "./api";

export type ConnectionKind = "connections" | "ports" | "closing" | "unknown";

export function splitAddress(raw: string) {
  const bracketed = /^\[(.+)\]:([0-9]+|\*)$/.exec(raw);
  const separator = raw.lastIndexOf(":");
  const host = bracketed?.[1] ?? (separator >= 0 ? raw.slice(0, separator) : raw);
  const value = bracketed?.[2] ?? (separator >= 0 ? raw.slice(separator + 1) : "");
  const port = /^[0-9]+$/.test(value) && Number(value) <= 65535 ? Number(value) : null;
  return { host, port };
}

function unspecified(host: string) {
  return ["", "*", "0.0.0.0", "::"].includes(host);
}

export function addressMeaning(raw: string, local: boolean): string {
  let { host } = splitAddress(raw);
  host = host
    .toLowerCase()
    .replace(/%.+$/, "")
    .replace(/^::ffff:/, "");
  if (unspecified(host)) return local ? "Все адреса этого компьютера" : "Конкретный адрес не задан";
  if (host === "::1" || /^127\./.test(host)) return "Этот же компьютер (localhost)";
  if (
    /^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.|169\.254\.)/.test(host) ||
    /^(f[cd]|fe[89ab])/.test(host)
  ) {
    return local ? "Адрес компьютера в частной сети" : "Узел частной сети или VPN";
  }
  if (/^(22[4-9]|23[0-9])\./.test(host) || host.startsWith("ff"))
    return "Групповой адрес для нескольких узлов";
  return local ? "Адрес этого компьютера" : "Удалённый сетевой узел";
}

export function connectionKind(socket: NetworkSocket): ConnectionKind {
  if (
    socket.state === "LISTEN" ||
    (socket.protocol === "udp" &&
      socket.state === "UNCONN" &&
      unspecified(splitAddress(socket.remoteAddress).host))
  )
    return "ports";
  if (
    [
      "TIME-WAIT",
      "CLOSE-WAIT",
      "FIN-WAIT-1",
      "FIN-WAIT-2",
      "LAST-ACK",
      "CLOSING",
      "CLOSED",
    ].includes(socket.state)
  )
    return "closing";
  if (["ESTAB", "SYN-SENT", "SYN-RECV"].includes(socket.state) || socket.protocol === "udp")
    return "connections";
  return "unknown";
}

export function connectionMeaning(socket: NetworkSocket) {
  const kind = connectionKind(socket);
  if (socket.state === "LISTEN")
    return {
      kind,
      title: "Ожидает входящие подключения",
      description:
        "Приложение открыло порт. Конкретного удалённого собеседника у этой записи ещё нет.",
    };
  if (kind === "ports")
    return {
      kind,
      title: "UDP-порт открыт",
      description:
        "Приложение может отправлять и получать UDP-пакеты. Фиксированный удалённый адрес не выбран.",
    };
  if (socket.state === "TIME-WAIT" || socket.state === "CLOSED")
    return {
      kind,
      title: "Соединение уже завершено",
      description:
        "ОС временно хранит запись после закрытия. Это не означает, что приложение продолжает обмен.",
    };
  if (socket.state === "CLOSE-WAIT")
    return {
      kind,
      title: "Ожидание закрытия приложением",
      description:
        "Удалённая сторона завершила передачу; приложение ещё не закрыло свою сторону соединения.",
    };
  if (kind === "closing")
    return {
      kind,
      title: "Соединение завершается",
      description:
        "Идёт завершение TCP-соединения. По этой записи нельзя судить об обычной активности приложения.",
    };
  if (socket.state === "SYN-SENT")
    return {
      kind,
      title: "Приложение устанавливает соединение",
      description: "Отправлен запрос TCP-подключения, ожидается ответ удалённого узла.",
    };
  if (socket.state === "SYN-RECV")
    return {
      kind,
      title: "Согласование TCP после входящего запроса",
      description:
        "Получен запрос TCP-подключения, согласование ещё не завершено. Одного этого состояния недостаточно, чтобы определить единственного инициатора.",
    };
  if (socket.protocol === "udp")
    return {
      kind,
      title: "UDP с выбранным адресатом",
      description:
        "Для UDP-сокета выбран удалённый узел. Наличие записи не показывает, передаются ли сейчас пакеты.",
    };
  if (socket.state === "ESTAB")
    return {
      kind,
      title: "Соединение открыто",
      description:
        "TCP-соединение установлено. Сейчас оно может передавать данные или простаивать.",
    };
  return {
    kind,
    title: "Состояние не распознано",
    description:
      "Техническое состояние показано ниже; назначение и активность по нему не определены.",
  };
}

/** Port conventions are hints, never protocol detection or trust scores. */
export function serviceHint(socket: NetworkSocket): string {
  if (connectionKind(socket) === "closing") return "";
  const port = splitAddress(
    connectionKind(socket) === "ports" ? socket.localAddress : socket.remoteAddress,
  ).port;
  const key = `${socket.protocol}:${port}`;
  const known: Record<string, string> = {
    "tcp:443": "Обычно веб-сервис (HTTPS)",
    "udp:443": "Обычно HTTPS, в том числе HTTP/3",
    "tcp:80": "Обычно веб-сервис (HTTP)",
    "tcp:22": "Обычно удалённый доступ SSH",
    "tcp:53": "Обычно DNS: получение сетевых адресов",
    "udp:53": "Обычно DNS: получение сетевых адресов",
    "udp:5353": "Обычно mDNS: поиск устройств в сети",
    "udp:123": "Обычно NTP: синхронизация часов",
    "tcp:853": "Обычно зашифрованный DNS (TLS)",
  };
  return known[key]
    ? `${known[key]} · подсказка по порту ${port}, протокол не проверялся`
    : "Назначение сервиса по этому снимку не определено";
}

export function connectionCounts(sockets: NetworkSocket[]) {
  const counts = { connections: 0, ports: 0, closing: 0, unknown: 0 };
  for (const socket of sockets) counts[connectionKind(socket)]++;
  return [
    counts.connections ? `Соединения: ${counts.connections}` : "",
    counts.ports ? `Открытые порты: ${counts.ports}` : "",
    counts.closing ? `Завершение: ${counts.closing}` : "",
    counts.unknown ? `Другие записи: ${counts.unknown}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
