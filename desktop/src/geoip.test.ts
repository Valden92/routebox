import { describe, expect, it } from "vitest";
import {
  geoConfirmationHTML,
  geoReviewConfirmationHTML,
  geoIPLabel,
  geoPolicyFromForm,
} from "./geoip";

describe("geographic policy UI", () => {
  it("explains known, mixed and unknown countries with source and time", () => {
    expect(geoIPLabel()).toBe("");
    expect(
      geoIPLabel({
        countries: ["RU", "US"],
        addresses: [],
        complete: true,
        release: "2026-12",
        checkedAt: "2026-12-01T10:00:00Z",
      }),
    ).toContain("RU, US · DB-IP 2026-12");
    expect(
      geoIPLabel({
        countries: [],
        addresses: [],
        complete: false,
        checkedAt: "invalid",
        reason: "База не установлена",
      }),
    ).toContain("страна неизвестна · неполные данные");
    expect(
      geoIPLabel({ countries: [], addresses: [], complete: false, checkedAt: "invalid" }),
    ).not.toContain("Invalid Date");
  });
  it("separates saving settings from explicit review of existing rules", () => {
    expect(geoConfirmationHTML()).toContain(
      "Существующие правила, их маршруты и включённость не изменятся",
    );
    const text = geoReviewConfirmationHTML("apply", 11, 3, ["<img src=x>"]);
    expect(text).toContain("<strong>11</strong>");
    expect(text).toContain("&lt;img");
    expect(text).not.toContain("<img");
    expect(text).toContain("…");
    expect(text).toContain("подтверждённым совпадением");
    expect(geoReviewConfirmationHTML("restore", 2, 0, [])).toContain("Отключённые вручную");
  });
  it("keeps countries and zones separate while reading the form", () => {
    const row = (kind: string, value: string, preferred: string, forbidden: string[]) => ({
      querySelector: (selector: string) => ({
        value:
          selector === "[data-geo-kind]"
            ? kind
            : selector === "[data-geo-value]"
              ? value
              : preferred,
      }),
      querySelectorAll: () => forbidden.map((value) => ({ value })),
    });
    const form = {
      querySelector: () => ({ checked: true }),
      querySelectorAll: () => [
        row("country", " RU ", "", ["personal"]),
        row("zone", "рф", "direct", ["work"]),
      ],
    } as unknown as HTMLElement;
    expect(geoPolicyFromForm(form)).toEqual({
      enabled: true,
      rules: [
        { country: "RU", preferred: "", forbidden: ["personal"] },
        { zone: "рф", preferred: "direct", forbidden: ["work"] },
      ],
    });
  });
});
