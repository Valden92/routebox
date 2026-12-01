import { api, type GeoIPPolicy, type GeoIPDatabase, type GeoIPResult, type RoutePath } from "./api";
import type { EventRetentionModal } from "./events-retention";
import { escapeHtml } from "./ui-labels";

const paths: { key: RoutePath; title: string }[] = [
  { key: "direct", title: "Без VPN" },
  { key: "work", title: "Системный VPN" },
  { key: "personal", title: "Личный VPN" },
];
export function geoIPLabel(result?: GeoIPResult): string {
  if (!result) return "";
  const country = result.countries?.join(", ") || "страна неизвестна";
  const date = new Date(result.checkedAt);
  return `GeoIP: ${country}${result.complete ? "" : " · неполные данные"}${result.release ? ` · DB-IP ${result.release}` : ""}${Number.isNaN(date.getTime()) ? "" : ` · ${date.toLocaleString("ru-RU")}`}${result.reason ? ` · ${result.reason}` : ""}`;
}
export function geoPolicyFromForm(form: HTMLElement): GeoIPPolicy {
  return {
    enabled: form.querySelector<HTMLInputElement>("[data-geo-enabled]")!.checked,
    rules: [...form.querySelectorAll<HTMLElement>("[data-geo-row]")].map((row) => {
      const kind = row.querySelector<HTMLSelectElement>("[data-geo-kind]")!.value;
      return {
        [kind]: row.querySelector<HTMLInputElement>("[data-geo-value]")!.value.trim(),
        preferred: row.querySelector<HTMLSelectElement>("[data-geo-preferred]")!.value as
          RoutePath | "",
        forbidden: [...row.querySelectorAll<HTMLInputElement>("[data-geo-forbidden]:checked")].map(
          (input) => input.value as RoutePath,
        ),
      };
    }),
  };
}
export function geoConfirmationHTML(): string {
  return '<p>Сохранятся только настройки для дальнейшего автоматического запоминания и выбора новых маршрутов. Существующие правила, их маршруты и включённость не изменятся.</p><p class="muted">Проверка старых правил и восстановление отключённых выполняются отдельными кнопками с отдельным подтверждением.</p>';
}
export function geoReviewConfirmationHTML(
  operation: "apply" | "restore",
  count: number,
  unresolved: number,
  examples: string[],
): string {
  return `<p>${operation === "restore" ? "Будут включены только автоматические правила, помеченные как отключённые GeoIP, без совпадающего запрета сохранённой политики" : "Будут отключены только автоматические правила с подтверждённым совпадением страны или зоны"}: <strong>${count}</strong>.</p><p>${examples.map(escapeHtml).join(", ")}${count > examples.length ? "…" : ""}</p><p>Страна неизвестна или определена неполностью у ${unresolved} записей. Неизвестная страна не совпадает ни с одним условием страны; учитываются только подтверждённые совпадения.</p><p class="muted">Ручные правила сохранятся. Отключённые вручную правила и записи без достоверной причины отключения не восстанавливаются. Уже открытые соединения сохраняются.</p>`;
}

