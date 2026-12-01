import { expect, it } from "vitest";
import { RulesGroupsView } from "./rules-groups-view";

it("does not let the previous application toggle overwrite imported disclosure preferences", () => {
  let saved = JSON.stringify({ version: 1, open: { apps: false, manual: false } });
  const storage = {
    getItem: () => saved,
    setItem: (_key: string, value: string) => {
      saved = value;
    },
  };
  const root = { innerHTML: "", querySelectorAll: () => [] } as unknown as HTMLElement;
  class Section extends EventTarget {
    dataset = { ruleGroup: "apps" };
    open = false;
  }
  const section = new Section();
  const before = new RulesGroupsView(
    root,
    storage,
    undefined,
    section as unknown as HTMLDetailsElement,
  );
  expect(section.open).toBe(false);
  saved = JSON.stringify({ version: 1, open: { apps: true, manual: true } });
  before.dispose();
  const after = new RulesGroupsView(
    root,
    storage,
    undefined,
    section as unknown as HTMLDetailsElement,
  );
  expect(section.open).toBe(true);
  section.dispatchEvent(new Event("toggle"));
  expect(JSON.parse(saved).open).toEqual({ apps: true, manual: true });
  section.open = false;
  section.dispatchEvent(new Event("toggle"));
  expect(JSON.parse(saved).open).toEqual({ apps: false, manual: true });
  after.dispose();
});
