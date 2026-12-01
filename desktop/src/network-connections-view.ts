import { ConnectionRuleControls } from "./connection-controls";
import type { EventRetentionModal } from "./events-retention";
import { api, type NetworkApp, type RoutePath } from "./api";
import { appRouteOptions, appRouteAvailability, appRuleRoutes } from "./app-rules";
import {
  activityKey,
  activityStatus,
  activitySummary,
  socketActivityText,
} from "./connection-activity";
import { escapeHtml } from "./ui-labels";
import { connectionSignals, connectionRiskMarkup, suspiciousApps } from "./connection-risk";
import { maintenanceInfo, observationKey } from "./connection-observation";
import {
  addressMeaning,
  connectionCounts,
  connectionMeaning,
  serviceHint,
} from "./connection-details";
import {
  ConnectionsController,
  filterNetworkApps,
  networkAppName,
  type ConnectionsState,
  type ConnectionFilters,
} from "./network-connections";

export class NetworkConnectionsView {
  private readonly controller: ConnectionsController;
  private readonly controls: ConnectionRuleControls;
  private state: ConnectionsState = {
    apps: null,
    pending: false,
    receivedAt: null,
    error: "",
    activity: null,
    measurement: null,
    notice: "",
  };
  private readonly expanded = new Set<number>();
  private readonly pendingRules = new Set<string>();
  private filtered = false;
  private readonly openEditors = new Set<string>();
  private readonly savedRules = new Map<string, RoutePath>();
  private readonly selectedRoutes = new Map<string, RoutePath>();
  private readonly openObservations = new Set<string>();

