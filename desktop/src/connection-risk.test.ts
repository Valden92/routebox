import { describe, expect, it } from "vitest";
import type { NetworkApp, NetworkSocket } from "./api";
import { activityKey, type ActivityReport, type SocketActivity } from "./connection-activity";
import { connectionRiskMarkup, connectionSignals, suspiciousApps } from "./connection-risk";

const socket: NetworkSocket = {
  protocol: "tcp",
  state: "ESTAB",
  localAddress: "192.0.2.1:50000",
  remoteAddress: "203.0.113.1:443",
};
const app: NetworkApp = {
  pid: 42,
  processName: "Fixture",
  execPath: "/opt/fixture",
  connections: 1,
  sockets: [socket],
};
const activity: SocketActivity = {
  state: "exchange",
  upload: 10 * 1024 ** 2,
  download: 0,
  seconds: 10,
};
const ids = (s: NetworkSocket, owner = app, measured?: SocketActivity) =>
  connectionSignals(owner, s, measured).map((signal) => signal.id);

describe("local suspicion signals", () => {
  it.each([80, 21, 23])(
    "treats TCP port %s as a convention with an explicit uncertainty",
    (port) => {
      const signals = connectionSignals(app, { ...socket, remoteAddress: `203.0.113.1:${port}` });
      expect(signals.map((signal) => signal.id)).toEqual(["plaintext-port"]);
      expect(signals[0].reason).toContain("шифрования не проверялись");
      expect(signals[0].source).toBe("Снимок ОС");
    },
  );
  it("does not infer TLS, reputation or malware from an ordinary or unknown port", () => {
    expect(ids(socket)).toEqual([]);
    expect(ids({ ...socket, remoteAddress: "203.0.113.1:65000", domain: "unknown.test" })).toEqual(
      [],
    );
    expect(ids({ ...socket, protocol: "udp", remoteAddress: "203.0.113.1:80" })).toEqual([]);
    expect(ids({ ...socket, state: "SYN-SENT", remoteAddress: "203.0.113.1:80" })).toEqual([]);
  });
  it.each([
    "127.0.0.1:80",
    "127.22.1.1:80",
    "[::1]:80",
    "[0:0:0:0:0:0:0:1]:80",
    "[::ffff:127.0.0.1]:80",
    "[::ffff:7f00:1]:80",
    "[::1%lo]:80",
  ])("does not flag localhost traffic %s", (address) => {
    expect(
      ids({ ...socket, remoteAddress: address }, { ...app, execPath: "/tmp/helper" }, activity),
    ).toEqual([]);
    expect(
      ids(
        { ...socket, state: "LISTEN", localAddress: address, remoteAddress: "*:*" },
        { ...app, execPath: "/tmp/helper" },
      ),
    ).toEqual([]);
  });
  it.each([
    "0.0.0.0:8080",
    "*:8080",
    "[::]:8080",
    "[0:0:0:0:0:0:0:0]:8080",
    "[::ffff:0.0.0.0]:8080",
    "192.168.1.2:8080",
    "[fe80::1%eth0]:8080",
  ])("flags non-loopback TCP listeners %s without asserting external reachability", (address) => {
    const signals = connectionSignals(app, {
      ...socket,
      state: "LISTEN",
      localAddress: address,
      remoteAddress: "*:*",
    });
    expect(signals.map((signal) => signal.id)).toEqual(["listener"]);
    expect(signals[0].reason).toContain("межсетевого экрана");
  });
  it.each(["", "broken:8080", "999.1.1.1:8080", "[bad::ip]:8080", "0.0.0.0:0", "0.0.0.0:99999"])(
    "does not infer listener exposure from missing or invalid data %s",
    (address) => {
      expect(
        ids({ ...socket, state: "LISTEN", localAddress: address, remoteAddress: "*:*" }),
      ).toEqual([]);
    },
  );
  it("does not mark ordinary UDP discovery bindings as exposed TCP listeners", () => {
    expect(
      ids({
        ...socket,
        protocol: "udp",
        state: "UNCONN",
        localAddress: "0.0.0.0:5353",
        remoteAddress: "*:*",
      }),
    ).toEqual([]);
  });
  it.each(["TIME-WAIT", "CLOSE-WAIT", "CLOSED", "NEW-STATE"])(
    "does not attach current risk to closing or unknown state %s",
    (state) => {
      expect(
        ids(
          { ...socket, state, remoteAddress: "203.0.113.1:80" },
          { ...app, execPath: "/tmp/fixture" },
          activity,
        ),
      ).toEqual([]);
    },
  );
  it.each(["/tmp/fixture", "/var/tmp/fixture", "/dev/shm/fixture"])(
    "explains a temporary executable %s without a malware verdict",
    (execPath) => {
      const signals = connectionSignals({ ...app, execPath }, socket);
      expect(signals.map((signal) => signal.id)).toEqual(["temporary-executable"]);
      expect(signals[0].reason).toContain("переносимые приложения");
    },
  );
  it.each([undefined, "/opt/fixture", "/tmpfile/fixture", "/var/temporary/fixture"])(
    "does not infer temporary execution from %s",
    (execPath) => {
      expect(ids(socket, { ...app, execPath })).toEqual([]);
    },
  );
  it("requires a valid manual measurement with both upload thresholds", () => {
    const signals = connectionSignals(app, socket, activity);
    expect(signals.map((signal) => signal.id)).toEqual(["upload"]);
    expect(signals[0].reason).toContain("10 МиБ");
    expect(signals[0].source).toBe("Ручной замер");
    for (const patch of [
      { state: "unavailable" as const },
      { state: "idle" as const },
      { seconds: 4 },
      { seconds: 11 },
      { seconds: Infinity },
      { upload: 10 * 1024 ** 2 - 1 },
      { upload: NaN },
      { upload: -1 },
      { upload: 0, download: 100 * 1024 ** 2 },
    ])
      expect(ids(socket, app, { ...activity, ...patch })).toEqual([]);
    expect(ids(socket)).toEqual([]);
  });
  it("shows each distinct reason and escapes executable paths", () => {
    const signals = connectionSignals(
      { ...app, execPath: '/tmp/<img src=x onerror="alert(1)">' },
      { ...socket, remoteAddress: "203.0.113.1:80" },
      activity,
    );
    expect(signals.map((signal) => signal.id)).toEqual([
      "plaintext-port",
      "temporary-executable",
      "upload",
    ]);
    const html = connectionRiskMarkup(signals);
    expect(html).toContain("Подозрительное · локальные признаки");
    expect(html).toContain("&lt;img");
    expect(html).not.toContain("<img");
    expect(connectionRiskMarkup([])).toBe("");
  });
});

it("filters only marked sockets, preserving original snapshot and measured activity", () => {
  const http = { ...socket, remoteAddress: "203.0.113.1:80" };
  const source = [
    { ...app, connections: 2, sockets: [socket, http] },
    { ...app, pid: 43, sockets: undefined },
  ];
  const original = structuredClone(source);
  const selected = suspiciousApps(source, null);
  expect(selected).toEqual([{ ...source[0], sockets: [http] }]);
  expect(source).toEqual(original);
  const report: ActivityReport = {
    sockets: new Map([[activityKey(app, socket), activity]]),
    measured: 1,
    total: 1,
    missingAtEnd: 0,
    requestedSeconds: 10,
  };
  expect(suspiciousApps([app], report)).toEqual([app]);
  expect(suspiciousApps([app], null)).toEqual([]);
});
