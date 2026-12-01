import { GeoIPSettingsView, geoIPLabel } from "./geoip";
import { DataTransferView } from "./data-transfer-view";
import { EventsView } from "./events-view";
import {
  api,
  ApiError,
  cancelAutoSelectJob,
  type AutoCheckResponse,
  type AutoSelectJobStatus,
  type AutoSelectStartResponse,
  type DomainRule,
  type Node,
  type NodeSortMode,
  type PersonalReadiness,
  type PingResult,
  type RoutePath,
  type RuleAction,
  type RulesResponse,
  type SiteProbe,
  type StatusResponse,
  type Subscription,
} from "./api";
import {
  buildAddSubscriptionBody,
  isRemoteSubscriptionUrl,
  looksLikeOvpn,
  ovpnNeedsAuth,
  type SubImportSource,
} from "./add-subscription";
import {
  classifyQrPayload,
  decodeQrFromBlob,
  imageBlobFromPaste,
  previewQrValue,
  readImageFromClipboard,
} from "./qr-import";
import { formatPing } from "./ping-label";
import { AutoSelectSession } from "./autoselect-session";
import { AutoRoutingController, autoRoutingStatus, autoRoutingTransport } from "./auto-routing";
import { renderConfigurationState } from "./config-state";
import { setupShutdownNotice } from "./desktop-lifecycle";
import {
  groupDomainRules,
  rulesFilterKey,
  type RulesFilters,
  type RuleSection,
} from "./rules-groups";
import { ruleClearSnapshot, showRulesClearConfirmation } from "./rules-clear";
import { RulesGroupsView } from "./rules-groups-view";
import { appRulesMarkup, filterAppRules } from "./app-rules";
import { ModalLifecycle } from "./modal-lifecycle";
import {
  RulesController,
  ruleAdditionMessage,
  ruleMutationError,
  setRuleButtonPending,
} from "./rules-controller";
import { orderNodes, retainPingsForNodes } from "./nodes-sort";
import {
  autoSelectResultToast,
  initialAutoSelectSitesText,
  parseSitesInput,
  renderAutoSelectResult,
  saveAutoSelectSites,
  updateAutoSelectProgress,
} from "./autoselect";
import {
  formatRefreshLabel,
  formatSubscriptionQuota,
  formatAnnounce,
  formatSubscriptionDates,
  formatSubscriptionStatusLine,
  formatSubscriptionType,
  rulesDataSignature,
} from "./rules-util";
import {
  isDaemonApiOutdated,
  personalConnectGate,
  personalStatusFlags,
  personalVpnBusyButtonLabels,
  personalVpnBusyMessage,
  systemVpnConnectingHint,
  systemVpnState,
  type PersonalVpnBusy,
} from "./status-ui";
import { escapeHtml, routerModeHint, routerModeLabel, routerPriorityLabel } from "./ui-labels";
import { saveRule } from "./rule-mutations";
import { NetworkConnectionsView } from "./network-connections-view";

const pathLabels: Record<RuleAction, string> = {
  direct: "Без VPN",
  work: "Системный VPN",
  personal: "Личный VPN",
  block: "Запрет",
};

function el<T extends HTMLElement>(sel: string): T {
  return document.querySelector(sel) as T;
}

function badge(ok: boolean, on: string, off: string) {
  return `<span class="badge ${ok ? "badge-ok" : "badge-err"}">${ok ? on : off}</span>`;
}

function systemVpnBadge(s: StatusResponse["systemVpn"]) {
  const st = systemVpnState(s);
  if (st === "connected") return badge(true, "Подключён", "Отключён");
  if (st === "connecting") {
    return `<span class="badge badge-warn">${systemVpnConnectingHint(s.nmState)}</span>`;
  }
  return badge(false, "Подключён", "Отключён");
}

function switchTab(name: string) {
  document.querySelectorAll(".tab").forEach((t) => {
    t.classList.toggle("active", (t as HTMLButtonElement).dataset.tab === name);
  });
  document.querySelectorAll(".panel").forEach((p) => {
    p.classList.toggle("active", p.id === `tab-${name}`);
  });
}

function showToast(message: string, isError = false) {
  const t = el("#toast");
  t.textContent = message;
  t.className = isError ? "toast err" : "toast";
  t.classList.remove("hidden");
  window.setTimeout(() => t.classList.add("hidden"), 4500);
}

function showPersonalSetupBanner(message: string) {
  const b = el("#personal-setup-banner");
  b.innerHTML = `<strong>Настройка личного VPN</strong>${escapeHtml(message)}`;
  b.classList.remove("hidden");
}

function hidePersonalSetupBanner() {
  el("#personal-setup-banner").classList.add("hidden");
}

const modalLifecycle = new ModalLifecycle();
let activeAutoSelectSession: AutoSelectSession | null = null;

function openModal(title: string, bodyHtml: string, onClose?: () => void) {
  modalLifecycle.replace(onClose);
  el("#modal-title").textContent = title;
  el("#modal-body").innerHTML = bodyHtml;
  const overlay = el("#modal-overlay");
  overlay.classList.add("is-open");
  overlay.setAttribute("aria-hidden", "false");
}

function closeModal() {
  modalLifecycle.close();
  const overlay = el("#modal-overlay");
  overlay.classList.remove("is-open");
  overlay.setAttribute("aria-hidden", "true");
}

function renderProbeModal(report: SiteProbe) {
  const best = report.bestPath ? pathLabels[report.bestPath as RoutePath] : null;
  const summary = report.unavailable
    ? `<p class="probe-summary err">Сайт недоступен ни по одному из проверенных путей.</p>`
    : `<p class="probe-summary">Рекомендуемый путь: <strong>${escapeHtml(best ?? "—")}</strong></p>`;

  const rows = report.results
    .map((r) => {
      const label = pathLabels[r.path];
      let rowClass = "fail";
      let statusText = "Недоступен";
      let meta = "";

      if (r.skipped) {
        rowClass = "skip";
        statusText = "Пропущено";
        meta = r.skipReason ?? "";
      } else if (r.available) {
        rowClass = "ok";
        statusText = "Доступен";
        const parts: string[] = [];
        if (r.latencyMs != null) parts.push(formatPing(r.latencyMs));
        if (r.statusCode) parts.push(`HTTP ${r.statusCode}`);
        meta = parts.join(" · ");
      } else {
        if (r.latencyMs != null) meta = formatPing(r.latencyMs);
        if (r.statusCode) meta += (meta ? " · " : "") + `HTTP ${r.statusCode}`;
        if (r.error) meta += (meta ? " · " : "") + r.error;
      }

      return `<li class="probe-row ${rowClass}">
        <span class="path-name">${escapeHtml(label)}</span>
        <span class="path-status">${escapeHtml(statusText)}</span>
        ${meta ? `<span class="path-meta">${escapeHtml(meta)}</span>` : ""}
      </li>`;
    })
    .join("");

  const ipLine = report.resolvedIp
    ? `<p class="muted" style="margin:0 0 0.75rem">DNS → ${escapeHtml(report.resolvedIp)} · ${escapeHtml(report.url)}</p>`
    : `<p class="muted" style="margin:0 0 0.75rem">${escapeHtml(report.url)}</p>`;

  openModal("Проверка сайта", `${ipLine}${summary}<ul class="probe-list">${rows}</ul>`);
}

function showProbeLoading(url: string) {
  openModal(
    "Проверка сайта",
    `<p class="muted" style="margin:0 0 0.5rem">${escapeHtml(url)}</p>
     <div class="probe-loading">
       <div class="spinner" aria-hidden="true"></div>
       <span>Проверяем direct, системный и личный VPN…</span>
     </div>`,
  );
}