  constructor(
    private readonly root: HTMLElement,
    private readonly notify: (message: string, error?: boolean) => void,
    private readonly onRuleChanged: () => Promise<unknown>,
    modal: EventRetentionModal,
    scan = (signal?: AbortSignal) => api<NetworkApp[]>("/api/apps", { signal }),
    private readonly saveRoute = (name: string, path: RoutePath) =>
      api("/api/rules", {
        method: "POST",
        body: JSON.stringify({ processName: name, path }),
      }),
  ) {
    this.controls = new ConnectionRuleControls(modal, notify, onRuleChanged, () => this.render());
    this.controller = new ConnectionsController(
      async (signal) => {
        const [apps] = await Promise.all([scan(signal), this.controls.refresh()]);
        return apps;
      },
      (state) => {
        this.state = state;
        this.render();
      },
    );
    this.root
      .querySelector<HTMLButtonElement>("#btn-scan-apps")!
      .addEventListener("click", () => void this.controller.refresh());
    this.root
      .querySelector<HTMLButtonElement>("#btn-measure-connections")!
      .addEventListener(
        "click",
        () =>
          void this.controller.measure(
            Number(
              this.root.querySelector<HTMLSelectElement>("#connections-measure-window")!.value,
            ),
          ),
      );
    this.root
      .querySelector<HTMLButtonElement>("#btn-cancel-measure")!
      .addEventListener("click", () => this.controller.cancelMeasurement());
    new MutationObserver(() => {
      if (!this.root.classList.contains("active")) this.controller.cancelMeasurement();
      else void this.controls.refresh();
    }).observe(this.root, { attributes: true, attributeFilter: ["class"] });
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) this.controller.cancelMeasurement();
    });
    this.root
      .querySelector<HTMLInputElement>("#connections-search")!
      .addEventListener("input", () => this.render());
    this.root
      .querySelector<HTMLSelectElement>("#connections-protocol")!
      .addEventListener("change", () => this.render());
    this.root
      .querySelector<HTMLSelectElement>("#connections-kind")!
      .addEventListener("change", () => this.render());
    this.root
      .querySelector<HTMLInputElement>("#connections-risk-only")!
      .addEventListener("change", () => this.render());
  }

  private render() {
    const list = this.root.querySelector<HTMLElement>("#apps-list")!;
    for (const details of list.querySelectorAll<HTMLDetailsElement>("[data-observation-key]")) {
      const key = details.dataset.observationKey!;
      if (details.open) this.openObservations.add(key);
      else this.openObservations.delete(key);
    }
    const currentKeys = new Set(
      this.state.apps?.flatMap((app) => app.sockets?.map(observationKey) ?? []) ?? [],
    );
    for (const key of this.openObservations)
      if (!currentKeys.has(key)) this.openObservations.delete(key);
    for (const editor of list.querySelectorAll<HTMLDetailsElement>("[data-route-editor]")) {
      const name = editor.dataset.routeEditor!;
      if (editor.open) this.openEditors.add(name);
      else this.openEditors.delete(name);
    }
    if (!this.filtered) {
      for (const details of list.querySelectorAll<HTMLDetailsElement>(
        "details[data-process-pid]",
      )) {
        const pid = Number(details.dataset.processPid);
        if (details.open) this.expanded.add(pid);
        else this.expanded.delete(pid);
      }
    }
    const filters: ConnectionFilters = {
      query: this.root.querySelector<HTMLInputElement>("#connections-search")!.value,
      protocol: this.root.querySelector<HTMLSelectElement>("#connections-protocol")!
        .value as ConnectionFilters["protocol"],
      kind: this.root.querySelector<HTMLSelectElement>("#connections-kind")!
        .value as ConnectionFilters["kind"],
    };
    const riskOnly = this.root.querySelector<HTMLInputElement>("#connections-risk-only")!.checked;
    this.filtered = Boolean(
      filters.query.trim() || filters.protocol !== "all" || filters.kind !== "all" || riskOnly,
    );
    const state = this.state;
    const button = this.root.querySelector<HTMLButtonElement>("#btn-scan-apps")!;
    button.disabled = state.pending;
    button.textContent = state.pending && !state.measurement ? "Сканирование…" : "Обновить снимок";
    button.setAttribute("aria-busy", String(state.pending));
    const measure = this.root.querySelector<HTMLButtonElement>("#btn-measure-connections")!;
    measure.disabled = state.pending;
    measure.setAttribute("aria-busy", String(Boolean(state.measurement)));
    this.root.querySelector<HTMLSelectElement>("#connections-measure-window")!.disabled =
      state.pending;
    this.root
      .querySelector<HTMLButtonElement>("#btn-cancel-measure")!
      .classList.toggle("hidden", !state.measurement);
    this.root.querySelector<HTMLElement>("#connections-measure-status")!.textContent =
      activityStatus(state);
    const error = this.root.querySelector<HTMLElement>("#connections-error")!;
    error.textContent = state.error
      ? `${state.error}${state.apps ? ". Показан предыдущий снимок." : ""}`
      : "";
    error.classList.toggle("hidden", !state.error);
    const status = this.root.querySelector<HTMLElement>("#connections-status")!;
    status.textContent = state.receivedAt
      ? `Снимок получен: ${state.receivedAt.toLocaleTimeString("ru-RU")}`
      : state.measurement
        ? "Результат появится после завершения замера"
        : "Нажмите «Обновить снимок»";
    if (state.apps === null) return;
    const matching = filterNetworkApps(state.apps, filters);
    const apps = riskOnly ? suspiciousApps(matching, state.activity) : matching;
    status.textContent += ` · Показано групп: ${apps.length} из ${state.apps.length}`;
    this.controls.beginRender();
    list.innerHTML = apps.length
      ? apps.map((app) => this.appMarkup(app)).join("")
      : `<p class="muted">${state.apps.length ? "По заданным фильтрам сокетов нет." : "TCP/UDP-сокеты не найдены."}</p>`;
    this.controls.bind(list);
    list.querySelectorAll<HTMLButtonElement>("[data-route-process]").forEach((button) => {
      button.addEventListener("click", async () => {
        const name = button.dataset.routeProcess!;
        if (this.pendingRules.has(name)) return;
        const path = this.selectedRoutes.get(name) ?? "personal";
        this.pendingRules.add(name);
        this.render();
        try {
          await this.saveRoute(name, path);
          this.savedRules.set(name, path);
          await this.onRuleChanged();
          this.notify(
            `Правило для «${name}» сохранено: ${appRuleRoutes.find((route) => route.key === path)!.title}. Управление: «Правила» → «Правила приложений».`,
          );
        } catch (error) {
          this.notify(
            error instanceof Error ? error.message : "Не удалось сохранить правило приложения",
            true,
          );
        } finally {
          this.pendingRules.delete(name);
          this.render();
        }
      });
    });
    list.querySelectorAll<HTMLSelectElement>("[data-route-choice]").forEach((select) => {
      select.addEventListener("change", () => {
        if (appRuleRoutes.some((route) => route.key === select.value)) {
          this.selectedRoutes.set(select.dataset.routeChoice!, select.value as RoutePath);
          this.render();
        }
      });
    });
  }

  private appMarkup(app: NetworkApp): string {
    const sockets = app.sockets;
    const signals = sockets?.map((socket) =>
      connectionSignals(app, socket, this.state.activity?.sockets.get(activityKey(app, socket))),
    );
    const suspiciousCount = signals?.filter((items) => items.length).length ?? 0;
    const count = sockets
      ? connectionCounts(sockets) +
        (sockets.length !== app.connections
          ? ` · Показано ${sockets.length} из ${app.connections}`
          : "")
      : `TCP-соединения: ${app.connections}`;
    const rows =
      sockets
        ?.map((socket, index) => {
          const meaning = connectionMeaning(socket);
          const hint = serviceHint(socket);
          const key = observationKey(socket);
          const support = maintenanceInfo(socket);
          const observation = `<details class="connection-observation connection-route-editor" data-observation-key="${escapeHtml(key)}" ${this.openObservations.has(key) ? "open" : ""}>
            <summary>ОС: ${escapeHtml(support.label)}</summary>
            <div class="connection-observation-body"><p>${escapeHtml(support.reason)}</p></div>
          </details>`;
          return `<li class="connection-row">
        <div class="connection-explanation">
          <div class="connection-heading"><strong>${escapeHtml(meaning.title)}</strong><span class="muted">${escapeHtml(socket.protocol.toUpperCase())} · ${escapeHtml(socket.state)}</span></div>
          ${socket.domain ? `<div class="connection-domain">Узел: <strong>${escapeHtml(socket.domain)}</strong></div>` : meaning.kind !== "ports" ? '<div class="connection-domain muted">Имя узла не определено</div>' : ""}
          <p>${escapeHtml(meaning.description)}</p>
          ${connectionRiskMarkup(signals![index])}
          ${observation}
          ${socket.domain ? this.controls.domainMarkup(socket.domain) : ""}
          ${hint ? `<p class="muted connection-service">${escapeHtml(hint)}</p>` : ""}
          ${this.state.activity && meaning.kind === "connections" ? `<p class="connection-activity">${escapeHtml(socketActivityText(this.state.activity.sockets.get(activityKey(app, socket))))}</p>` : ""}
        </div>
        <div class="connection-endpoints">
          <div class="connection-address"><span class="muted">На этом компьютере</span><code>${escapeHtml(socket.localAddress)}</code><small>${escapeHtml(addressMeaning(socket.localAddress, true))}</small></div>
          <div class="connection-address"><span class="muted">${meaning.kind === "ports" ? "Удалённый адрес ещё не выбран" : "Удалённый узел"}</span><code>${escapeHtml(socket.remoteAddress)}</code><small>${escapeHtml(addressMeaning(socket.remoteAddress, false))}</small></div>
        </div>
      </li>`;
        })
        .join("") ?? "";
    const ruleEditor =
      app.pid > 0 && app.processName
        ? `<details class="connection-route-editor" data-route-editor="${escapeHtml(app.processName)}" ${this.openEditors.has(app.processName) ? "open" : ""}>
      <summary>Создать или обновить правило приложения</summary>
      <div class="connection-route-review">
        <p>Выбранный маршрут — для новых соединений всех процессов с именем <strong>${escapeHtml(app.processName)}</strong>, включая другие PID. Доменные правила и запреты имеют приоритет; уже открытые соединения сохранят прежний маршрут. Сохранение обновит правило по этому имени, если оно уже существует, и включит его.</p>
        <div class="connection-route-actions"><label>Маршрут <select data-route-choice="${escapeHtml(app.processName)}" ${this.pendingRules.has(app.processName) ? "disabled" : ""}>${appRouteOptions(this.selectedRoutes.get(app.processName) ?? "personal", false)}</select></label>
        <button class="secondary small" data-route-process="${escapeHtml(app.processName)}" ${this.pendingRules.has(app.processName) ? "disabled" : ""}>${this.pendingRules.has(app.processName) ? "Сохранение…" : "Сохранить правило"}</button></div>
        <p class="connection-route-availability muted">${appRouteAvailability(this.selectedRoutes.get(app.processName) ?? "personal")} Редактирование и удаление: «Правила» → «Правила приложений».</p>
        ${this.savedRules.has(app.processName) ? `<span class="muted" role="status">Сохранено в этом сеансе: ${appRuleRoutes.find((route) => route.key === this.savedRules.get(app.processName))!.title}</span>` : ""}
      </div>
    </details>`
        : "";
    return `<details class="connection-app" data-process-pid="${app.pid}" ${this.filtered || this.expanded.has(app.pid) ? "open" : ""}>
      <summary><span class="connection-name">${escapeHtml(networkAppName(app))}</span><span class="muted">${app.pid > 0 ? `PID ${app.pid}` : "Владелец недоступен"}</span>${suspiciousCount ? `<span class="connection-risk-badge">Подозрительные: ${suspiciousCount}</span>` : ""}<span class="connection-count">${count}</span></summary>
      <div class="connection-body">
        ${this.state.activity ? `<p class="connection-activity-summary">${escapeHtml(activitySummary(app, this.state.activity))}</p>` : ""}
        <div class="connection-process"><span class="muted">Файл программы</span><code>${escapeHtml(app.execPath || "Путь процесса недоступен")}</code></div>
        ${ruleEditor}
        ${app.pid > 0 ? this.controls.appMarkup(app.processName) : ""}
        ${sockets ? `<ul class="connection-sockets">${rows}</ul>` : '<p class="muted">Подробности сокетов недоступны. Перезапустите приложение через make dev.</p>'}
      </div>
    </details>`;
  }
}
