import { invoke, isTauri } from "@tauri-apps/api/core";
import { api, ApiError } from "./api";
import {
  acceptImportedUI,
  applyAndReconcile,
  ImportOutcomeUnknown,
  maxBackupBytes,
  previewMarkup,
  readTransferUI,
  validExportPassword,
  type DataFile,
  type DataPreview,
  type DataState,
} from "./data-transfer";
import type { EventRetentionModal } from "./events-retention";
import { escapeHtml } from "./ui-labels";

export async function saveDataFile(data: DataFile): Promise<string> {
  if (isTauri())
    return `Копия сохранена: ${await invoke<string>("save_data_export", { content: data.file })}`;
  const url = URL.createObjectURL(new Blob([data.file], { type: "application/json" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = data.fileName;
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 60000);
  return "Копия передана браузеру для скачивания";
}

export class DataTransferView {
  private preview: DataPreview | null = null;
  private busy = false;
  private unresolved = "";
  private recoveryNeeded = false;
  private fileRevision = 0;
  constructor(
    private readonly root: HTMLElement,
    private readonly modal: EventRetentionModal,
    private readonly refresh: () => Promise<void>,
  ) {
    this.q<HTMLFormElement>("#data-export-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void this.export();
    });
    this.q<HTMLFormElement>("#data-import-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void this.inspect();
    });
    this.q("#data-file-button").addEventListener("click", () =>
      this.q<HTMLInputElement>("#data-file").click(),
    );
    this.q<HTMLInputElement>("#data-file").addEventListener("change", () => {
      this.fileRevision++;
      this.cancel();
      this.q("#data-file-name").textContent =
        this.q<HTMLInputElement>("#data-file").files?.[0]?.name ?? "Файл не выбран";
    });
    this.q("#data-import-password").addEventListener("input", () => {
      this.fileRevision++;
      this.cancel();
    });
    this.q("#data-cancel").addEventListener("click", () => this.cancel(true));
    this.q("#data-apply").addEventListener("click", () => void this.confirm());
    this.q("#data-state-retry").addEventListener("click", () => void this.reconcile(true));
    this.q("#data-backups-refresh").addEventListener("click", () => void this.backups());
    new MutationObserver(() => {
      if (root.classList.contains("active")) {
        void this.reconcile();
        void this.backups();
      }
    }).observe(root, { attributes: true, attributeFilter: ["class"] });
    void this.reconcile();
  }
  private q<T extends HTMLElement = HTMLElement>(selector: string): T {
    return this.root.querySelector<T>(selector)!;
  }
  private status(message: string, error = false) {
    const node = this.q("#data-status");
    node.textContent = message;
    node.classList.toggle("err", error);
  }
  private pending(value: boolean) {
    this.busy = value;
    this.q("#data-recovery").hidden = !this.unresolved && !this.recoveryNeeded;
    this.q("#data-recovery-help").textContent = this.unresolved
      ? "Связь прервалась во время импорта. Проверка уточнит его результат без повторного применения данных."
      : "Не удалось получить состояние импорта или восстановить настройки интерфейса. Проверка повторит только этот шаг.";
    this.root.setAttribute("aria-busy", String(value));
    this.root
      .querySelectorAll<HTMLInputElement | HTMLButtonElement>("input,button")
      .forEach((control) => {
        control.disabled = value || Boolean(this.unresolved && control.id !== "data-state-retry");
      });
  }
  private ui() {
    return readTransferUI(localStorage);
  }
  private cancel(clear = false) {
    if (this.busy || this.unresolved) return;
    if (this.preview)
      void api(`/api/data/preview/${encodeURIComponent(this.preview.token)}`, {
        method: "DELETE",
      }).catch(() => {});
    this.preview = null;
    this.q("#data-preview").hidden = true;
    if (clear) {
      this.q<HTMLInputElement>("#data-import-password").value = "";
      this.status("Предпросмотр закрыт. Данные не изменены.");
    }
  }
  private async export() {
    if (this.busy || this.unresolved) return;
    const password = this.q<HTMLInputElement>("#data-export-password").value;
    if (!validExportPassword(password, this.q<HTMLInputElement>("#data-export-repeat").value)) {
      this.status("Укажите одинаковый пароль не короче 8 символов в обоих полях.", true);
      return;
    }
    this.pending(true);
    this.status("Готовим зашифрованную копию…");
    try {
      const data = await api<DataFile>("/api/data/export", {
        method: "POST",
        body: JSON.stringify({ password, uiPreferences: this.ui() }),
      });
      this.status(await saveDataFile(data));
      this.q<HTMLFormElement>("#data-export-form").reset();
    } catch (error) {
      this.status(
        error instanceof ApiError
          ? error.message
          : "Не удалось сохранить копию. Проверьте API и доступ к папке «Загрузки».",
        true,
      );
    } finally {
      this.pending(false);
    }
  }
  private async inspect() {
    if (this.busy || this.unresolved) return;
    this.cancel();
    const file = this.q<HTMLInputElement>("#data-file").files?.[0];
    if (!file || file.size > maxBackupBytes) {
      this.status("Выберите файл .routebox размером до 12 МиБ.", true);
      return;
    }
    const revision = this.fileRevision;
    this.pending(true);
    this.status("Читаем копию и сравниваем данные…");
    try {
      const preview = await api<DataPreview>("/api/data/preview", {
        method: "POST",
        body: JSON.stringify({
          file: await file.text(),
          password: this.q<HTMLInputElement>("#data-import-password").value,
          uiPreferences: this.ui(),
        }),
      });
      if (revision !== this.fileRevision) return;
      this.preview = preview;
      this.q("#data-preview-content").innerHTML = previewMarkup(preview);
      this.q("#data-preview").hidden = false;
      this.status("Предпросмотр готов. До подтверждения данные не меняются.");
      this.q("#data-preview").scrollIntoView({ block: "nearest", behavior: "smooth" });
    } catch (error) {
      this.status(
        error instanceof ApiError
          ? error.message
          : "Не удалось проверить копию. Проверьте связь с API и доступ к хранилищу интерфейса.",
        true,
      );
    } finally {
      this.pending(false);
    }
  }
  private async confirm() {
    if (this.busy || this.unresolved || !this.preview) return;
    const preview = this.preview;
    this.pending(true);
    const confirmed = await new Promise<boolean>((resolve) => {
      let yes = false;
      this.modal.open(
        "Заменить данные приложения?",
        `<p>Текущие правила, подписки, профили и переносимые настройки будут заменены данными из копии.</p><p>${preview.requiresReconnect ? "VPN может переподключиться." : "Выключенный VPN останется выключенным."} Лимит истории станет ${preview.changes.eventHistoryLimit}; записи сверх лимита удалятся.</p><p class="muted">Перед заменой сохраним зашифрованную копию текущих данных. Её пароль — тот же, что у импортируемого файла.</p><div class="rules-clear-actions"><button id="data-confirm-cancel" class="secondary">Отмена</button><button id="data-confirm-yes" class="secondary btn-danger">Заменить и применить</button></div>`,
        () => resolve(yes),
      );
      document
        .querySelector<HTMLButtonElement>("#data-confirm-cancel")!
        .addEventListener("click", this.modal.close);
      document
        .querySelector<HTMLButtonElement>("#data-confirm-yes")!
        .addEventListener("click", () => {
          yes = true;
          this.modal.close();
        });
      document.querySelector<HTMLButtonElement>("#data-confirm-cancel")!.focus();
    });
    if (!confirmed) {
      this.pending(false);
      return;
    }
    this.status("Сохраняем резервную копию и применяем импорт…");
    try {
      const state = await applyAndReconcile(
        preview.token,
        () =>
          api<DataState>("/api/data/import", {
            method: "POST",
            body: JSON.stringify({
              token: preview.token,
              password: this.q<HTMLInputElement>("#data-import-password").value,
              uiPreferences: this.ui(),
              confirmReplace: true,
            }),
          }),
        () => api<DataState>("/api/data/state"),
      );
      await this.accept(state);
    } catch (error) {
      if (error instanceof ImportOutcomeUnknown) this.unresolved = preview.token;
      this.status(
        error instanceof ApiError || error instanceof ImportOutcomeUnknown
          ? error.message
          : "Импорт не подтверждён. Проверьте диагностику конфигурации и резервные копии.",
        true,
      );
      await this.backups();
    } finally {
      this.pending(false);
    }
  }
  private async accept(state: DataState) {
    this.unresolved = "";
    let uiFailed = false;
    try {
      acceptImportedUI(state, localStorage);
    } catch {
      uiFailed = true;
    }
    try {
      await this.refresh();
    } catch {
      /* Backend import already completed; do not report a rollback. */
    }
    this.recoveryNeeded = uiFailed;
    this.preview = null;
    this.q("#data-preview").hidden = true;
    this.q<HTMLFormElement>("#data-import-form").reset();
    this.q("#data-file-name").textContent = "Файл не выбран";
    this.status(
      uiFailed
        ? "Данные применены. Не удалось сохранить настройки интерфейса — нажмите «Проверить статус импорта» для повтора."
        : "Данные применены. Резервная копия прежних данных доступна ниже.",
      uiFailed,
    );
    await this.backups();
  }
  private async reconcile(manual = false) {
    if (this.busy) return;
    this.pending(true);
    try {
      const state = await api<DataState>("/api/data/state");
      this.recoveryNeeded = false;
      if (this.unresolved) {
        if (state.importId === this.unresolved) await this.accept(state);
        else {
          this.unresolved = "";
          this.preview = null;
          this.q("#data-preview").hidden = true;
          this.status(
            "Импорт не завершился. Проверьте диагностику и постройте предпросмотр заново.",
            true,
          );
        }
      } else if (state.importId) {
        try {
          if (acceptImportedUI(state, localStorage)) {
            await this.refresh();
            this.status("Импортированные настройки интерфейса восстановлены.");
          } else if (manual) {
            this.status("Последний импорт завершён. Данные повторно не применялись.");
          }
        } catch {
          this.recoveryNeeded = true;
          this.status(
            "Не удалось восстановить настройки интерфейса. Разрешите локальное хранилище и проверьте результат снова.",
            true,
          );
        }
      } else if (manual) {
        this.status("Импорт ещё не выполнялся. Выберите копию и нажмите «Проверить изменения».");
      }
    } catch {
      this.recoveryNeeded = true;
      this.status("Не удалось получить состояние переноса. Проверьте связь с API.", true);
    } finally {
      this.pending(false);
    }
  }
  private async backups() {
    try {
      const backups = await api<{ id: string; createdAt: string }[]>("/api/data/backups");
      const list = this.q("#data-backups");
      list.innerHTML =
        backups
          .map(
            (item) =>
              `<li><span>${escapeHtml(new Date(item.createdAt).toLocaleString("ru-RU"))}</span><button class="secondary small" data-backup="${escapeHtml(item.id)}">Сохранить копию</button></li>`,
          )
          .join("") || '<li class="muted">Копий перед импортом пока нет.</li>';
      list.querySelectorAll<HTMLButtonElement>("[data-backup]").forEach((button) => {
        button.disabled = this.busy;
        button.addEventListener("click", () => void this.download(button.dataset.backup!));
      });
    } catch {
      this.q("#data-backups").textContent = "Не удалось загрузить резервные копии.";
    }
  }
  private async download(id: string) {
    if (this.busy || this.unresolved) return;
    this.pending(true);
    try {
      this.status(
        await saveDataFile(await api<DataFile>(`/api/data/backups/${encodeURIComponent(id)}`)),
      );
    } catch {
      this.status("Не удалось сохранить резервную копию. Проверьте API и папку «Загрузки».", true);
    } finally {
      this.pending(false);
    }
  }
}