export class GeoIPSettingsView {
  private policy: GeoIPPolicy = { enabled: false, rules: [] };
  private busy = false;
  constructor(
    private readonly root: HTMLElement,
    private readonly modal: EventRetentionModal,
    private readonly notify: (message: string, error?: boolean) => void,
    private readonly changed: () => Promise<unknown>,
    private readonly request: typeof api = api,
  ) {
    root.innerHTML = `<summary>География автоматических правил</summary><div class="rules-section-body geoip-body">
    <p class="muted">Сохранение географической политики не меняет существующие правила.</p>
    <p class="muted">GeoIP — страна IP-адресов сайта, она может отличаться от страны владельца и зоны .ru. Запрет важнее предпочтения. Неизвестная страна не совпадает с условиями стран; предпочтение выбирается только среди доступных разрешённых путей.</p>
    <p id="geoip-database" class="muted" role="status">Читаем состояние базы…</p>
    <p class="muted"><a href="https://db-ip.com" target="_blank" rel="noopener noreferrer">IP Geolocation by DB-IP</a> · Country Lite, CC BY 4.0. База обновляется только по кнопке; сайты в DB-IP не отправляются. Используется обычное DNS-разрешение. База старше 93 дней считается устаревшей.</p>
    <button type="button" class="secondary small" data-geo-download>Обновить базу стран</button>
    <form data-geo-form><label class="check-label"><input type="checkbox" data-geo-enabled disabled> Ограничивать автоматические правила по географии</label>
    <div data-geo-rows></div><div class="geoip-actions"><button type="button" class="secondary small" data-geo-add disabled>Добавить условие</button><button type="submit" data-geo-save disabled>Предпросмотр и сохранение</button></div></form>
    <div class="geoip-actions"><button type="button" class="secondary small" data-geo-review="apply" disabled>Проверить существующие правила</button><button type="button" class="secondary small" data-geo-review="restore" disabled>Восстановить отключённые GeoIP</button></div><p data-geo-error class="err hidden" role="alert"></p></div>`;
    root
      .querySelector("[data-geo-add]")!
      .addEventListener("click", () => this.addRow({ country: "RU", forbidden: ["personal"] }));
    root
      .querySelector("[data-geo-download]")!
      .addEventListener("click", () => void this.download());
    root.querySelector("form")!.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.save();
    });
    root
      .querySelectorAll<HTMLButtonElement>("[data-geo-review]")
      .forEach((button) =>
        button.addEventListener(
          "click",
          () => void this.review(button.dataset.geoReview as "apply" | "restore"),
        ),
      );
    void this.load();
  }
  async load() {
    try {
      const result = await this.request<{ policy: GeoIPPolicy; database: GeoIPDatabase }>(
        "/api/geoip",
      );
      this.policy = result.policy;
      this.database(result.database);
      this.root.querySelector<HTMLInputElement>("[data-geo-enabled]")!.checked =
        this.policy.enabled;
      this.root.querySelector("[data-geo-rows]")!.replaceChildren();
      for (const rule of this.policy.rules ?? []) this.addRow(rule);
      this.error("");
      this.setBusy(false);
    } catch (error) {
      this.error(error instanceof Error ? error.message : "Не удалось загрузить GeoIP");
    }
  }
  private database(info: GeoIPDatabase) {
    this.root.querySelector("#geoip-database")!.textContent = info.ready
      ? `База стран: ${info.provider} · ${info.release}`
      : `База стран: ${info.reason || "не установлена"}. Условия стран не применяются без определения страны.`;
  }
  private error(message: string) {
    const box = this.root.querySelector<HTMLElement>("[data-geo-error]")!;
    box.textContent = message;
    box.classList.toggle("hidden", !message);
  }
  private setBusy(busy: boolean) {
    this.busy = busy;
    this.root
      .querySelectorAll<HTMLButtonElement | HTMLInputElement | HTMLSelectElement>(
        "button,input,select",
      )
      .forEach((control) => (control.disabled = busy));
    this.root.querySelector("form")!.setAttribute("aria-busy", String(busy));
  }
  private addRow(rule: GeoIPPolicy["rules"][number]) {
    const row = document.createElement("div");
    row.className = "geoip-policy-row";
    row.dataset.geoRow = "";
    row.innerHTML = `<label>Признак<select data-geo-kind><option value="country" ${rule.zone ? "" : "selected"}>Страна IP</option><option value="zone" ${rule.zone ? "selected" : ""}>Доменная зона</option></select></label>
    <label>Страна / зона<input data-geo-value value="${escapeHtml(rule.country || rule.zone || "")}" placeholder="RU или ru / рф" required maxlength="63"></label>
    <label>Предпочтительно<select data-geo-preferred><option value="">Обычный порядок</option>${paths.map((path) => `<option value="${path.key}" ${path.key === rule.preferred ? "selected" : ""}>${path.title}</option>`).join("")}</select></label>
    <fieldset><legend>Никогда не запоминать</legend>${paths.map((path) => `<label class="check-label"><input type="checkbox" data-geo-forbidden value="${path.key}" ${rule.forbidden?.includes(path.key) ? "checked" : ""}> ${path.title}</label>`).join("")}</fieldset>
    <button type="button" class="secondary small" aria-label="Удалить условие">×</button>`;
    row.querySelector("button")!.addEventListener("click", () => row.remove());
    this.root.querySelector("[data-geo-rows]")!.append(row);
  }
  private confirm(title: string, html: string, button: string): Promise<boolean> {
    return new Promise((resolve) => {
      let confirmed = false;
      this.modal.open(
        title,
        `${html}<div class="rules-clear-actions"><button id="geo-cancel" class="secondary">Отмена</button><button id="geo-confirm">${button}</button></div>`,
        () => resolve(confirmed),
      );
      document.querySelector("#geo-cancel")!.addEventListener("click", this.modal.close);
      document.querySelector("#geo-confirm")!.addEventListener("click", () => {
        confirmed = true;
        this.modal.close();
      });
      document.querySelector<HTMLButtonElement>("#geo-cancel")!.focus();
    });
  }
  private async download() {
    if (this.busy) return;
    this.setBusy(true);
    try {
      if (
        !(await this.confirm(
          "Обновить базу стран?",
          "<p>Приложение скачает публичную базу DB-IP Country Lite по HTTPS (до 16 МиБ). Список сайтов не передаётся. Прежняя база сохраняется при ошибке; правила и VPN не переприменяются.</p>",
          "Скачать базу",
        ))
      )
        return;
      this.root.querySelector("#geoip-database")!.textContent = "Скачиваем и проверяем базу стран…";
      this.database(
        await this.request<GeoIPDatabase>("/api/geoip/database", {
          method: "POST",
          body: JSON.stringify({ confirm: true }),
        }),
      );
      this.error("");
      this.notify("База стран обновлена");
    } catch (error) {
      this.error(error instanceof Error ? error.message : "Не удалось обновить базу стран");
    } finally {
      this.setBusy(false);
    }
  }
  private async review(operation: "apply" | "restore") {
    if (this.busy) return;
    this.setBusy(true);
    try {
      this.error("");
      const preview = await this.request<{
        token: string;
        count: number;
        unresolved: number;
        examples: string[];
      }>("/api/geoip/review", { method: "POST", body: JSON.stringify({ operation }) });
      if (!preview.count) {
        this.notify(
          `Подходящих правил нет. Страна неизвестна или определена неполностью: ${preview.unresolved}. Правила не изменены.`,
        );
        return;
      }
      if (
        !(await this.confirm(
          operation === "restore"
            ? "Восстановить отключённые GeoIP правила?"
            : "Применить географию к существующим правилам?",
          geoReviewConfirmationHTML(operation, preview.count, preview.unresolved, preview.examples),
          operation === "restore" ? "Восстановить" : "Отключить выбранные",
        ))
      )
        return;
      const result = await this.request<{ changed: number }>("/api/geoip/review/apply", {
        method: "POST",
        body: JSON.stringify({ token: preview.token, confirm: true }),
      });
      this.notify(
        `${operation === "restore" ? "Восстановлено" : "Отключено"} правил: ${result.changed}`,
      );
      await this.changed();
    } catch (error) {
      this.error(
        error instanceof Error ? error.message : "Не удалось изменить существующие правила",
      );
    } finally {
      this.setBusy(false);
    }
  }
  private async save() {
    if (this.busy) return;
    const policy = geoPolicyFromForm(this.root);
    this.setBusy(true);
    try {
      const preview = await this.request<{
        token: string;
        disabledIds: string[];
        examples: string[];
      }>("/api/geoip/preview", { method: "POST", body: JSON.stringify(policy) });
      if (
        !(await this.confirm(
          "Сохранить географическую политику?",
          geoConfirmationHTML(),
          "Сохранить",
        ))
      )
        return;
      await this.request("/api/geoip", {
        method: "PUT",
        body: JSON.stringify({ policy, token: preview.token, confirm: true }),
      });
      this.policy = policy;
      this.error("");
      this.notify("Географическая политика сохранена");
      await this.changed();
    } catch (error) {
      this.error(error instanceof Error ? error.message : "Не удалось сохранить политику");
    } finally {
      this.setBusy(false);
    }
  }
}