/** Модалка автовыбора: список сайтов → перебор серверов демоном по весу и пингу. */
function openAutoSelectModal(subId: string, subName: string) {
  let session: AutoSelectSession | null = null;
  const sitesSeed = initialAutoSelectSitesText(cachedRulesData?.domains ?? []);
  openModal(
    "Автовыбор сервера",
    `<p class="muted" style="margin:0 0 0.75rem">Подписка «${escapeHtml(subName)}»: сначала серверы с лучшим весом (успех +1 / провал −1), затем по пингу. Можно указать Cursor и др.</p>
     <form id="form-autoselect" class="sub-form">
       <label class="interval-label" style="display:block;margin-bottom:0.75rem">
         Сайты для проверки (по одному в строке, до 5)
         <textarea id="autoselect-sites" rows="4">${escapeHtml(sitesSeed)}</textarea>
       </label>
       <button type="submit" id="btn-autoselect-run">Начать подбор</button>
     </form>
     <div id="autoselect-result"></div>`,
    () => {
      void session?.close().catch((err) => {
        showToast(err instanceof Error ? err.message : "Не удалось остановить подбор", true);
      });
    },
  );
  el("#form-autoselect").addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = el<HTMLButtonElement>("#btn-autoselect-run");
    const sitesText = el<HTMLTextAreaElement>("#autoselect-sites").value;
    const sites = parseSitesInput(sitesText);
    if (!sites.length) {
      showToast("Укажите хотя бы один сайт", true);
      return;
    }
    saveAutoSelectSites(sitesText);
    const run = new AutoSelectSession(activeAutoSelectSession, cancelAutoSelectJob);
    session = run;
    activeAutoSelectSession = run;
    btn.disabled = true;
    const resultBox = el("#autoselect-result");
    resultBox.innerHTML = `
      <div class="probe-loading">
        <div class="spinner" aria-hidden="true"></div>
        <span>Запуск подбора…</span>
      </div>`;
    try {
      const start = await run.start(() =>
        api<AutoSelectStartResponse>(`/api/subscriptions/${subId}/auto-select`, {
          method: "POST",
          body: JSON.stringify({ sites }),
        }),
      );
      if (!start || run.closed) return;
      updateAutoSelectProgress(resultBox, {
        jobId: start.jobId,
        subscriptionId: start.subscriptionId,
        phase: start.phase,
        checked: 0,
        total: start.total,
        attempts: [],
        finished: false,
      });
      const final = await pollAutoSelectJob(subId, start.jobId, resultBox, run.signal);
      if (run.closed) return;
      resultBox.innerHTML = renderAutoSelectResult(final);
      const toast = autoSelectResultToast(final);
      showToast(toast.message, toast.isError);
      await refreshStatus();
      await loadSubscriptions();
    } catch (err) {
      if (run.closed) return;
      resultBox.innerHTML = "";
      showToast(err instanceof Error ? err.message : "Ошибка автовыбора", true);
    } finally {
      btn.disabled = false;
    }
  });
}

async function pollAutoSelectJob(
  subId: string,
  jobId: string,
  resultBox: HTMLElement,
  signal: AbortSignal,
): Promise<AutoSelectJobStatus> {
  for (;;) {
    await new Promise((r) => window.setTimeout(r, 450));
    signal.throwIfAborted();
    const st = await api<AutoSelectJobStatus>(
      `/api/subscriptions/${subId}/auto-select/${encodeURIComponent(jobId)}`,
      { signal },
    );
    signal.throwIfAborted();
    if (!st.finished) {
      updateAutoSelectProgress(resultBox, st);
      continue;
    }
    return st;
  }
}

async function getPersonalReadiness(): Promise<PersonalReadiness> {
  return api<PersonalReadiness>("/api/personal-vpn/readiness");
}

function goToPersonalSetup(message: string) {
  showPersonalSetupBanner(message);
  switchTab("subscriptions");
}

/** Включить — primary когда можно включить; Выключить — primary когда VPN уже включён */
function updateVpnToggleButtons(
  onBtn: HTMLButtonElement,
  offBtn: HTMLButtonElement,
  opts: { active: boolean; onClickable?: boolean; onHint?: string },
) {
  const { active, onClickable = true, onHint = "" } = opts;
  onBtn.title = onHint;
  offBtn.title = "";

  if (active) {
    onBtn.classList.add("secondary");
    onBtn.disabled = true;
    offBtn.classList.remove("secondary");
    offBtn.disabled = false;
    return;
  }

  offBtn.classList.add("secondary");
  offBtn.disabled = true;
  if (onClickable) {
    onBtn.classList.remove("secondary");
    onBtn.disabled = false;
  } else {
    onBtn.classList.add("secondary");
    onBtn.disabled = true;
  }
}

let systemVpnFastPoll: ReturnType<typeof setInterval> | null = null;

function setSystemVpnFastPoll(on: boolean) {
  if (systemVpnFastPoll) {
    clearInterval(systemVpnFastPoll);
    systemVpnFastPoll = null;
  }
  if (on) {
    systemVpnFastPoll = setInterval(() => void refreshStatus(), 2000);
  }
}

function updatePersonalVpnButtons(configured: boolean, running: boolean) {
  if (personalVpnBusy) {
    applyPersonalVpnBusyUi(personalVpnBusy);
    return;
  }
  if (!configured) {
    updateVpnToggleButtons(el("#btn-personal-on"), el("#btn-personal-off"), {
      active: false,
      onClickable: true,
      onHint: "Сначала настройте подписку и выберите сервер",
    });
    return;
  }
  updateVpnToggleButtons(el("#btn-personal-on"), el("#btn-personal-off"), {
    active: running,
  });
}

let personalVpnBusy: PersonalVpnBusy = null;

function applyPersonalVpnBusyUi(busy: PersonalVpnBusy) {
  const onBtn = el<HTMLButtonElement>("#btn-personal-on");
  const offBtn = el<HTMLButtonElement>("#btn-personal-off");
  const progress = el("#personal-vpn-progress");
  const labels = personalVpnBusyButtonLabels(busy);
  const msg = personalVpnBusyMessage(busy);
  onBtn.textContent = labels.on;
  offBtn.textContent = labels.off;
  if (msg) {
    progress.textContent = msg;
    progress.classList.remove("hidden");
    onBtn.disabled = true;
    offBtn.disabled = true;
    onBtn.classList.add("secondary");
    offBtn.classList.add("secondary");
  } else {
    progress.textContent = "";
    progress.classList.add("hidden");
  }
}

function setPersonalVpnBusy(busy: PersonalVpnBusy) {
  personalVpnBusy = busy;
  applyPersonalVpnBusyUi(busy);
  if (!busy) {
    // Вернуть обычные подписи; disabled выставит refreshStatus / updatePersonalVpnButtons.
    const labels = personalVpnBusyButtonLabels(null);
    el("#btn-personal-on").textContent = labels.on;
    el("#btn-personal-off").textContent = labels.off;
  }
}

