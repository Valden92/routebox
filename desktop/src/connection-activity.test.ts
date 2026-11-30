import { describe, expect, it } from "vitest";
import type { NetworkApp, NetworkSocket } from "./api";
import {
  activityKey,
  activityStatus,
  activitySummary,
  formatTraffic,
  measureActivity,
  socketActivityText,
} from "./connection-activity";
const socket: NetworkSocket = {
  protocol: "tcp",
  state: "ESTAB",
  localAddress: "192.0.2.1:50000",
  remoteAddress: "203.0.113.1:443",
  traffic: { id: "session-a", upload: 100, download: 500, sampledAt: 1000 },
};
const app: NetworkApp = {
  pid: 1,
  processName: "Browser",
  execPath: "/opt/browser",
  connections: 1,
  sockets: [socket],
};
const finalSocket = (
  traffic = { id: "session-a", upload: 1124, download: 2548, sampledAt: 6000 },
): NetworkSocket => ({ ...socket, traffic });
const list = (s: NetworkSocket): NetworkApp[] => [{ ...app, sockets: [s] }];
const result = (s = finalSocket()) => measureActivity([app], list(s), 5);

describe("windowed core traffic", () => {
  it("uses deltas and actual sample time, not lifetime counters or selected timer", () => {
    const r = measureActivity([app], list(finalSocket()), 10);
    const value = r.sockets.get(activityKey(app, socket))!;
    expect(value).toEqual({ state: "exchange", upload: 1024, download: 2048, seconds: 5 });
    expect(r.measured).toBe(1);
    expect(socketActivityText(value)).toContain("за 5 с");
    expect(activitySummary({ ...app, sockets: [finalSocket()] }, r)).toContain("Измерено 1 из 1");
  });
  it("only calls a connection idle when valid counters are unchanged", () => {
    const r = result(finalSocket({ ...socket.traffic!, sampledAt: 6000 }));
    expect(r.sockets.get(activityKey(app, socket))!.state).toBe("idle");
    expect(socketActivityText(r.sockets.get(activityKey(app, socket)))).toContain("Простой в окне");
    expect(result({ ...socket, traffic: undefined }).measured).toBe(0);
    expect(socketActivityText(undefined)).toContain("нет данных");
  });
  it.each([
    ["new session", { id: "session-b", upload: 1024, download: 4096, sampledAt: 6000 }],
    ["reset upload", { id: "session-a", upload: 0, download: 4096, sampledAt: 6000 }],
    ["reset download", { id: "session-a", upload: 1024, download: 0, sampledAt: 6000 }],
    ["zero time", { id: "session-a", upload: 1024, download: 4096, sampledAt: 1000 }],
    ["backwards clock", { id: "session-a", upload: 1024, download: 4096, sampledAt: 500 }],
    [
      "unsafe integer",
      { id: "session-a", upload: Number.MAX_SAFE_INTEGER + 1, download: 4096, sampledAt: 6000 },
    ],
    ["invalid counter", { id: "session-a", upload: NaN, download: 4096, sampledAt: 6000 }],
  ] as const)("does not fabricate activity for %s", (_, traffic) => {
    const r = result(finalSocket({ ...traffic }));
    expect(r.measured).toBe(0);
    expect([...r.sockets.values()][0].state).toBe("unavailable");
  });
  it("does not attribute a reused tuple to a different process", () => {
    const r = measureActivity([app], [{ ...app, pid: 2, sockets: [finalSocket()] }], 5);
    expect(r.measured).toBe(0);
    expect(r.missingAtEnd).toBe(1);
  });
  it("marks new, disappeared, and closing connections as uncovered", () => {
    expect(measureActivity([], list(finalSocket()), 5).measured).toBe(0);
    expect(measureActivity([app], [], 5).missingAtEnd).toBe(1);
    expect(result({ ...finalSocket(), state: "TIME-WAIT" }).total).toBe(0);
  });
  it("rejects duplicate endpoints in either snapshot", () => {
    expect(
      measureActivity([{ ...app, sockets: [socket, socket] }], list(finalSocket()), 5).measured,
    ).toBe(0);
    const r = measureActivity([app], [{ ...app, sockets: [finalSocket(), finalSocket()] }], 5);
    expect(r.measured).toBe(0);
    expect(r.total).toBe(1);
  });
  it("aggregates only measured visible sockets, without claiming a full application total", () => {
    const second = { ...socket, localAddress: "192.0.2.1:50001", traffic: undefined };
    const end = { ...app, connections: 2, sockets: [finalSocket(), second] };
    const r = measureActivity([app], [end], 5);
    expect(activitySummary(end, r)).toContain("Измерено 1 из 2");
    expect(activitySummary({ ...end, sockets: [second] }, r)).toContain("нет данных");
    expect(activitySummary({ ...end, sockets: [finalSocket()] }, r)).toContain("Измерено 1 из 1");
  });
  it("formats binary units and invalid numbers explicitly", () => {
    expect(formatTraffic(0)).toBe("0 Б");
    expect(formatTraffic(1024)).toBe("1 КиБ");
    expect(formatTraffic(1024 ** 2)).toBe("1 МиБ");
    expect(formatTraffic(-1)).toBe("—");
    expect(formatTraffic(Infinity)).toBe("—");
  });
  it("keeps cancellation/error notices visible over an earlier successful result", () => {
    const report = result();
    expect(
      activityStatus({ measurement: null, activity: report, notice: "Измерение отменено" }),
    ).toBe("Измерение отменено");
    expect(activityStatus({ measurement: null, activity: report, notice: "Ошибка замера" })).toBe(
      "Ошибка замера",
    );
    expect(activityStatus({ measurement: null, activity: report, notice: "" })).toContain(
      "измерено 1 из 1",
    );
    expect(activityStatus({ measurement: null, activity: null, notice: "" })).toBe("");
    expect(formatTraffic(0.2)).toBe("<1 Б");
  });
  it.each(["starting", "waiting", "finishing"] as const)(
    "reports phase %s while measuring",
    (phase) => {
      expect(
        activityStatus({ measurement: { seconds: 10, phase }, activity: null, notice: "old" }),
      ).toBe(
        {
          starting: "Получаем начальные счётчики…",
          waiting: "Наблюдаем 10 с…",
          finishing: "Получаем итоговые счётчики…",
        }[phase],
      );
    },
  );
});
