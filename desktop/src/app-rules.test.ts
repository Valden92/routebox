import { describe, expect, it } from "vitest";
import type { AppRule } from "./api";
import { appRulesMarkup, appRouteAvailability, appRouteOptions, filterAppRules } from "./app-rules";

const rules: AppRule[] = [
  { id: "a", processName: "ChatGPT", path: "personal", enabled: true },
  { id: "b", processName: "Browser", execPath: "/opt/browser", path: "direct", enabled: false },
  { id: "c", processName: "Work", path: "work", enabled: true },
];
const all = { query: "", path: "all", enabled: "all" } as const;

describe("saved application rules", () => {
  it("shows saved rules without requiring a running process or sockets", () => {
    const html = appRulesMarkup(rules);
    for (const rule of rules) expect(html).toContain(rule.processName);
    expect(html).toContain('data-app-rule-path="a"');
    expect(html).toContain('data-app-rule-enabled="b"');
    expect(html).toContain('data-del="c"');
    expect(html).toContain("Все процессы с этим именем");
    expect(html).toContain("/opt/browser");
    expect(html).toContain("is-disabled");
  });

  it("searches names and stored executable paths without changing source order", () => {
    expect(filterAppRules(rules, { ...all, query: " chatgpt " })).toEqual([rules[0]]);
    expect(filterAppRules(rules, { ...all, query: "/OPT" })).toEqual([rules[1]]);
    expect(filterAppRules(rules, all)).toEqual(rules);
  });

  it("combines common route, state and query filters; deny shows no application rules", () => {
    expect(
      filterAppRules(rules, { query: "browser", path: "direct", enabled: "disabled" }),
    ).toEqual([rules[1]]);
    expect(filterAppRules(rules, { ...all, enabled: "enabled" })).toEqual([rules[0], rules[2]]);
    expect(filterAppRules(rules, { ...all, path: "block" })).toEqual([]);
    expect(filterAppRules(rules, { ...all, query: "missing" })).toEqual([]);
  });

  it.each(["personal", "direct", "work"] as const)(
    "selects only the requested supported route %s",
    (path) => {
      const html = appRouteOptions(path, false);
      expect(html).toContain(`value="${path}" selected`);
      expect(html.match(/ selected/g)).toHaveLength(1);
      expect(html).not.toContain('value="block"');
      expect(appRouteAvailability(path)).toBeTruthy();
    },
  );

  it("escapes imported names, paths and IDs in labels and attributes", () => {
    const html = appRulesMarkup([
      { ...rules[0], id: '" onclick="bad', processName: "<img src=x>", execPath: "<script>" },
    ]);
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script>");
    expect(html).toContain("&lt;img");
    expect(html).toContain("&quot;");
  });
});

it("offers an explicit application deny while ordinary routing editors can omit it", () => {
  const html = appRouteOptions("block");
  expect(html).toContain('value="block" selected');
  expect(appRouteAvailability("block")).toContain("новых соединений");
  expect(
    filterAppRules([{ id: "deny", processName: "browser", path: "block", enabled: true }], {
      ...all,
      path: "block",
    }),
  ).toHaveLength(1);
});
