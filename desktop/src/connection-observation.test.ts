import { describe, expect, it } from "vitest";
import type { NetworkApp, NetworkSocket } from "./api";
import {
  ConnectionObservations,
  initiationInfo,
  maintenanceInfo,
  observationKey,
  timerDelay,
} from "./connection-observation";
const socket: NetworkSocket = {
  protocol: "tcp",
  state: "SYN-SENT",
  localAddress: "192.0.2.1:50000",
  remoteAddress: "203.0.113.1:443",
  socketId: "abc",
};
const app = (s: NetworkSocket): NetworkApp[] => [
  { pid: 1, processName: "fixture", connections: 1, sockets: [s] },
];
const value = (map: ReturnType<ConnectionObservations["capture"]>, s: NetworkSocket) =>
  map.get(observationKey(s))!;

describe("connection initiation evidence", () => {
  it("remembers observed SYN-SENT only for the same cookie and tuple", () => {
    const seen = new ConnectionObservations();
    expect(value(seen.capture(app(socket)), socket).local).toBe(true);
    const established = { ...socket, state: "ESTAB" };
    expect(value(seen.capture(app(established)), established).local).toBe(true);
    const newSocket = { ...established, socketId: "def" };
    expect(value(seen.capture(app(newSocket)), newSocket).local).toBe(false);
  });
  it.each(["localAddress", "remoteAddress"] as const)(
    "does not reuse proof after %s changes",
    (field) => {
      const seen = new ConnectionObservations();
      seen.capture(app(socket));
      const changed = { ...socket, state: "ESTAB", [field]: "192.0.2.5:1234" };
      expect(value(seen.capture(app(changed)), changed).local).toBe(false);
    },
  );
  it("does not infer remote initiation from SYN-RECV, including simultaneous open", () => {
    const received = { ...socket, state: "SYN-RECV" };
    expect(initiationInfo(received).local).toBe(false);
    expect(initiationInfo(received).label).toBe("не определён");
    const seen = new ConnectionObservations();
    seen.capture(app(socket));
    expect(value(seen.capture(app(received)), received).local).toBe(true);
    expect(initiationInfo(socket).reason).toContain("не исключает одновременную");
  });
  it("normalizes cookies and never remembers an absent, invalid or sentinel cookie", () => {
    const seen = new ConnectionObservations();
    seen.capture(app({ ...socket, socketId: "000ABC" }));
    expect(
      value(seen.capture(app({ ...socket, state: "ESTAB" })), { ...socket, state: "ESTAB" }).local,
    ).toBe(true);
    for (const socketId of [undefined, "0", "ffffffffffffffff", "bad value"]) {
      const tracker = new ConnectionObservations();
      const start = { ...socket, socketId };
      tracker.capture(app(start));
      const end = { ...start, state: "ESTAB" };
      expect(value(tracker.capture(app(end)), end).local).toBe(false);
    }
  });
  it("forgets absent sockets and bounds retained proof", () => {
    const seen = new ConnectionObservations(1);
    const second = { ...socket, socketId: "def", localAddress: "192.0.2.1:50001" };
    seen.capture([{ ...app(socket)[0], sockets: [socket, second] }]);
    const end = { ...second, state: "ESTAB" };
    expect(value(seen.capture(app(end)), end).local).toBe(false);
    seen.capture(app(socket));
    seen.capture([]);
    const established = { ...socket, state: "ESTAB" };
    expect(value(seen.capture(app(established)), established).local).toBe(false);
  });
  it("does not infer initiation from ports, traffic, UDP peers or established TCP", () => {
    expect(initiationInfo({ ...socket, state: "LISTEN" }).label).toContain("не применимо");
    expect(initiationInfo({ ...socket, protocol: "udp", state: "ESTAB" }).local).toBe(false);
    expect(
      initiationInfo({
        ...socket,
        state: "ESTAB",
        traffic: { id: "core", upload: 50000, download: 0, sampledAt: 1000 },
      }).local,
    ).toBe(false);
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