async function refreshStatus() {
  const s = await api<StatusResponse>("/api/status");
  cachedStatus = s;
  const flags = personalStatusFlags(s.personalVpn);
  const ready = flags.configured;
  el("#card-internet .card-body").innerHTML = `
    ${badge(s.internet.up, "OK", "Нет")}
    <dl>
      <dt>Интерфейс</dt><dd>${s.internet.link.name} (${s.internet.link.state})</dd>
      <dt>Локальный IP</dt><dd>${s.internet.link.ipv4 ?? "—"}</dd>
      <dt>Публичный IP</dt><dd>${s.internet.publicIp ?? "—"}</dd>
      <dt>Пинг</dt><dd>${s.internet.latencyMs != null ? formatPing(s.internet.latencyMs) : "—"}</dd>
    </dl>
    ${s.internet.error ? `<p class="${s.internet.up ? "muted" : "err"}">${escapeHtml(s.internet.error)}</p>` : ""}
  `;
  const sysSt = systemVpnState(s.systemVpn);
  setSystemVpnFastPoll(sysSt === "connecting");
  const sys = s.systemVpn;
  el("#card-system-vpn .card-body").innerHTML = `
    ${systemVpnBadge(sys)}
    <dl>
      <dt>Профиль NM</dt><dd>${escapeHtml(sys.connectionId)}</dd>
      <dt>Тип</dt><dd>${sys.vpnType ? escapeHtml(sys.vpnType) : "—"}</dd>
      <dt>Состояние NM</dt><dd>${sys.nmState ? escapeHtml(sys.nmState) : "—"}</dd>
      <dt>Интерфейс</dt><dd>${sys.interface ?? "—"}</dd>
      <dt>VPN IP</dt><dd>${sysSt === "connected" ? (sys.ipv4 ?? "—") : "—"}</dd>
      <dt>Шлюз</dt><dd>${sysSt === "connected" ? (sys.gateway ?? "—") : "—"}</dd>
      <dt>Маршрутов</dt><dd>${sysSt === "connected" ? (sys.routeCount ?? 0) : "—"}</dd>
    </dl>
    ${sysSt === "connecting" ? `<p class="muted">Идёт подключение — подтвердите MFA в <strong>системном</strong> окне NetworkManager.</p>` : ""}
    ${sys.error ? `<p class="err">${escapeHtml(sys.error)}</p>` : ""}
  `;
  const pvErr = s.personalVpn.error;
  el("#card-router .card-body").innerHTML = `
    ${badge(Boolean(s.personalVpn.routingRunning), "Активен", "Выключен")}
    <dl>
      <dt>Интерфейс</dt><dd>tun100</dd>
      <dt>Режим</dt><dd>${escapeHtml(routerModeLabel(s.personalVpn.configMode))}</dd>
      <dt>Приоритет</dt><dd>${escapeHtml(routerPriorityLabel(s.personalVpn.configMode))}</dd>
      <dt>Наблюдение</dt><dd>${badge(Boolean(s.personalVpn.routingRunning), "Активно", "Не активно")}</dd>
    </dl>
    <p class="muted">${escapeHtml(routerModeHint(s.personalVpn.configMode))}</p>
    ${renderConfigurationState(s.personalVpn.configuration, el("#card-router .card-body").querySelector<HTMLDetailsElement>("details.router-configuration")?.open)}
    ${!s.personalVpn.routingRunning && pvErr ? `<p class="err">${escapeHtml(pvErr)}</p>` : ""}
  `;
  const cfgBadge = badge(ready, "Настроен", "Не настроен");
  el("#card-personal .card-body").innerHTML = `
    ${badge(s.personalVpn.running, "Личный VPN разрешён", "Личный VPN выключен")}
    ${cfgBadge}
    <p>${escapeHtml(s.personalVpn.subscriptionName || "—")}</p>
    ${!ready && s.personalVpn.message ? `<p class="muted">${escapeHtml(s.personalVpn.message)}</p>` : ""}
    ${flags.showHostSyncHint ? `<p class="err">Выполните в терминале: <code>make sync</code></p>` : ""}
    ${s.personalVpn.routingRunning && !s.personalVpn.running && pvErr ? `<p class="err">${escapeHtml(pvErr)}</p>` : ""}
    ${flags.showCoexistHint ? `<p class="muted">${escapeHtml(routerModeHint("coexist"))}</p>` : ""}
    ${
      flags.showConfigStale
        ? `<p class="err">Конфиг sing-box устарел — <strong>выключите и снова включите</strong> личный VPN (сначала системный VPN в GNOME).</p>`
        : ""
    }
    ${
      flags.showPolkitAuthHint
        ? `<p class="muted">Без <code>make sync</code> (polkit v6) при включении могут всплывать окна «Authentication» — их можно закрыть; после sync не должны.</p>`
        : ""
    }
  `;
  updatePersonalVpnButtons(ready, s.personalVpn.running);
  if (ready) hidePersonalSetupBanner();
}

function syncAddRefreshInputs() {
  const auto = el<HTMLInputElement>("#add-auto-refresh");
  const mins = el<HTMLInputElement>("#add-refresh-minutes");
  const wrap = mins.closest(".interval-label");
  if (auto.checked) {
    wrap?.classList.remove("is-disabled");
    mins.disabled = false;
  } else {
    wrap?.classList.add("is-disabled");
    mins.disabled = true;
  }
}

function currentAddSource(): SubImportSource {
  const active = document.querySelector(".sub-source-tab.active") as HTMLButtonElement | null;
  return (active?.dataset.source as SubImportSource) || "url";
}

function setAddSource(source: SubImportSource) {
  document.querySelectorAll(".sub-source-tab").forEach((btn) => {
    btn.classList.toggle("active", (btn as HTMLButtonElement).dataset.source === source);
  });
  document.querySelectorAll(".sub-source-panel").forEach((panel) => {
    const elPanel = panel as HTMLElement;
    elPanel.classList.toggle("hidden", elPanel.dataset.panel !== source);
  });
  const hint = el("#add-sub-hint");
  const remote = source === "url";
  el("#add-refresh-controls").classList.toggle("hidden", !remote);
  if (remote) {
    el<HTMLInputElement>("#add-auto-refresh").disabled = false;
    hint.textContent = "Снимите галочку — обновлять подписку только кнопкой «Обновить».";
    syncAddRefreshInputs();
  } else if (source === "file") {
    hint.textContent = "Локальный файл. Чтобы обновлять по сети — добавьте URL.";
  } else if (source === "text") {
    hint.textContent = "Можно вставить URI-список, base64 или Clash YAML — формат определится сам.";
  } else if (source === "qr") {
    hint.textContent =
      "Картинка с QR (файл или Ctrl+V). Камера не используется — только изображение с диска или из буфера.";
  } else {
    hint.textContent = "Локальный импорт. Чтобы обновлять по сети — добавьте URL.";
  }
  void syncOvpnAuthFields();
}

function setQrStatus(msg: string, isError = false) {
  const st = el("#add-qr-status");
  st.textContent = msg;
  st.classList.toggle("err", isError);
  st.classList.toggle("muted", !isError);
}

async function applyDecodedQr(raw: string) {
  const classified = classifyQrPayload(raw);
  if (!classified) {
    setQrStatus("QR пустой", true);
    showToast("В QR нет текста", true);
    return;
  }
  const { target, value } = classified;
  el<HTMLInputElement>("#add-qr-file").value = "";
  el("#add-qr-file-name").textContent = "распознано — проверьте поля и нажмите «Добавить»";
  setAddSource(target);
  if (target === "url") {
    el<HTMLInputElement>("#add-sub-url").value = value;
  } else if (target === "uri") {
    el<HTMLInputElement>("#add-sub-uri").value = value;
  } else {
    el<HTMLTextAreaElement>("#add-sub-content").value = value;
  }
  setQrStatus(`Распознано → ${target}: ${previewQrValue(value)}`);
  showToast(`QR распознан (${target})`);
  void syncOvpnAuthFields();
}

async function importQrFromBlob(blob: Blob, label: string) {
  setQrStatus(`Читаю ${label}…`);
  try {
    const raw = await decodeQrFromBlob(blob);
    if (!raw) {
      setQrStatus("QR на картинке не найден", true);
      showToast("QR на картинке не найден", true);
      return;
    }
    await applyDecodedQr(raw);
  } catch (e) {
    const msg = e instanceof Error ? e.message : "Ошибка чтения картинки";
    setQrStatus(msg, true);
    showToast(msg, true);
  }
}

async function syncOvpnAuthFields() {
  const authRow = el("#add-ovpn-auth");
  const source = currentAddSource();
  let content = "";
  let fileName = "";
  if (source === "file") {
    const file = el<HTMLInputElement>("#add-sub-file").files?.[0];
    if (file) {
      fileName = file.name;
      try {
        content = await file.text();
      } catch {
        content = "";
      }
    }
  } else if (source === "text") {
    content = el<HTMLTextAreaElement>("#add-sub-content").value;
  }
  const show = looksLikeOvpn(content, fileName) && ovpnNeedsAuth(content);
  authRow.classList.toggle("hidden", !show);
  if (!show) {
    el<HTMLInputElement>("#add-ovpn-user").value = "";
    el<HTMLInputElement>("#add-ovpn-pass").value = "";
  }
}

let activeSubId = "";
let expandedSubId = "";
let cachedStatus: StatusResponse | null = null;

const NODE_SORT_STORAGE_KEY = "vpn-router-node-sort";
const nodesCache = new Map<string, Node[]>();
const pingsCache = new Map<string, PingResult[] | null>();
const subsByIdCache = new Map<string, Subscription>();

function getNodeSort(subId: string): NodeSortMode {
  try {
    const all = JSON.parse(localStorage.getItem(NODE_SORT_STORAGE_KEY) || "{}") as Record<
      string,
      NodeSortMode
    >;
    const mode = all[subId];
    if (mode === "name-asc" || mode === "name-desc" || mode === "ping" || mode === "frequent") {
      return mode;
    }
  } catch {
    /* ignore */
  }
  return "name-asc";
}

