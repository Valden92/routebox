# Архитектура и контракты Router BOX

Область: предметная модель, сетевые ограничения, sing-box/NM/polkit и совместимость API.

## Архитектура и критичные ограничения

- Tauri + vanilla TypeScript/Vite обращается к Go-демону на `127.0.0.1:47891`.
  Демон управляет sing-box. Обычное закрытие UI завершает подтверждённый процесс
  демона через SIGTERM и ждёт выхода/очистки его сетевых ресурсов; не останавливает
  независимый системный VPN. При ошибке закрытия UI остаётся видимым с уведомлением.
  Трея, фонового режима и systemd-сервиса в текущем сценарии нет.
  Владение демоном проверяется до побочных эффектов через
  `/run/user/<uid>/routebox-daemon.lock`; UI использует pidfd для защиты от PID reuse.
  Запуск второго UI для проверки не считать безопасным по умолчанию.
- Три пути: `direct` — основной интерфейс; `work` — системный VPN NetworkManager
  (обычно профиль `PTsecurity`, `tun0`); `personal` — личный VPN через sing-box.
  Системный VPN подключает и отключает только ОС. API использует `systemVpn`,
  мигрирует старое `workVpn`; не возвращать `POST /api/work-vpn/*`.
- `tun100` — постоянно работающий маршрутизатор. Выключение личного VPN отключает
  его выход `proxy`, но оставляет маршрутизацию. `running` личного VPN и
  `routingRunning` — разные состояния. `ensureRouter` перезапускает sing-box;
  connect/disconnect/reapply и смена узла могут вызывать его. Правки правил
  и фоновое обучение публикуют локальные rule-set без остановки процесса;
  при ошибке этого пути нельзя подменять его перезапуском.
- Coexist при активном системном VPN: `route_address` из двух IPv4 `/1`,
  `exclude_interface` для системного TUN, outbound `work`, корпоративный DNS
  `dns-work` и обязательный `hijack-dns`. Не перехватывать системный VPN.
  Режим меняется и фоновым watcher; `configMode`/`configFileMode`/`configStale`
  показывают соответствие режима на диске. Stale сам по себе не разрешает reapply.
- Пользовательские данные: `~/.config/vpn-router/`; основные файлы —
  `settings.json`, `sing-box.json`, `sing-box.log`, `subscriptions/`.
  PID демона — `.daemon.pid` в checkout. Не редактировать их ради тестов.
- `HostReady()` — `internal/singbox/host_setup.go`; проверка NM — `host_linux.go`.
  NM должен игнорировать только `tun100`, сохраняя управление системным TUN/MFA.
  Не добавлять широкие polkit-разрешения `set-default-route`.
- Recover и `vpn-router-netclean` изменяют таблицы/правила маршрутизации хоста.
  Не запускать их для профилактики, проверки или завершения пробного экземпляра.

Команды ручного запуска — в [README](../../README.md), типовые симптомы —
в [USAGE.md](../USAGE.md). Подробные контракты применения и жизненного цикла —
в [ARCHITECTURE.md](../ARCHITECTURE.md), защита API и совместимость TLS —
в [SECURITY.md](../SECURITY.md).
Наличие там `make dev`, `make stop`, `make sync` и `make recover-network`
не отменяет обязательного согласования воздействия на действующее соединение.

---

## Контракты изменений

- **Системный VPN:** только чтение статуса; не возвращать connect/disconnect API.
- **Coexist:** любое изменение `WriteConfig` — проверить `coexist_linux_test.go` и `config_validate.go`.
- **OpenVPN:** только inline certs в `.ovpn`; endpoint `openvpn-client` с `tag: proxy`, `system: false`, `route_no_pull: true`, `mtu: 1400`. Нужен sing-box **1.14+** (beta pin в `SING_BOX_VERSION`). TUN: `dns_mode: disabled`, `stack: system`, `mtu: 1400`, на Linux `auto_redirect: true` и `strict_route: false` (иначе SO_BINDTODEVICE/`bind_interface` зацикливается).
- **Polkit/NM:** изменения в `scripts/` требуют bump stamp в `configure-host-inner.sh` (сейчас **v7**: + `vpn-router-netclean` setcap).
- **API version:** при ломающих изменениях API — увеличить `apiVersion` в `server.go` и типы в `desktop/src/api.ts`.

API v11 (граница доступа с v7): производственный HTTP-обработчик в `cmd/daemon/main.go` обязательно
обёрнут в `LocalAccess.Handler` (loopback, Origin/Host, Bearer-токен). Не публиковать
роутер в обход этой границы. `NewTestServer` создаёт обработчики без фоновых задач
для компонентных тестов; тесты защиты отдельно оборачивают его тем же `LocalAccess`.
Секрет читается нативной командой Tauri из приватного файла, не выдаётся по HTTP.

### Где искать по задаче

| Задача | Файлы |
|--------|-------|
| Личный VPN connect/disconnect | `internal/api/personal.go`, `internal/singbox/manager.go` |
| Coexist + маршруты | `internal/singbox/coexist_linux.go`, `manager.go`, `routes_linux.go` |
| Статус системного VPN | `internal/nm/workvpn.go`, `server.go` → `status()` |
| UI карточки | `desktop/src/main.ts`, `desktop/index.html` |
| Подписки/узлы | `internal/subscription/`, `internal/api/server.go` |
| Автовыбор узла по сайтам | `internal/api/autoselect.go`, `internal/singbox/probeconfig.go`, `desktop/src/autoselect.ts` |
| Пинг без work VPN | `internal/ping/`, `internal/network/bind_linux.go` |
| Идеи фич / бэклог | `docs/ROADMAP.md` (приоритеты); детали 3x-ui — `docs/research/3x-ui-client-ideas.md` |

API v9 добавляет действие `block` для правил приложений и подтверждаемый
`POST /api/connection-rules`. Запрет приложения важнее разрешающих доменных
маршрутов; защита транспорта самого Router BOX обязательна при сохранении,
компиляции и переносе настроек. Снятие запрета отключает только выбранное правило
с проверкой его снимка; прежние маршруты сохраняются. Изменения публикуются
в локальные rule-set без перезапуска ядра.

API v11: сохранение GeoIP (`PUT /api/geoip`) меняет только политику, не правила
и не сетевую конфигурацию. Неизвестная страна не совпадает с country-условиями.
`POST /api/geoip/review` отдельно проверяет существующие правила (apply/restore);
`POST /api/geoip/review/apply` подтверждает одноразовый замороженный предпросмотр,
привязанный к снимку маршрутов, политики и базы; stale/expired -> 409.
Восстановление доступно только auto-правилам с GeoIPDisabled или сохранённой
причиной GeoIP-отключения. Явное ручное изменение снимает эту отметку. Фоновая
проверка её не стирает. Публикация подтверждённых изменений — без рестарта ядра.
Политика переносится полным импортом/экспортом; историческая география не заменяет
актуальные данные. `/api/rules/clear` принимает source apps и только подтверждённые IDs.
