import { describe, expect, it, vi } from "vitest";
import type { NetworkApp } from "./api";
import {
  ConnectionsController,
  filterNetworkApps,
  networkAppName,
  socketState,
  type ConnectionsState,
} from "./network-connections";

const apps: NetworkApp[] = [
  {
    pid: 42042,
    processName: "browser",
    execPath: "/opt/browser/app",
    connections: 2,
    sockets: [
      {
        protocol: "tcp",
        state: "ESTAB",
        localAddress: "192.0.2.1:50000",
        remoteAddress: "203.0.113.4:443",
      },
      { protocol: "udp", state: "UNCONN", localAddress: "[::1]:5353", remoteAddress: "[::]:*" },
    ],
  },
  {
    pid: 0,
    processName: "",
    connections: 1,
    sockets: [
      {
        protocol: "tcp",
        state: "TIME-WAIT",
        localAddress: "127.0.0.1:10000",
        remoteAddress: "127.0.0.1:8000",
      },
    ],
  },
];
const all = { query: "", protocol: "all" as const };

describe("network snapshot filters", () => {
  it("finds observed domains and separates open ports from old connections", () => {
    const values: NetworkApp[] = [
      {
        ...apps[0],
        sockets: [
          { ...apps[0].sockets![0], domain: "example.com" },
          { ...apps[0].sockets![0], state: "LISTEN" },
          { ...apps[0].sockets![0], state: "TIME-WAIT" },
        ],
      },
    ];
    expect(filterNetworkApps(values, { ...all, query: "example.com" })[0].sockets).toHaveLength(1);
    expect(filterNetworkApps(values, { ...all, kind: "ports" })[0].sockets?.[0].state).toBe(
      "LISTEN",
    );
    expect(filterNetworkApps(values, { ...all, kind: "connections" })[0].sockets?.[0].state).toBe(
      "ESTAB",
    );
    expect(filterNetworkApps(values, { ...all, kind: "closing" })[0].sockets?.[0].state).toBe(
      "TIME-WAIT",
    );
  });
  it.each(["BROWSER", "/opt/browser", "42042"])(
    "finds processes by name, path and PID: %s",
    (query) => {
      const found = filterNetworkApps(apps, { ...all, query });
      expect(found.map((a) => a.pid)).toEqual([42042]);
      expect(found[0].sockets).toHaveLength(2);
    },
  );
  it("combines protocol with address/port, preserving the original snapshot", () => {
    const before = JSON.stringify(apps);
    const found = filterNetworkApps(apps, { query: "  5353 ", protocol: "udp" });
    expect(found[0].sockets).toHaveLength(1);
    expect(found[0].connections).toBe(2);
    expect(filterNetworkApps(apps, { query: "5353", protocol: "tcp" })).toEqual([]);
    expect(JSON.stringify(apps)).toBe(before);
  });
  it("finds state labels and preserves ownerless sockets", () => {
    expect(filterNetworkApps(apps, { ...all, query: "ожидание освобождения" })[0].pid).toBe(0);
    expect(networkAppName(apps[1])).toBe("Процесс не определён");
    expect(networkAppName({ ...apps[1], pid: 99 })).toBe("Процесс #99");
    expect(socketState("NEW-STATE")).toBe("NEW-STATE");
  });
  it("finds the refined SYN-RECV description in text search", () => {
    const pending = [{ ...apps[0], sockets: [{ ...apps[0].sockets![0], state: "SYN-RECV" }] }];
    expect(filterNetworkApps(pending, { ...all, query: "согласование tcp" })).toHaveLength(1);
    expect(filterNetworkApps(pending, { ...all, query: "SYN-RECV" })).toHaveLength(1);
  });
  it("handles old API snapshots without inventing details", () => {
    const old = { pid: 1, processName: "old", connections: 3 };
    expect(filterNetworkApps([old], all)).toEqual([old]);
    expect(filterNetworkApps([old], { ...all, protocol: "udp" })).toEqual([]);
    expect(filterNetworkApps([], all)).toEqual([]);
  });
  it("does not hide processes beyond the old 40-process limit", () => {
    const many = Array.from({ length: 80 }, (_, i) => ({ ...apps[0], pid: i + 1 }));
    expect(filterNetworkApps(many, all)).toHaveLength(80);
  });
});