function setNodeSort(subId: string, mode: NodeSortMode) {
  try {
    const all = JSON.parse(localStorage.getItem(NODE_SORT_STORAGE_KEY) || "{}") as Record<
      string,
      NodeSortMode
    >;
    all[subId] = mode;
    localStorage.setItem(NODE_SORT_STORAGE_KEY, JSON.stringify(all));
  } catch {
    /* ignore */
  }
}

function nodeSortSelectHtml(subId: string): string {
  const sort = getNodeSort(subId);
  const options: { value: NodeSortMode; label: string }[] = [
    { value: "name-asc", label: "А → Я" },
    { value: "name-desc", label: "Я → А" },
    { value: "ping", label: "По пингу" },
    { value: "frequent", label: "Часто выбираемые" },
  ];
  const opts = options
    .map(
      (o) => `<option value="${o.value}"${sort === o.value ? " selected" : ""}>${o.label}</option>`,
    )
    .join("");
  return `<label class="node-sort-label">Сортировка<select data-node-sort="${subId}">${opts}</select></label>`;
}

function cacheSubNodes(
  subId: string,
  nodes: Node[],
  pings: PingResult[] | null,
  sub?: Subscription,
) {
  nodesCache.set(subId, nodes);
  pingsCache.set(subId, pings);
  if (sub) subsByIdCache.set(subId, sub);
}

function resolveSelectedNodeId(subId: string, sub?: Subscription): string | undefined {
  if (sub?.selectedNodeId) return sub.selectedNodeId;
  if (cachedStatus?.personalVpn.subscriptionId === subId) {
    return cachedStatus.personalVpn.selectedNodeId;
  }
  return undefined;
}

function renderNodeRow(
  n: Node,
  selectedNodeId: string | undefined,
  pingMap: Map<string, PingResult>,
  selectCounts: Record<string, number>,
  sortMode: NodeSortMode,
): string {
  const p = pingMap.get(n.id);
  const ping = p?.ok ? formatPing(p.latencyMs, p.mode) : p?.error ? "недоступен" : "";
  const isSelected = n.id === selectedNodeId;
  const sel = isSelected ? " is-selected" : "";
  const picks = selectCounts[n.id] ?? 0;
  const picksLabel = sortMode === "frequent" && picks > 0 ? ` · ${picks}×` : "";
  const net = n.protocol === "openvpn" && n.network ? `/${n.network}` : "";
  return `<li class="${sel}">
    <span>${escapeHtml(n.name)}</span>
    <small>${escapeHtml(n.protocol)}${escapeHtml(net)} · ${escapeHtml(n.host)}:${n.port}${ping ? ` · ${ping}` : ""}${picksLabel}</small>
    <button type="button" data-select="${n.id}" class="${isSelected ? "secondary" : ""}">${isSelected ? "✓ Выбран" : "Выбрать"}</button>
  </li>`;
}

function renderNodesList(
  container: HTMLElement,
  subId: string,
  nodes: Node[],
  pings: PingResult[] | null,
  selectedNodeId?: string,
  sortMode: NodeSortMode = getNodeSort(subId),
  selectCounts: Record<string, number> = {},
) {
  const pingMap = new Map(pings?.map((p) => [p.nodeId, p]) ?? []);
  const ordered = orderNodes(nodes, selectedNodeId, sortMode, pingMap, selectCounts);
  const hasSelected = Boolean(selectedNodeId && ordered[0]?.id === selectedNodeId);
  const rows: string[] = [];
  if (hasSelected) {
    rows.push('<li class="nodes-section-label muted">Выбранный сервер</li>');
    rows.push(renderNodeRow(ordered[0], selectedNodeId, pingMap, selectCounts, sortMode));
    if (ordered.length > 1) {
      rows.push('<li class="nodes-section-label muted">Остальные серверы</li>');
      rows.push(
        ...ordered
          .slice(1)
          .map((n) => renderNodeRow(n, selectedNodeId, pingMap, selectCounts, sortMode)),
      );
    }
  } else {
    rows.push(
      ...ordered.map((n) => renderNodeRow(n, selectedNodeId, pingMap, selectCounts, sortMode)),
    );
  }
  container.innerHTML = rows.join("");
  container.scrollTop = 0;
  container.querySelectorAll("[data-select]").forEach((btn) => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      await api(`/api/subscriptions/${subId}/select`, {
        method: "POST",
        body: JSON.stringify({ nodeId: (btn as HTMLButtonElement).dataset.select }),
      });
      showToast("Сервер выбран");
      hidePersonalSetupBanner();
      await refreshStatus();
      // loadSubscriptions восстановит раскрытый список и сохранит пинги из кэша.
      await loadSubscriptions();
    });
  });
}

function rerenderNodesList(subId: string) {
  const list = document.querySelector(`[data-list="${subId}"]`) as HTMLElement | null;
  const nodes = nodesCache.get(subId);
  if (!list || !nodes?.length) return;
  const sub = subsByIdCache.get(subId);
  renderNodesList(
    list,
    subId,
    nodes,
    pingsCache.get(subId) ?? null,
    resolveSelectedNodeId(subId, sub),
    getNodeSort(subId),
    sub?.nodeSelectCounts ?? {},
  );
}

async function expandSubscription(id: string, forceOpen = false) {
  const card = document.querySelector(`.sub-card[data-id="${id}"]`);
  if (!card) return;

  const servers = card.querySelector(".sub-servers") as HTMLElement;
  const list = card.querySelector(".nodes-list") as HTMLElement;
  const wasExpanded = card.classList.contains("is-expanded");

  if (wasExpanded && !forceOpen) {
    card.classList.remove("is-expanded");
    servers.classList.add("hidden");
    expandedSubId = "";
    return;
  }

  activeSubId = id;
  expandedSubId = id;
  card.classList.add("is-expanded");
  servers.classList.remove("hidden");
  list.innerHTML = `<li class="muted">Загрузка серверов…</li>`;

  try {
    const subs = await api<Subscription[]>("/api/subscriptions");
    const sub = subs.find((s) => s.id === id);
    const nodes = await api<Node[]>(`/api/subscriptions/${id}/nodes`);
    list.innerHTML = "";
    if (!nodes.length) {
      list.innerHTML = `<li class="muted">Серверов нет — нажмите «Обновить подписку»</li>`;
      return;
    }
    const pings = retainPingsForNodes(nodes, pingsCache.get(id));
    renderNodesList(
      list,
      id,
      nodes,
      pings,
      resolveSelectedNodeId(id, sub),
      getNodeSort(id),
      sub?.nodeSelectCounts ?? {},
    );
    cacheSubNodes(id, nodes, pings, sub);
    if (!forceOpen) {
      showToast(`Загружено серверов: ${nodes.length}`);
    }
  } catch (e) {
    list.innerHTML = `<li class="err">${escapeHtml(e instanceof Error ? e.message : "Ошибка загрузки")}</li>`;
    showToast(e instanceof Error ? e.message : "Ошибка", true);
  }
}

async function deleteSubscription(id: string, name: string) {
  if (!confirm(`Удалить подписку «${name}»?`)) return;
  await api(`/api/subscriptions/delete`, {
    method: "POST",
    body: JSON.stringify({ id }),
  });
  if (expandedSubId === id) expandedSubId = "";
  if (activeSubId === id) activeSubId = "";
  nodesCache.delete(id);
  pingsCache.delete(id);
  subsByIdCache.delete(id);
  showToast("Подписка удалена");
  await refreshStatus();
  await loadSubscriptions();
}

async function saveSubSettings(id: string, auto: boolean, minutes: number, silent = false) {
  const mins = Math.min(10080, Math.max(5, minutes || 60));
  await api<Subscription>(`/api/subscriptions/${id}`, {
    method: "PUT",
    body: JSON.stringify({
      autoRefresh: auto,
      refreshIntervalMinutes: auto ? mins : 0,
    }),
  });
  if (!silent) {
    showToast("Настройки подписки сохранены");
  }
  const meta = document.querySelector(`[data-meta="${id}"]`);
  if (meta) {
    const selectedHint = meta.textContent?.includes("сервер выбран") ? " · сервер выбран" : "";
    meta.textContent = `${formatRefreshLabel({
      autoRefresh: auto,
      refreshIntervalMinutes: auto ? mins : 0,
    } as Subscription)}${selectedHint}`;
  }
  const minsInput = document.querySelector(`[data-mins="${id}"]`) as HTMLInputElement | null;
  if (minsInput && auto) {
    minsInput.value = String(mins);
  }
}

