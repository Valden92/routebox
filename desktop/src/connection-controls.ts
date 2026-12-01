import { api, type AppRule, type DomainRule, type RulesResponse } from "./api";
import type { EventRetentionModal } from "./events-retention";
import { escapeHtml } from "./ui-labels";

export type DenyKind = "domain" | "app";
export interface DenySnapshot {
  id: string;
  target: string;
  path: "block";
  enabled: true;
  execPath?: string;
}
export interface DenyCommand {
  kind: DenyKind;
  target: string;
  operation: "block" | "disable";
  expected?: DenySnapshot;
}
export function domainDenies(rules: DomainRule[], host: string): DomainRule[] {
  const name = host.toLowerCase().replace(/\.$/, "");
  return rules.filter(
    (rule) =>
      rule.enabled &&
      rule.path === "block" &&
      (rule.pattern.toLowerCase() === name ||
        (rule.pattern.startsWith("*.") &&
          (name === rule.pattern.slice(2).toLowerCase() ||
            name.endsWith(rule.pattern.slice(1).toLowerCase())))),
  );
}
export function appDenies(rules: AppRule[], name: string): AppRule[] {
  return rules.filter((rule) => rule.enabled && rule.path === "block" && rule.processName === name);
}
export function denyReview(command: DenyCommand): { title: string; html: string; button: string } {
  const target = escapeHtml(command.expected?.target ?? command.target);
  const disabling = command.operation === "disable";
  const scope =
    command.kind === "app"
      ? `Все процессы с именем <strong>${target}</strong>, включая другие PID.`
      : command.expected?.target.startsWith("*.")
        ? `Домен и все поддомены правила <strong>${target}</strong>. Отключение затронет всю эту группу сайтов.`
        : `Точный домен <strong>${target}</strong> во всех приложениях.`;
  return {
    title: disabling ? "Отключить выбранный запрет?" : "Запретить новые соединения?",
    button: disabling ? "Отключить запрет" : "Добавить запрет",
    html: `<p>${scope}</p><p>${disabling ? "После отключения маршрут выберут остальные правила. Другие запреты продолжат действовать." : "Запрет важнее разрешающих правил. Прежние правила маршрутизации сохранятся."}</p><p class="muted">Только новые соединения через Router BOX. Уже открытые соединения не закрываются; трафик вне Router BOX этим правилом не управляется.</p>`,
  };
}
export function confirmDeny(command: DenyCommand, modal: EventRetentionModal): Promise<boolean> {
  const review = denyReview(command);
  return new Promise((resolve) => {
    let yes = false;
    const focus = document.activeElement;
    modal.open(
      review.title,
      `${review.html}<div class="rules-clear-actions"><button id="connection-deny-cancel" class="secondary">Отмена</button><button id="connection-deny-confirm" class="secondary ${command.operation === "block" ? "btn-danger" : ""}">${review.button}</button></div>`,
      () => {
        resolve(yes);
        if (focus instanceof HTMLElement && focus.isConnected) focus.focus();
      },
    );
    document
      .querySelector<HTMLButtonElement>("#connection-deny-cancel")!
      .addEventListener("click", modal.close);
    document
      .querySelector<HTMLButtonElement>("#connection-deny-confirm")!
      .addEventListener("click", () => {
        yes = true;
        modal.close();
      });
    document.querySelector<HTMLButtonElement>("#connection-deny-cancel")!.focus();
  });
}

export class ConnectionRuleControls {
  private rules: RulesResponse | null = null;
  private busy = false;
  private revision = 0;
  private commands = new Map<string, DenyCommand>();
  private serial = 0;
  constructor(
    private readonly modal: EventRetentionModal,
    private readonly notify: (message: string, error?: boolean) => void,
    private readonly refreshUI: () => Promise<unknown>,
    private readonly render: () => void,
    private readonly request: typeof api = api,
  ) {}
  async refresh() {
    const revision = ++this.revision;
    try {
      const rules = await this.request<RulesResponse>("/api/rules");
      if (revision === this.revision) this.rules = rules;
    } catch {
      if (revision === this.revision) this.rules = null;
    }
    if (revision === this.revision) this.render();
  }
  beginRender() {
    this.commands.clear();
    this.serial = 0;
  }
  private button(command: DenyCommand, label: string): string {
    const key = String(++this.serial);
    this.commands.set(key, command);
    return `<button type="button" class="secondary small" data-connection-deny="${key}" ${this.busy || !this.rules ? "disabled" : ""}>${escapeHtml(label)}</button>`;
  }
  domainMarkup(domain: string): string {
    if (!domain) return "";
    const denies = domainDenies(this.rules?.domains ?? [], domain);
    return `<div class="connection-deny-actions">${denies.length ? denies.map((rule) => `<div><span class="badge badge-err">Сохранён запрет: ${escapeHtml(rule.pattern)}</span><small class="muted">Правила → ${rule.source === "auto" ? "Автоматические" : "Ручные"} правила</small>${this.button({ kind: "domain", target: domain, operation: "disable", expected: { id: rule.id, target: rule.pattern, path: "block", enabled: true } }, "Отключить этот запрет")}</div>`).join("") : this.button({ kind: "domain", target: domain, operation: "block" }, "Запретить домен…")}${!this.rules ? '<span class="muted">Правила недоступны. Обновите снимок.</span>' : ""}</div>`;
  }
  appMarkup(name: string): string {
    if (!name) return "";
    if (["sing-box", "vpn-router-daemon", "vpn-router-daem"].includes(name))
      return '<p class="muted">Запрет сетевого ядра Router BOX недоступен.</p>';
    const denies = appDenies(this.rules?.apps ?? [], name);
    return `<div class="connection-deny-actions">${denies.length ? denies.map((rule) => `<div><span class="badge badge-err">Сохранён запрет приложения</span><small class="muted">Правила → Правила приложений</small>${this.button({ kind: "app", target: name, operation: "disable", expected: { id: rule.id, target: name, path: "block", enabled: true, execPath: rule.execPath } }, "Отключить этот запрет")}</div>`).join("") : this.button({ kind: "app", target: name, operation: "block" }, "Запретить приложение…")}</div>`;
  }
  bind(root: HTMLElement) {
    root.querySelectorAll<HTMLButtonElement>("[data-connection-deny]").forEach((button) => {
      const command = this.commands.get(button.dataset.connectionDeny!);
      button.addEventListener("click", () => {
        if (command) void this.execute(command);
      });
    });
  }
  async execute(command: DenyCommand) {
    if (this.busy || !this.rules) return;
    this.busy = true;
    this.render();
    try {
      if (!(await confirmDeny(command, this.modal))) return;
      await this.request("/api/connection-rules", {
        method: "POST",
        body: JSON.stringify({ ...command, confirm: true }),
      });
      this.notify(
        command.operation === "block"
          ? "Запрет сохранён для новых соединений. Уже открытые соединения остаются."
          : "Выбранный запрет отключён. Остальные правила сохранены.",
      );
      await this.refresh();
      await this.refreshUI();
    } catch (error) {
      this.notify(error instanceof Error ? error.message : "Не удалось изменить запрет", true);
      await this.refresh();
    } finally {
      this.busy = false;
      this.render();
    }
  }
}
