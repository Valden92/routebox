import { describe, expect, it } from "vitest";
import type { NetworkSocket } from "./api";
import { maintenanceInfo, observationKey, timerDelay } from "./connection-observation";
const socket: NetworkSocket = {
  protocol: "tcp",
  state: "ESTAB",
  localAddress: "192.0.2.1:50000",
  remoteAddress: "203.0.113.1:443",
  socketId: "abc",
};
describe("OS details disclosure identity", () => {
  it("normalizes the cookie while retaining the same socket's disclosure", () => {
    expect(observationKey({ ...socket, socketId: "000ABC" })).toBe(observationKey(socket));
  });
  it("separates a different socket or endpoint", () => {
    expect(observationKey({ ...socket, socketId: "def" })).not.toBe(observationKey(socket));
    expect(observationKey({ ...socket, remoteAddress: "203.0.113.2:443" })).not.toBe(
      observationKey(socket),
    );
  });
  it("handles missing or invalid cookies without retaining initiation state", () => {
    const missing = { ...socket, socketId: undefined };
    expect(observationKey({ ...socket, socketId: "0" })).toBe(observationKey(missing));
    expect(observationKey({ ...socket, socketId: "bad value" })).toBe(observationKey(missing));
    expect(observationKey({ ...missing, state: "LISTEN" })).not.toBe(observationKey(missing));
  });
});

describe("local OS maintenance", () => {
  it.each(["keepalive", "on", "timewait", "persist", "delack", "unknown"] as const)(
    "explains %s without claiming a sent heartbeat",
    (kind) => {
      const info = maintenanceInfo({ ...socket, tcpTimer: { kind, expires: "1min30sec" } });
      expect(info.label).toBeTruthy();
      expect(info.reason).toContain("1 мин 30 с");
      expect(info.reason).toContain("не журнал отправленных пакетов");
    },
  );
  it("does not claim keepalive is off when timer metadata is absent", () => {
    expect(maintenanceInfo(socket).label).toBe("нет данных");
    expect(maintenanceInfo(socket).reason).toContain("не доказывает");
    expect(
      maintenanceInfo({
        ...socket,
        protocol: "udp",
        tcpTimer: { kind: "keepalive", expires: "1sec" },
      }).label,
    ).toBe("нет данных");
  });
  it.each([
    ["47.5ms", "47,5 мс"],
    ["1min30sec", "1 мин 30 с"],
    ["0", "0 с"],
    ["bad", "не определено"],
    ["<script>", "не определено"],
  ])("formats timer %s", (raw, expected) => {
    expect(timerDelay(raw)).toBe(expected);
  });
});