describe("snapshot refresh", () => {
  it("preserves previous data and timestamp when a scan fails", async () => {
    const scan = vi.fn().mockResolvedValueOnce(apps).mockRejectedValueOnce(new Error("ss failed"));
    let state: ConnectionsState | null = null;
    const controller = new ConnectionsController(scan, (next) => {
      state = next;
    });
    await controller.refresh();
    const before = state! as ConnectionsState;
    await controller.refresh();
    const failed = state! as ConnectionsState;
    expect(failed.apps).toBe(before.apps);
    expect(failed.receivedAt).toBe(before.receivedAt);
    expect(failed.pending).toBe(false);
    expect(failed.error).toBe("ss failed");
  });
  it("suppresses overlapping scans and clears the previous error after success", async () => {
    let finish!: (apps: NetworkApp[]) => void;
    const scan = vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockImplementationOnce(
        () =>
          new Promise<NetworkApp[]>((resolve) => {
            finish = resolve;
          }),
      );
    const states: ConnectionsState[] = [];
    const controller = new ConnectionsController(scan, (next) => states.push(next));
    await controller.refresh();
    const refreshing = controller.refresh();
    await controller.refresh();
    expect(scan).toHaveBeenCalledTimes(2);
    expect(states[states.length - 1]?.pending).toBe(true);
    finish(apps);
    await refreshing;
    expect(states[states.length - 1]?.error).toBe("");
    expect(states[states.length - 1]?.apps).toBe(apps);
  });
  it("accepts the old null empty response without leaving the button pending", async () => {
    const changed = vi.fn();
    const controller = new ConnectionsController(async () => null, changed);
    await controller.refresh();
    expect(changed.mock.lastCall?.[0]).toMatchObject({ apps: [], pending: false, error: "" });
  });
});

