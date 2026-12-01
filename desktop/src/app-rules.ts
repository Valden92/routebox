import type { AppRule, RuleAction } from "./api";
import type { RulesFilters } from "./rules-groups";
import { escapeHtml } from "./ui-labels";

export const appRuleRoutes: { key: RuleAction; title: string }[] = [
  { key: "personal", title: "Личный VPN" },
  { key: "direct", title: "Без VPN" },
  { key: "work", title: "Системный VPN" },
  { key: "block", title: "Запрет" },
];

export function appRouteOptions(selected: RuleAction, allowBlock = true): string {
  return appRuleRoutes
    .filter((route) => allowBlock || route.key !== "block")
    .map(
      ({ key, title }) =>
        `<option value="${key}"${selected === key ? " selected" : ""}>${title}</option>`,
    )
    .join("");
}

export function appRouteAvailability(path: RuleAction): string {
  return {
    direct: "Маршрут напрямую через обычную сеть.",
    block:
      "Запрет новых соединений приложения через Router BOX. Уже открытые соединения сохраняются.",
    work: "Системный VPN должен быть подключён средствами ОС.",
    personal: "Личный VPN должен быть включён и доступен.",
  }[path];
}

export function filterAppRules(rules: AppRule[], filters: RulesFilters): AppRule[] {
  const query = filters.query.trim().toLowerCase();
  return rules.filter(
    (rule) =>
      (!query || `${rule.processName}\n${rule.execPath ?? ""}`.toLowerCase().includes(query)) &&
      (filters.path === "all" || rule.path === filters.path) &&
      (filters.enabled === "all" || rule.enabled === (filters.enabled === "enabled")),
  );
}

export function appRulesMarkup(rules: AppRule[]): string {
  return rules
    .map((rule) => {
      const id = escapeHtml(rule.id);
      const name = escapeHtml(rule.processName || rule.execPath || "Приложение");
      return `<li class="rule-row app-rule-row${rule.enabled ? "" : " is-disabled"}">
      <div class="rule-main"><strong>${name}</strong><small>${rule.execPath ? `Файл: ${escapeHtml(rule.execPath)}` : "Все процессы с этим именем, включая другие PID"}</small></div>
      <select data-app-rule-path="${id}" aria-label="Маршрут для ${name}">${appRouteOptions(rule.path)}</select>
      <label class="check-label small"><input type="checkbox" data-app-rule-enabled="${id}" ${rule.enabled ? "checked" : ""} /> Вкл</label>
      <button data-del="${id}" class="secondary small" aria-label="Удалить правило ${name}" title="Удалить правило">×</button>
    </li>`;
    })
    .join("");
}