const subSettingsSaveTimers: Record<string, number> = {};

function scheduleSaveSubSettings(id: string) {
  window.clearTimeout(subSettingsSaveTimers[id]);
  subSettingsSaveTimers[id] = window.setTimeout(() => {
    void persistSubSettings(id);
  }, 400);
}

async function persistSubSettings(id: string) {
  const autoEl = document.querySelector(`[data-auto="${id}"]`) as HTMLInputElement | null;
  const minsEl = document.querySelector(`[data-mins="${id}"]`) as HTMLInputElement | null;
  if (!autoEl || !minsEl) return;
  const auto = autoEl.checked;
  const mins = parseInt(minsEl.value, 10) || 60;
  try {
    await saveSubSettings(id, auto, mins, true);
  } catch (e) {
    showToast(e instanceof Error ? e.message : "Не удалось сохранить настройки", true);
  }
}

async function loadSubscriptions() {
  try {
    cachedStatus = await api<StatusResponse>("/api/status");
  } catch {
    /* keep previous cachedStatus */
  }
  const subs = await api<Subscription[]>("/api/subscriptions");
  const box = el<HTMLDivElement>("#subs-list");
  if (!subs.length) {
    box.innerHTML = '<p class="muted">Подписок нет. Добавьте URL, текст, ссылку или файл.</p>';
    return;
  }

  const prevExpanded = expandedSubId;
  const activeId = cachedStatus?.personalVpn.subscriptionId || "";
  activeSubId = activeId;
  box.innerHTML = subs
    .map((s) => {
      const expanded = s.id === prevExpanded;
      const isActive = Boolean(activeId) && s.id === activeId;
      const remote = isRemoteSubscriptionUrl(s.url);
      const statusLine = formatSubscriptionStatusLine(s, remote);
      const typeLabel = formatSubscriptionType(s.source);
      const quotaMeta = formatSubscriptionQuota(s);
      const announce = formatAnnounce(s.announce);
      const localMeta = !remote && s.importSummary ? s.importSummary.trim() : "";
      const datesMeta = formatSubscriptionDates(s);
      return `
      <article class="sub-card${expanded ? " is-expanded" : ""}${isActive ? " is-active" : ""}" data-id="${s.id}">
        <div class="sub-header">
          <div class="sub-header-main">
            <div class="sub-title-row">
              <strong>${escapeHtml(s.name)}</strong>
              ${
                isActive
                  ? `<span class="badge badge-ok">Выбрана</span>`
                  : `<span class="badge badge-err">Не выбрана</span>`
              }
              ${
                isActive
                  ? ""
                  : `<button type="button" class="small" data-activate="${s.id}">Сделать активной</button>`
              }
            </div>
            <div class="sub-type" data-type="${s.id}"><span class="sub-type-label">Тип подписки:</span> <span class="sub-type-value">${escapeHtml(typeLabel)}</span></div>
            <span class="muted" data-meta="${s.id}">${escapeHtml(statusLine)}</span>
            ${datesMeta ? `<span class="muted" data-dates="${s.id}">${escapeHtml(datesMeta)}</span>` : ""}
            ${localMeta ? `<span class="muted" data-import="${s.id}">${escapeHtml(localMeta)}</span>` : ""}
            ${quotaMeta ? `<span class="muted" data-quota="${s.id}">${escapeHtml(quotaMeta)}</span>` : ""}
            ${announce ? `<span class="muted sub-announce" data-announce="${s.id}">${escapeHtml(announce)}</span>` : ""}
          </div>
          <div class="sub-header-actions">
            <button type="button" class="secondary small" data-toggle="${s.id}">${expanded ? "Свернуть" : "Показать серверы"}</button>
            <button type="button" class="secondary small btn-danger" data-delete="${s.id}">Удалить</button>
          </div>
        </div>
        ${
          remote
            ? `<div class="sub-settings" data-id="${s.id}">
          <label class="check-label">
            <input type="checkbox" data-auto="${s.id}" ${s.autoRefresh ? "checked" : ""} />
            Авто
          </label>
          <label class="interval-label${!s.autoRefresh ? " is-disabled" : ""}">
            каждые
            <input type="number" data-mins="${s.id}" min="5" max="10080" value="${s.refreshIntervalMinutes || 60}" ${s.autoRefresh ? "" : "disabled"} />
            мин.
          </label>
        </div>`
            : ""
        }
        <div class="sub-servers${expanded ? "" : " hidden"}">
          <div class="sub-servers-toolbar">
            ${
              remote
                ? `<button type="button" class="secondary" data-refresh="${s.id}">Обновить подписку</button>`
                : ""
            }
            <button type="button" data-ping="${s.id}">Проверить пинг</button>
            <button type="button" class="secondary" data-autoselect="${s.id}">Автовыбор</button>
            ${nodeSortSelectHtml(s.id)}
          </div>
          <ul class="nodes-list" data-list="${s.id}"></ul>
        </div>
      </article>`;
    })
    .join("");

  box.querySelectorAll("[data-toggle]").forEach((node) => {
    node.addEventListener("click", (ev) => {
      ev.stopPropagation();
      expandSubscription((node as HTMLElement).dataset.toggle!);
    });
  });

  box.querySelectorAll("[data-delete]").forEach((btn) => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const id = (btn as HTMLButtonElement).dataset.delete!;
      const name =
        btn.closest(".sub-card")?.querySelector("strong")?.textContent?.trim() || "подписка";
      try {
        await deleteSubscription(id, name);
      } catch (e) {
        showToast(e instanceof Error ? e.message : "Не удалось удалить", true);
      }
    });
  });

  box.querySelectorAll("[data-activate]").forEach((btn) => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const id = (btn as HTMLButtonElement).dataset.activate!;
      (btn as HTMLButtonElement).disabled = true;
      try {
        await api(`/api/subscriptions/${id}/activate`, { method: "POST" });
        showToast("Подписка сделана активной");
        // Сначала статус: loadSubscriptions читает activeId из cachedStatus.
        await refreshStatus();
        await loadSubscriptions();
      } catch (e) {
        showToast(e instanceof Error ? e.message : "Не удалось активировать", true);
        (btn as HTMLButtonElement).disabled = false;
      }
    });
  });

  box.querySelectorAll("[data-auto]").forEach((inp) => {
    inp.addEventListener("change", () => {
      const id = (inp as HTMLInputElement).dataset.auto!;
      const mins = box.querySelector(`[data-mins="${id}"]`) as HTMLInputElement;
      const label = mins.closest(".interval-label");
      if ((inp as HTMLInputElement).checked) {
        mins.disabled = false;
        label?.classList.remove("is-disabled");
      } else {
        mins.disabled = true;
        label?.classList.add("is-disabled");
      }
      void persistSubSettings(id);
    });
  });

  box.querySelectorAll("[data-mins]").forEach((inp) => {
    inp.addEventListener("change", () => {
      const id = (inp as HTMLInputElement).dataset.mins!;
      void persistSubSettings(id);
    });
    inp.addEventListener("input", () => {
      const id = (inp as HTMLInputElement).dataset.mins!;
      scheduleSaveSubSettings(id);
    });
  });

  box.querySelectorAll("[data-node-sort]").forEach((sel) => {
    sel.addEventListener("change", (ev) => {
      ev.stopPropagation();
      const id = (sel as HTMLSelectElement).dataset.nodeSort!;
      const mode = (sel as HTMLSelectElement).value as NodeSortMode;
      setNodeSort(id, mode);
      rerenderNodesList(id);
    });
  });

  box.querySelectorAll("[data-refresh]").forEach((btn) => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const id = (btn as HTMLButtonElement).dataset.refresh!;
      (btn as HTMLButtonElement).disabled = true;
      try {
        await api(`/api/subscriptions/${id}/refresh`, { method: "POST" });
        showToast("Подписка обновлена");
        expandedSubId = id;
        await loadSubscriptions();
      } catch (e) {
        showToast(e instanceof Error ? e.message : "Ошибка", true);
      } finally {
        (btn as HTMLButtonElement).disabled = false;
      }
    });
  });

  box.querySelectorAll("[data-ping]").forEach((btn) => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const id = (btn as HTMLButtonElement).dataset.ping!;
      const list = box.querySelector(`[data-list="${id}"]`) as HTMLElement;
      (btn as HTMLButtonElement).disabled = true;
      try {
        const [pings, nodes, subs] = await Promise.all([
          api<PingResult[]>(`/api/subscriptions/${id}/ping`, { method: "POST" }),
          api<Node[]>(`/api/subscriptions/${id}/nodes`),
          api<Subscription[]>("/api/subscriptions"),
        ]);
        const sub = subs.find((s) => s.id === id);
        setNodeSort(id, "ping");
        const sortSelect = box.querySelector(
          `[data-node-sort="${id}"]`,
        ) as HTMLSelectElement | null;
        if (sortSelect) sortSelect.value = "ping";
        cacheSubNodes(id, nodes, pings, sub);
        renderNodesList(
          list,
          id,
          nodes,
          pings,
          resolveSelectedNodeId(id, sub),
          getNodeSort(id),
          sub?.nodeSelectCounts ?? {},
        );
        const mode = pings.find((p) => p.mode)?.mode;
        if (getNodeSort(id) === "ping") {
          showToast(
            mode === "icmp"
              ? "Пинг ICMP (личный VPN включён — TCP был бы ложным ~0 ms)"
              : "Список отсортирован по TCP-пингу до порта сервера",
          );
        }
      } catch (e) {
        showToast(e instanceof Error ? e.message : "Ошибка пинга", true);
      } finally {
        (btn as HTMLButtonElement).disabled = false;
      }
    });
  });

  box.querySelectorAll("[data-autoselect]").forEach((btn) => {
    btn.addEventListener("click", (ev) => {
      ev.stopPropagation();
      const id = (btn as HTMLButtonElement).dataset.autoselect!;
      const name =
        btn.closest(".sub-card")?.querySelector("strong")?.textContent?.trim() || "подписка";
      void loadRules().then(() => openAutoSelectModal(id, name));
    });
  });

  if (prevExpanded) await expandSubscription(prevExpanded, true);
}