describe("activity measurement lifecycle", () => {
  const sample = (n: number): NetworkApp[] => [
    {
      ...apps[0],
      sockets: [
        {
          ...apps[0].sockets![0],
          traffic: { id: "a", upload: n * 1024, download: n * 2048, sampledAt: 1000 + n * 5000 },
        },
      ],
    },
  ];
  it("takes exactly two scans, keeps the selected window, and prevents overlaps", async () => {
    vi.useFakeTimers();
    try {
      const scan = vi.fn().mockResolvedValueOnce(sample(0)).mockResolvedValueOnce(sample(1));
      let state: ConnectionsState | undefined;
      const c = new ConnectionsController(scan, (s) => (state = s));
      const running = c.measure(5);
      await Promise.resolve();
      expect(state!.measurement?.phase).toBe("waiting");
      await c.refresh();
      await c.measure(10);
      expect(scan).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(4999);
      expect(scan).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1);
      await running;
      expect(scan).toHaveBeenCalledTimes(2);
      expect(state!.activity?.measured).toBe(1);
      expect(state!.pending).toBe(false);
      expect(state!.measurement).toBeNull();
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
  it("cancels waiting without a final scan and restores the previous snapshot", async () => {
    vi.useFakeTimers();
    try {
      const scan = vi.fn().mockResolvedValue(sample(0));
      let state: ConnectionsState | undefined;
      const c = new ConnectionsController(scan, (s) => (state = s));
      await c.refresh();
      const before = state!;
      const running = c.measure(30);
      await Promise.resolve();
      c.cancelMeasurement();
      await running;
      await vi.advanceTimersByTimeAsync(30000);
      expect(scan).toHaveBeenCalledTimes(2);
      expect(state!.apps).toBe(before.apps);
      expect(state!.receivedAt).toBe(before.receivedAt);
      expect(state!.notice).toContain("отменено");
      expect(state!.pending).toBe(false);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
  it("ignores an aborted in-flight result after a new refresh", async () => {
    let finish!: (value: NetworkApp[]) => void;
    const scan = vi
      .fn()
      .mockImplementationOnce(() => new Promise<NetworkApp[]>((resolve) => (finish = resolve)))
      .mockResolvedValueOnce(sample(1));
    let state: ConnectionsState | undefined;
    const c = new ConnectionsController(scan, (s) => (state = s));
    const running = c.measure(5);
    const signal = scan.mock.calls[0][0] as AbortSignal;
    c.cancelMeasurement();
    expect(signal.aborted).toBe(true);
    await c.refresh();
    finish(sample(0));
    await running;
    expect(state!.apps).toEqual(sample(1));
    expect(state!.activity).toBeNull();
  });
  it("preserves previous measurement and timestamp when the final scan fails", async () => {
    vi.useFakeTimers();
    try {
      const scan = vi
        .fn()
        .mockResolvedValueOnce(sample(0))
        .mockResolvedValueOnce(sample(1))
        .mockResolvedValueOnce(sample(1))
        .mockRejectedValueOnce(new Error("offline"));
      let state: ConnectionsState | undefined;
      const c = new ConnectionsController(scan, (s) => (state = s));
      const first = c.measure(5);
      await vi.advanceTimersByTimeAsync(5000);
      await first;
      const before = state!;
      const second = c.measure(5);
      await vi.advanceTimersByTimeAsync(5000);
      await second;
      expect(state!.error).toBe("offline");
      expect(state!.activity).toBe(before.activity);
      expect(state!.apps).toBe(before.apps);
      expect(state!.receivedAt).toBe(before.receivedAt);
      expect(state!.pending).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });
  it("rejects unsupported windows without a request", async () => {
    const scan = vi.fn();
    const c = new ConnectionsController(scan, () => {});
    await c.measure(0);
    await c.measure(3600);
    expect(scan).not.toHaveBeenCalled();
  });
  it("cancels during the final fetch without publishing its late response", async () => {
    vi.useFakeTimers();
    try {
      let finish!: (value: NetworkApp[]) => void;
      const scan = vi
        .fn()
        .mockResolvedValueOnce(sample(0))
        .mockImplementationOnce(() => new Promise<NetworkApp[]>((resolve) => (finish = resolve)));
      let state: ConnectionsState | undefined;
      const c = new ConnectionsController(scan, (next) => (state = next));
      const running = c.measure(5);
      await vi.advanceTimersByTimeAsync(5000);
      expect(state!.measurement?.phase).toBe("finishing");
      c.cancelMeasurement();
      finish(sample(1));
      await running;
      expect(state!.apps).toBeNull();
      expect(state!.activity).toBeNull();
      expect(state!.pending).toBe(false);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("initiation across scans", () => {
  it("observes the first activity snapshot even before the final snapshot is rendered", async () => {
    vi.useFakeTimers();
    try {
      const start = {
        ...apps[0],
        sockets: [{ ...apps[0].sockets![0], socketId: "abc", state: "SYN-SENT" }],
      };
      const end = { ...start, sockets: [{ ...start.sockets[0], state: "ESTAB" }] };
      const scan = vi.fn().mockResolvedValueOnce([start]).mockResolvedValueOnce([end]);
      let state: ConnectionsState | undefined;
      const c = new ConnectionsController(scan, (next) => (state = next));
      const running = c.measure(5);
      await vi.advanceTimersByTimeAsync(5000);
      await running;
      expect([...state!.origins.values()][0].local).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
  it("retains prior evidence after a refresh failure without using stale new data", async () => {
    const start = {
      ...apps[0],
      sockets: [{ ...apps[0].sockets![0], socketId: "abc", state: "SYN-SENT" }],
    };
    const end = { ...start, sockets: [{ ...start.sockets[0], state: "ESTAB" }] };
    const scan = vi
      .fn()
      .mockResolvedValueOnce([start])
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce([end]);
    let state: ConnectionsState | undefined;
    const c = new ConnectionsController(scan, (next) => (state = next));
    await c.refresh();
    const before = state!.origins;
    await c.refresh();
    expect(state!.origins).toBe(before);
    await c.refresh();
    expect([...state!.origins.values()][0].local).toBe(true);
  });
});
