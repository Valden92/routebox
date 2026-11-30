import { describe, expect, it } from "vitest";
import type { NetworkSocket } from "./api";
import {
  addressMeaning,
  connectionCounts,
  connectionKind,
  connectionMeaning,
  serviceHint,
  splitAddress,
} from "./connection-details";

const socket: NetworkSocket = {
  protocol: "tcp",
  state: "ESTAB",
  localAddress: "192.168.1.2:50000",
  remoteAddress: "203.0.113.4:443",
};

describe("human connection explanations", () => {
  it.each([
    ["LISTEN", "ports", "Ожидает входящие подключения"],
    ["ESTAB", "connections", "Соединение открыто"],
    ["SYN-SENT", "connections", "Приложение устанавливает соединение"],
    ["SYN-RECV", "connections", "Согласование TCP после входящего запроса"],
    ["TIME-WAIT", "closing", "Соединение уже завершено"],
    ["CLOSED", "closing", "Соединение уже завершено"],
    ["CLOSE-WAIT", "closing", "Ожидание закрытия приложением"],
    ["FIN-WAIT-1", "closing", "Соединение завершается"],
    ["NEW-STATE", "unknown", "Состояние не распознано"],
  ])("explains %s without labelling it as traffic activity", (state, kind, title) => {
    const meaning = connectionMeaning({ ...socket, state });
    expect(meaning.kind).toBe(kind);
    expect(meaning.title).toBe(title);
    expect(meaning.description).not.toBe("");
  });
  it("distinguishes UDP binding from a connected UDP socket", () => {
    const udp: NetworkSocket = {
      ...socket,
      protocol: "udp",
      state: "UNCONN",
      remoteAddress: "[::]:*",
    };
    expect(connectionKind(udp)).toBe("ports");
    expect(connectionMeaning(udp).title).toBe("UDP-порт открыт");
    expect(
      connectionMeaning({ ...udp, state: "ESTAB", remoteAddress: "203.0.113.4:443" }).title,
    ).toBe("UDP с выбранным адресатом");
  });
  it("shows separate totals for connections, open ports and closing records", () => {
    expect(
      connectionCounts([socket, { ...socket, state: "LISTEN" }, { ...socket, state: "TIME-WAIT" }]),
    ).toBe("Соединения: 1 · Открытые порты: 1 · Завершение: 1");
  });
});

describe("addresses and service hints", () => {
  it("keeps IPv6 and wildcard ports distinct", () => {
    expect(splitAddress("[2001:db8::1]:443")).toEqual({ host: "2001:db8::1", port: 443 });
    expect(splitAddress("*:*")).toEqual({ host: "*", port: null });
    expect(splitAddress("127.0.0.1:70000").port).toBeNull();
  });
  it.each(["127.0.0.1:8000", "[::1]:8080", "[::ffff:127.0.0.1]:90"])(
    "explains loopback %s",
    (address) => {
      expect(addressMeaning(address, false)).toBe("Этот же компьютер (localhost)");
    },
  );
  it("explains private, multicast and wildcard addresses without guessing a route", () => {
    expect(addressMeaning("0.0.0.0:8000", true)).toBe("Все адреса этого компьютера");
    expect(addressMeaning("*:5151", false)).toBe("Конкретный адрес не задан");
    expect(addressMeaning("10.0.0.1:443", false)).toContain("частной сети или VPN");
    expect(addressMeaning("[fd00::1]:443", false)).toContain("частной сети или VPN");
    expect(addressMeaning("224.0.0.251:5353", false)).toContain("Групповой");
  });
  it("marks a familiar port as a convention rather than detected traffic", () => {
    expect(serviceHint(socket)).toContain("Обычно веб-сервис (HTTPS)");
    expect(serviceHint(socket)).toContain("протокол не проверялся");
    expect(serviceHint({ ...socket, remoteAddress: "203.0.113.4:65000" })).toContain(
      "не определено",
    );
    expect(serviceHint({ ...socket, state: "TIME-WAIT" })).toBe("");
    expect(
      serviceHint({ ...socket, state: "LISTEN", localAddress: "0.0.0.0:53", remoteAddress: "*:*" }),
    ).toContain("DNS");
  });
});