function rulePathSelect(rule: DomainRule): string {
  const options = (Object.keys(pathLabels) as RuleAction[])
    .map(
      (p) => `<option value="${p}"${rule.path === p ? " selected" : ""}>${pathLabels[p]}</option>`,
    )
    .join("");
  return `<select data-rule-path="${rule.id}">${options}</select>`;
}

function formatRuleTime(value?: string): string {
  if (!value) return "—";
  return new Date(value).toLocaleString("ru-RU", { dateStyle: "short", timeStyle: "short" });
}

function ruleMeta(rule: DomainRule): string {
  const checks = rule.checkCount ? `проверок: ${rule.checkCount}` : "ещё не проверялось";
  const last = rule.lastCheckedAt ? ` · последняя: ${formatRuleTime(rule.lastCheckedAt)}` : "";
  const ok = rule.lastSuccessAt ? ` · успех: ${formatRuleTime(rule.lastSuccessAt)}` : "";
  const err = rule.lastError ? ` · ${escapeHtml(rule.lastError)}` : "";
  return `${checks}${last}${ok}${err}${rule.geoip ? ` · ${escapeHtml(geoIPLabel(rule.geoip))}` : ""}`;
}

function renderRulesList(container: HTMLElement, rules: DomainRule[], emptyText: string) {
  if (!rules.length) {
    container.innerHTML = `<li class="muted">${emptyText}</li>`;
    return;
  }
  container.innerHTML = rules
    .map((r) => {
      const source = (r.source || "manual") === "auto" ? "Авто" : "Вручную";
      const disabled = r.enabled ? "" : " is-disabled";
      return `<li class="rule-row${disabled}">
        <div class="rule-main">
          <strong>${escapeHtml(r.pattern)}</strong>
          <small>${source} · ${ruleMeta(r)}</small>
        </div>
        ${rulePathSelect(r)}
        <label class="check-label small"><input type="checkbox" data-rule-enabled="${r.id}" ${r.enabled ? "checked" : ""} /> Вкл</label>
        <button data-del="${r.id}" class="secondary small" aria-label="Удалить правило ${escapeHtml(r.pattern)}" title="Удалить правило">×</button>
      </li>`;
    })
    .join("");
}

function bindRuleControls(root: HTMLElement) {
  root
    .querySelectorAll<HTMLInputElement | HTMLSelectElement>(
      "[data-app-rule-path], [data-app-rule-enabled]",
    )
    .forEach((control) => {
      control.addEventListener("change", async () => {
        const id = control.dataset.appRulePath ?? control.dataset.appRuleEnabled!;
        const patch =
          control instanceof HTMLSelectElement
            ? { path: control.value as RoutePath }
            : { enabled: control.checked };
        try {
          if (await rulesController.updateApp(id, patch)) showToast("Правило приложения обновлено");
        } catch (error) {
          const message = error instanceof Error ? error.message : "Не удалось изменить правило";
          showToast(
            error instanceof ApiError && error.code === "reapply_failed"
              ? `Правило сохранено, но применить изменения не удалось: ${message}`
              : message,
            true,
          );
        }
      });
    });
  root.querySelectorAll("[data-del]").forEach((btn) => {
    btn.addEventListener("click", async () => {
      try {
        if (await rulesController.remove((btn as HTMLButtonElement).dataset.del!)) {
          showToast("Правило удалено");
        }
      } catch (error) {
        showToast(ruleMutationError(error, "remove"), true);
      }
    });
  });
  root.querySelectorAll("[data-rule-path]").forEach((sel) => {
    sel.addEventListener("change", async () => {
      try {
        await saveRule(`/api/rules/${(sel as HTMLSelectElement).dataset.rulePath}`, "PUT", {
          path: (sel as HTMLSelectElement).value as RuleAction,
        });
        await loadRules(true);
        showToast("Правило обновлено");
      } catch (error) {
        showToast(error instanceof Error ? error.message : "Не удалось изменить правило", true);
        await loadRules(true);
      }
    });
  });
  root.querySelectorAll("[data-rule-enabled]").forEach((inp) => {
    inp.addEventListener("change", async () => {
      await api(`/api/rules/${(inp as HTMLInputElement).dataset.ruleEnabled}`, {
        method: "PUT",
        body: JSON.stringify({ enabled: (inp as HTMLInputElement).checked }),
      });
      await loadRules(true);
      showToast("Правило обновлено");
    });
  });
}

let rulesSignature = "";
let cachedRulesData: RulesResponse | null = null;

function rulesTabActive(): boolean {
  return document.querySelector("#tab-rules")?.classList.contains("active") ?? false;
}

function currentRulesSearch(): string {
  return el<HTMLInputElement>("#rules-search").value.trim().toLowerCase();
}

let rulesGroupsView: RulesGroupsView | null = null;

function renderRules(data: RulesResponse) {
  const domains = data.domains ?? [];
  const filters: RulesFilters = {
    query: currentRulesSearch(),
    path: el<HTMLSelectElement>("#rules-path-filter").value as RulesFilters["path"],
    enabled: el<HTMLSelectElement>("#rules-enabled-filter").value as RulesFilters["enabled"],
  };
  const groups = groupDomainRules(domains, filters);
  rulesGroupsView?.render(groups, rulesFilterKey(filters), renderRulesList);
  const apps = data.apps ?? [];
  const matchingApps = filterAppRules(apps, filters);
  el("#app-rules-list").innerHTML = appRulesMarkup(matchingApps);
  const emptyApps = el("#app-rules-empty");
  emptyApps.classList.toggle("hidden", matchingApps.length > 0);
  emptyApps.textContent = apps.length
    ? "Нет правил приложений по заданным фильтрам."
    : "Правил приложений пока нет.";
  el("#app-rules-count").textContent = rulesFilterKey(filters)
    ? `${matchingApps.length} из ${apps.length}`
    : String(apps.length);
  bindRuleControls(el("#tab-rules"));
  const count = groups.reduce((total, group) => total + group.matched, 0);
  el("#rules-search-status").textContent = rulesFilterKey(filters)
    ? `Домены: ${count} из ${domains.length} · Приложения: ${matchingApps.length} из ${apps.length}`
    : `Домены: ${domains.length} · Приложения: ${apps.length}`;
}

function openClearRulesModal(source: RuleSection) {
  showRulesClearConfirmation(
    source,
    ruleClearSnapshot(
      (source === "apps" ? cachedRulesData?.apps : cachedRulesData?.domains) ?? [],
      source,
    ),
    {
      open: openModal,
      close: closeModal,
      clear: (selectedSource, ids) => rulesController.clear(selectedSource, ids),
      notify: showToast,
    },
  );
}

const rulesController = new RulesController(
  {
    load: () => api<RulesResponse>("/api/rules"),
    add: (rule) => saveRule("/api/rules", "POST", rule),
    remove: (id) => api(`/api/rules/${id}`, { method: "DELETE" }),
    update: (id, patch) => saveRule(`/api/rules/${id}`, "PUT", patch),
    clear: (source, ids) =>
      api<{ deleted: number }>("/api/rules/clear", {
        method: "POST",
        body: JSON.stringify({ source, ids }),
      }),
  },
  (view) => {
    if (view.data) {
      cachedRulesData = view.data;
      const signature = rulesDataSignature(view.data);
      if (signature !== rulesSignature) {
        rulesSignature = signature;
        renderRules(view.data);
      }
    }
    setRuleButtonPending(el<HTMLButtonElement>("#btn-add-rule"), view.adding);
    if (view.clearing) el<HTMLButtonElement>("#btn-add-rule").disabled = true;
    el<HTMLButtonElement>("#btn-clear-app-rules").disabled = Boolean(
      view.clearing ||
      view.adding ||
      view.deleting ||
      view.updating.length ||
      !view.data?.apps.length,
    );
    rulesGroupsView?.setBusy(
      Boolean(view.clearing || view.adding || view.deleting || view.updating.length),
    );
    el("#tab-rules")
      .querySelectorAll<HTMLInputElement>(
        "[data-rule-path], [data-rule-enabled], [data-app-rule-path], [data-app-rule-enabled], [data-del]",
      )
      .forEach((control) => {
        const id =
          control.dataset.appRulePath ?? control.dataset.appRuleEnabled ?? control.dataset.del;
        control.disabled = Boolean(view.clearing || (id && view.updating.includes(id)));
        control.setAttribute("aria-busy", String(Boolean(id && view.updating.includes(id))));
      });
    el<HTMLFormElement>("#form-add-rule").setAttribute(
      "aria-busy",
      String(Boolean(view.adding || view.clearing)),
    );
    el("#rules-operation-status").textContent = [
      view.adding ? "Добавляем правило…" : "",
      view.updating.length ? "Сохраняем правило приложения…" : "",
      view.clearing
        ? view.clearing === "apps"
          ? "Очищаем правила приложений…"
          : `Очищаем ${view.clearing === "auto" ? "автоматические" : "ручные"} правила…`
        : view.deleting
          ? `Удаляем правил: ${view.deleting}…`
          : "",
    ]
      .filter(Boolean)
      .join(" ");
  },
);

function loadRules(force = false): Promise<void> {
  return rulesController.refresh(force);
}

const autoRoutingController = new AutoRoutingController(autoRoutingTransport(), (view) => {
  const input = el<HTMLInputElement>("#auto-routing-enabled");
  input.checked = view.enabled === true;
  input.disabled = view.pending || view.enabled === null;
  el("#auto-routing-status").textContent = autoRoutingStatus(view);
});

function setupTabs() {
  document.querySelectorAll(".tab").forEach((tab) => {
    tab.addEventListener("click", () => {
      const name = (tab as HTMLButtonElement).dataset.tab!;
      switchTab(name);
      if (name === "rules") {
        void loadRules();
        void autoRoutingController.refresh();
      }
    });
  });
}

async function pingApi(): Promise<boolean> {
  try {
    await api("/api/health");
    el("#api-status").className = "badge badge-ok";
    el("#api-status").textContent = "API online";
    return true;
  } catch {
    el("#api-status").className = "badge badge-err";
    el("#api-status").textContent = "API offline";
    return false;
  }
}

async function checkApiVersion() {
  try {
    const ver = await api<{ apiVersion?: number }>("/api/version");
    if (isDaemonApiOutdated(ver.apiVersion)) {
      showToast("Демон устарел — закройте приложение и запустите: make stop && make dev", true);
    }
  } catch {
    showToast("API демона недоступен — make dev", true);
  }
}

window.addEventListener("DOMContentLoaded", () => {
  setupTabs();
  let rulesStorage: Storage | undefined;
  try {
    rulesStorage = localStorage;
  } catch {
    // The rule UI also works without persistent browser storage.
  }
  rulesGroupsView = new RulesGroupsView(
    el("#rules-groups"),
    rulesStorage,
    openClearRulesModal,
    el<HTMLDetailsElement>("#app-rules-section"),
  );
  el<HTMLButtonElement>("#btn-clear-app-rules").addEventListener("click", (event) => {
    event.preventDefault();
    event.stopPropagation();
    openClearRulesModal("apps");
  });
  void setupShutdownNotice((message) => showToast(message, true)).catch(console.error);

  el<HTMLInputElement>("#auto-routing-enabled").addEventListener("change", async (event) => {
    try {
      await autoRoutingController.setEnabled((event.target as HTMLInputElement).checked);
    } catch (error) {
      showToast(error instanceof Error ? error.message : "Не удалось сохранить настройку", true);
    }
  });

  el("#modal-close").addEventListener("click", closeModal);
  el("#modal-overlay").addEventListener("click", (e) => {
    if (e.target === el("#modal-overlay")) closeModal();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") closeModal();
  });

  el("#btn-personal-on").addEventListener("click", async () => {
    if (personalVpnBusy) return;
    const ready = await getPersonalReadiness();
    const gate = personalConnectGate(ready);
    if (gate === "host_not_ready") {
      showToast(ready.message ?? "Выполните: make sync", true);
      return;
    }
    if (gate === "setup") {
      goToPersonalSetup(ready.message ?? "Добавьте подписку и выберите сервер");
      return;
    }
    setPersonalVpnBusy("connect");
    try {
      const res = await api<{ running: boolean }>("/api/personal-vpn/connect", {
        method: "POST",
      });
      if (res.running) {
        showToast("Личный VPN включён");
      } else {
        showToast("Не удалось подтвердить запуск VPN", true);
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        goToPersonalSetup(e.message);
        return;
      }
      if (e instanceof ApiError && e.status === 412) {
        showToast(e.message || "Выполните: make sync", true);
        return;
      }
      showToast(e instanceof Error ? e.message : "Ошибка", true);
    } finally {
      setPersonalVpnBusy(null);
      try {
        await refreshStatus();
      } catch {
        /* ignore */
      }
    }
  });

  el("#btn-personal-off").addEventListener("click", async () => {
    if (personalVpnBusy) return;
    setPersonalVpnBusy("disconnect");
    try {
      const res = await api<{ status: string }>("/api/personal-vpn/disconnect", {
        method: "POST",
      });
      showToast(
        res.status === "personal_disabled_deferred"
          ? "Личный VPN выключен в приложении. Чтобы не сбрасывать системный VPN, сетевой конфиг применится позже."
          : "Личный VPN выключен",
      );
    } catch (e) {
      showToast(e instanceof Error ? e.message : "Ошибка", true);
    } finally {
      setPersonalVpnBusy(null);
      try {
        await refreshStatus();
      } catch {
        /* ignore */
      }
    }
  });

  el("#add-auto-refresh").addEventListener("change", syncAddRefreshInputs);
  document.querySelectorAll(".sub-source-tab").forEach((btn) => {
    btn.addEventListener("click", () => {
      setAddSource(((btn as HTMLButtonElement).dataset.source as SubImportSource) || "url");
    });
  });
  setAddSource("url");

  const fileInput = el<HTMLInputElement>("#add-sub-file");
  const fileName = el("#add-sub-file-name");
  const resetFilePicker = () => {
    fileInput.value = "";
    fileName.textContent = "файл не выбран";
  };
  el("#add-sub-file-btn").addEventListener("click", () => fileInput.click());
  fileInput.addEventListener("change", () => {
    const name = fileInput.files?.[0]?.name;
    fileName.textContent = name || "файл не выбран";
    void syncOvpnAuthFields();
  });
  el("#add-sub-content").addEventListener("input", () => {
    void syncOvpnAuthFields();
  });

  const qrFileInput = el<HTMLInputElement>("#add-qr-file");
  const qrFileName = el("#add-qr-file-name");
  el("#add-qr-file-btn").addEventListener("click", () => qrFileInput.click());
  qrFileInput.addEventListener("change", () => {
    const file = qrFileInput.files?.[0];
    qrFileName.textContent = file?.name || "картинка не выбрана";
    if (file) void importQrFromBlob(file, file.name);
  });
  el("#add-qr-paste-btn").addEventListener("click", async () => {
    const blob = await readImageFromClipboard();
    if (!blob) {
      setQrStatus("В буфере нет картинки — сделайте скриншот или скопируйте изображение", true);
      showToast("В буфере нет картинки. Можно Ctrl+V на вкладке QR.", true);
      return;
    }
    qrFileName.textContent = "из буфера обмена";
    await importQrFromBlob(blob, "буфер");
  });
  el("#form-add-sub").addEventListener("paste", (ev) => {
    if (currentAddSource() !== "qr") return;
    const blob = imageBlobFromPaste(ev.clipboardData);
    if (!blob) return;
    ev.preventDefault();
    qrFileName.textContent = "из буфера (Ctrl+V)";
    void importQrFromBlob(blob, "буфер");
  });

  el("#form-add-sub").addEventListener("submit", async (e) => {
    e.preventDefault();
    const form = e.target as HTMLFormElement;
    const fd = new FormData(form);
    const btn = form.querySelector('button[type="submit"]') as HTMLButtonElement;
    const source = currentAddSource();
    if (source === "qr") {
      showToast("Сначала выберите или вставьте картинку с QR", true);
      return;
    }
    const auto = fd.get("autoRefresh") === "on";
    const mins = parseInt(String(fd.get("refreshMinutes") || "60"), 10) || 60;
    let content = "";
    let pickedFileName = "";
    if (source === "text") {
      content = String(fd.get("content") || "");
    } else if (source === "uri") {
      content = String(fd.get("uri") || el<HTMLInputElement>("#add-sub-uri").value || "");
    } else if (source === "file") {
      const file = el<HTMLInputElement>("#add-sub-file").files?.[0];
      if (!file) {
        showToast("Выберите файл подписки", true);
        return;
      }
      pickedFileName = file.name;
      content = await file.text();
    }
    const body = buildAddSubscriptionBody({
      name: String(fd.get("name") || ""),
      source,
      url: String(fd.get("url") || ""),
      content,
      fileName: pickedFileName,
      username: String(fd.get("ovpnUser") || ""),
      password: String(fd.get("ovpnPass") || ""),
      autoRefresh: auto,
      refreshIntervalMinutes: mins,
    });
    btn.disabled = true;
    try {
      const sub = await api<Subscription>("/api/subscriptions", {
        method: "POST",
        body: JSON.stringify(body),
      });
      form.reset();
      resetFilePicker();
      qrFileInput.value = "";
      qrFileName.textContent = "картинка не выбрана";
      setQrStatus("");
      el("#add-ovpn-auth").classList.add("hidden");
      el<HTMLInputElement>("#add-auto-refresh").checked = true;
      el<HTMLInputElement>("#add-refresh-minutes").value = "60";
      setAddSource("url");
      expandedSubId = sub.id;
      await loadSubscriptions();
      await expandSubscription(sub.id, true);
      const n = Number(sub.nodeCount) || 0;
      const skipped = Number(sub.skipped) || 0;
      if (n > 0 && skipped > 0) {
        showToast(`Загружено серверов: ${n}, пропущено: ${skipped}`);
      } else if (n > 0) {
        showToast(`Загружено серверов: ${n}`);
      } else {
        showToast("Подписка добавлена — выберите узел в списке");
      }
    } catch (err) {
      showToast(err instanceof Error ? err.message : "Ошибка", true);
    } finally {
      btn.disabled = false;
    }
  });

  el("#form-add-rule").addEventListener("submit", async (e) => {
    e.preventDefault();
    const fd = new FormData(e.target as HTMLFormElement);
    try {
      const result = await rulesController.add({
        pattern: String(fd.get("pattern") || "").trim(),
        path: fd.get("path") as RuleAction,
      });
      if (result) {
        showToast(ruleAdditionMessage(result));
      }
    } catch (error) {
      showToast(ruleMutationError(error, "add"), true);
    }
  });

  el("#form-auto-rule").addEventListener("submit", async (e) => {
    e.preventDefault();
    const form = e.target as HTMLFormElement;
    const fd = new FormData(form);
    const btn = el<HTMLButtonElement>("#btn-auto-rule");
    const url = String(fd.get("url") || "").trim();
    if (!url) return;
    if (btn.disabled) return;
    setRuleButtonPending(btn, true);
    try {
      const res = await api<AutoCheckResponse>("/api/rules/auto-check", {
        method: "POST",
        body: JSON.stringify({ url }),
      });
      await loadRules(true);
      const path = res.rule?.path || res.suggestedPath;
      const applied = res.reapplied ? " Конфиг VPN переприменён." : "";
      showToast(
        res.message || `Для ${res.host} выбран путь: ${path ? pathLabels[path] : "—"}.${applied}`,
        Boolean(res.message && !path),
      );
    } catch (err) {
      showToast(err instanceof Error ? err.message : "Ошибка авто-проверки", true);
    } finally {
      setRuleButtonPending(btn, false);
    }
  });

  for (const [selector, event] of [
    ["#rules-search", "input"],
    ["#rules-path-filter", "change"],
    ["#rules-enabled-filter", "change"],
  ]) {
    el(selector).addEventListener(event, () => {
      if (cachedRulesData) renderRules(cachedRulesData);
    });
  }

  const geoIPSettingsView = new GeoIPSettingsView(
    el("#geoip-settings"),
    { open: openModal, close: closeModal },
    showToast,
    () => loadRules(true),
  );
  new NetworkConnectionsView(el("#tab-apps"), showToast, () => loadRules(true), {
    open: openModal,
    close: closeModal,
  });
  new EventsView(el("#tab-events"), showToast, { open: openModal, close: closeModal });
  new DataTransferView(el("#tab-data"), { open: openModal, close: closeModal }, async () => {
    await geoIPSettingsView.load();
    rulesGroupsView?.dispose();
    rulesGroupsView = new RulesGroupsView(
      el("#rules-groups"),
      rulesStorage,
      openClearRulesModal,
      el<HTMLDetailsElement>("#app-rules-section"),
    );
    rulesSignature = "";
    await Promise.all([
      loadSubscriptions(),
      loadRules(true),
      refreshStatus(),
      autoRoutingController.refresh(),
    ]);
  });

  el("#form-probe").addEventListener("submit", async (e) => {
    e.preventDefault();
    const form = e.target as HTMLFormElement;
    const url = (new FormData(form).get("url") as string).trim();
    if (!url) return;

    const submitBtn = el<HTMLButtonElement>("#btn-probe-submit");
    submitBtn.disabled = true;
    showProbeLoading(url);

    try {
      const report = await api<SiteProbe>("/api/probe/site", {
        method: "POST",
        body: JSON.stringify({ url }),
      });
      renderProbeModal(report);
    } catch (err) {
      closeModal();
      showToast(err instanceof Error ? err.message : "Проверка не удалась", true);
    } finally {
      submitBtn.disabled = false;
    }
  });

  void checkApiVersion();

  const tick = async () => {
    if (await pingApi()) {
      await refreshStatus();
    }
  };
  tick();
  setInterval(tick, 5000);
  setInterval(() => {
    if (rulesTabActive()) {
      void loadRules();
    }
  }, 2000);
  loadSubscriptions();
  loadRules();
});
