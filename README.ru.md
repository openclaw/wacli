<div align="center">
  <picture>
    <source srcset="assets/banner-dark.png" media="(prefers-color-scheme: dark)"/>
    <source srcset="assets/banner-light.png" media="(prefers-color-scheme: light)"/>
    <img src="assets/banner-light.png" alt="Better-WA-CLI"/>
  </picture>

[![version](https://img.shields.io/badge/version-0.3.0-000000?style=flat&colorA=000000&colorB=000000)](FORK.md)
[![based on wacli](https://img.shields.io/badge/based%20on-openclaw%2Fwacli-000000?style=flat&colorA=000000&colorB=000000)](https://github.com/openclaw/wacli)
[![agent skill](https://img.shields.io/badge/agent-skill-000000?style=flat&colorA=000000&colorB=000000)](skills/better-wa-cli/SKILL.md)
[![platform](https://img.shields.io/badge/macOS-000000?style=flat&colorA=000000&colorB=000000&logo=apple)](#установка)
[![license](https://img.shields.io/badge/license-MIT-000000?style=flat&colorA=000000&colorB=000000)](LICENSE)

  <p>
    <a href="#установка">Установка</a> · <a href="skills/better-wa-cli/SKILL.md">Скилл</a> · <a href="FORK.md">Что меняет форк</a> · <a href="https://github.com/TheVilfer/better-wa-cli/issues">Issues</a> · <a href="README.md">English</a> · <a href="README.fr.md">Français</a> · <a href="README.es.md">Español</a>
  </p>
</div>

**Better-WA-CLI — CLI и скилл для работы ИИ-агентов с WhatsApp** (Claude Code, Codex и любой агент
с доступом к шеллу) на вашем собственном аккаунте: агент читает, ищет и отправляет сообщения, а
каждую отправку подтверждаете вы.

Это форк [`openclaw/wacli`](https://github.com/openclaw/wacli): связанное устройство на протоколе
WhatsApp Web (через [`whatsmeow`](https://github.com/tulir/whatsmeow)), которое зеркалит чаты в
локальную базу SQLite с полнотекстовым поиском. Команда по-прежнему `wacli`. Форк добавляет то, что
нужно агенту: защиту записи с вашим подтверждением, вход через браузер, которого агент не видит,
единый JSON для результатов и ошибок, компактный вывод и `inbox`. Младший брат
[better-tg-cli](https://github.com/TheVilfer/better-tg-cli) для Telegram.

```console
$ wacli inbox --limit 2 --per-chat 1
== Alice (2 unread) 15551234567@s.whatsapp.net
  11-30 18:02  Alice: see you at 7?
== Book club (5 unread) 120363012345678901@g.us
  11-30 17:40  Bob: chapter 3 by friday
$ wacli --read-only --json --compact inbox --limit 1 --per-chat 1 | jq -c '.data.chats[0].messages[0]'
{"chat":"15551234567@s.whatsapp.net","chat_name":"Alice","from":"15551234567@s.whatsapp.net","from_name":"Alice","id":"3EB0A1B2C3D4E5F6","text":"see you at 7?","ts":"2026-11-30T15:02:11Z"}
```

> [!WARNING]
> **Аккаунт ваш, и риск тоже.** Это неофициальный клиент: он входит как связанное устройство
> вашего телефона. Правила WhatsApp запрещают неофициальные и автоматические клиенты, а номера,
> похожие на ботов, банят: массовые и повторные отправки, сообщения незнакомым, новый номер, который
> сразу много делает. Пользуйтесь так, как пользовались бы WhatsApp сами, держите запись выключенной
> или в режиме `ask`, и прочитайте [FORK.md](FORK.md#threat-model-honest), прежде чем пускать агента
> писать. Авторы не отвечают за заблокированные номера.

**Содержание:** [Зачем](#зачем-better-wa-cli) · [Установка](#установка) · [Вход](#вход) · [Использование](#использование) · [Запись](#запись) · [Вопросы](#вопросы) · [Разработка](#разработка) · [Приватность](#приватность) · [Лицензия](#лицензия)

## Зачем Better-WA-CLI

Сделан для агентов:

- **Каждую отправку подтверждаете вы.** У каждой команды есть класс: чтение, локальная или
  исходящая. Исходящие действия (отправка, реакция, правка, удаление, пересылка, отметка
  прочитанным, управление группами, профиль, выход, `sync --webhook`) подчиняются выбранному режиму записи: `off` их отклоняет, `ask` показывает в окне подтверждения точное действие, получателя и
  весь текст и выполняет только после вашего «да», `on` выполняет сразу. Режим вступает в силу по кнопке «Сохранить» на странице настройки.
- **Без угадывания получателя.** Получатель — всегда JID или номер телефона. Имя контакта
  отклоняется (с подходящими вариантами, если имя находится), так что «Мама» не уйдёт не в тот чат.
- **Вход, которого агент не видит.** `wacli onboard` открывает одноразовую страницу на 127.0.0.1:
  там вы сканируете QR-код (он рисуется локально) или вводите код привязки, выбираете, сколько
  истории загрузить (около 3 месяцев, до года, до 3 лет или всю), ждёте синхронизации и выбираете
  режим записи. Агент получает только JSON-события: ни QR, ни кода, ни ваших
  сообщений.
- **Единый JSON.** С `--json` любой исход — один конверт в stdout, успех или ошибка, со стабильным
  `error_code`, подсказкой `hint` и вариантами `candidates`, если имя неоднозначно. Коды выхода
  различают ошибку команды (2), отказ (3), выключенную запись (4) и отсутствие входа (5).
- **Экономный вывод.** `--compact` превращает каждое сообщение в короткий объект (`id`, `chat`,
  `from`, `from_name`, `ts`, `text`) с именами отправителей из контактов и без пустых полей,
  `--max-text` обрезает длинные тексты. `inbox` отдаёт непрочитанные чаты с последними
  сообщениями за один вызов: около 17 КБ на 20 чатов вместо 46 КБ.
- **Чтение ничего не меняет.** Чтение идёт из локального зеркала и ничего не отмечает прочитанным.
  `--read-only` отклоняет любую запись, локальную или исходящую.

### Сравнение с исходным wacli

|                          | Better-WA-CLI                                        | [openclaw/wacli](https://github.com/openclaw/wacli) |
| ------------------------ | ---------------------------------------------------- | --------------------------------------------------- |
| Отправка агентом         | off / ask (окно подтверждения на каждое действие) / on       | всегда можно, если нет `--read-only`                |
| Получатель               | только JID или номер                                 | номер, JID или нечёткое имя контакта или чата       |
| Вход                     | страница в браузере на 127.0.0.1 или `wacli auth`    | QR в терминале (`wacli auth`)                       |
| Ошибки в JSON            | один конверт в stdout, `error_code`, коды выхода     | JSON в stderr, код 1                                |
| JSON сообщений           | полный или `--compact` (примерно втрое меньше)       | полные записи в PascalCase                          |
| Обзор непрочитанного     | `wacli inbox`                                        | `chats list --unread` + `messages list` на каждый чат |
| Скилл для агента         | [`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md) | нет                                              |

Всё остальное (синхронизация, догрузка истории, поиск, медиа, группы, каналы, опросы, аккаунты) —
исходный wacli без изменений. Форк следует за оригиналом; как сливать обновления, описано в
[FORK.md](FORK.md).

## Установка

macOS и Linux, arm64 и x64:

```bash
brew install thevilfer/tap/better-wa-cli
```

Без Homebrew и sudo: `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` кладёт `wacli` в `~/.local/bin`, предварительно сверив SHA-256
(`BWA_VERSION=0.3.0` фиксирует версию, `BWA_INSTALL_DIR` задаёт другую папку). Потом выполните
`wacli --version`: должно быть `better-wa-cli 0.3.0 (wacli 0.26.1)`.

Если стоял исходный wacli из Homebrew, сначала удалите его (`brew uninstall wacli`): в нём нет
защиты записи, а скилл проверяет, что `wacli --version` начинается с `better-wa-cli`.
Существующее хранилище в `~/.wacli` продолжит работать.

| Где | Что ставится | Как |
| --- | --- | --- |
| [Homebrew](https://github.com/TheVilfer/homebrew-tap) | CLI | `brew install thevilfer/tap/better-wa-cli` |
| `install.sh` | CLI в `~/.local/bin` | `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` |
| [GitHub Releases](https://github.com/TheVilfer/better-wa-cli/releases) | архивы и `SHA256SUMS` | скачать вручную |
| Плагин Claude Code | скилл | `/plugin install better-wa-cli --marketplace TheVilfer/better-wa-cli` |
| Плагин Codex | скилл | `codex plugin marketplace add TheVilfer/better-wa-cli`, затем `codex plugin add better-wa-cli@better-wa-cli` |
| [skills CLI](https://skills.sh) | скилл для Cursor, Gemini CLI, OpenCode и других | `npx skills add TheVilfer/better-wa-cli --skill better-wa-cli` |
| Из исходников | CLI | см. [Разработка](#разработка) |

### Как скилл для агента

Скилл ([`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md)) учит любого агента с шеллом
пользоваться CLI безопасно: проверять свежесть зеркала, читать с `--compact`, никогда самому не
менять режим записи, писать только по JID, не нажимать окно подтверждения и избегать того, за что
банят. Плагины выше несут только скилл, CLI ставится отдельно. Если работаете из клона, лучше
подключите скилл ссылкой, тогда он обновляется вместе с `git pull`:

```bash
ln -sfn "$PWD/skills/better-wa-cli" ~/.claude/skills/better-wa-cli   # Claude Code
ln -sfn "$PWD/skills/better-wa-cli" ~/.codex/skills/better-wa-cli    # Codex
```

## Вход

**Через агента** (проще всего): попросите его настроить WhatsApp или запустите `wacli onboard`
сами. Откроется страница на 127.0.0.1, где вы:

1. выбираете QR-код или код привязки по номеру;
2. на телефоне открываете WhatsApp → Настройки → Связанные устройства → Привязка устройства и
   сканируете код или вводите его;
3. ждёте первой синхронизации истории;
4. выбираете режим записи: выключено, спрашивать каждый раз или писать свободно (час, день, неделю
   или пока не поменяете).

Агент только запускает команду и ждёт `done`. Страница отвечает только по случайному секретному
пути, проверяет Host и Origin, ничего не грузит из интернета и закрывается, когда вы закончили. Она говорит на английском,
русском, французском или испанском — по языку браузера.

**Через агента, без браузера:** агент запускает `wacli --events auth --phone <ваш номер>` и
присылает в чат 8-значный код привязки, или запускает `wacli --events auth --qr-format png` и
даёт путь к картинке с QR. И то и другое привязывает только этот компьютер, поэтому передавать
их через чат безопасно. **В своём терминале:** `wacli auth` рисует QR прямо там. После этого
откройте страницу настройки. Для привязанного аккаунта она сразу покажет выбор режима.

Сессия лежит в `~/.wacli/session.db` (файл доступен только владельцу), режим записи на macOS — в `~/.wacli/write-mode`. Телефон должен выходить в сеть хотя бы раз в ~14 дней, иначе
WhatsApp отвяжет устройство.

## Использование

```bash
wacli sync --once --presence-mode quiet       # обновить зеркало (~30 с); quiet сохраняет уведомления на телефоне
wacli sync --follow --presence-mode quiet     # или держать его свежим постоянно, в видимой вкладке терминала

wacli inbox --limit 20 --per-chat 5           # непрочитанные чаты с последними сообщениями
wacli chats list --query "Nora"               # найти чат и его JID
wacli contacts search "Nora"
wacli messages list --chat 15551234567@s.whatsapp.net --limit 15 --after 2026-11-30
wacli messages search "invoice" --has-media --type document
wacli messages context --chat <jid> --id <msg-id> --before 3 --after 3
wacli media download --chat <jid> --id <msg-id>
wacli history backfill --chat <jid>           # попросить у телефона более старые сообщения

wacli write-access                            # текущий режим
wacli send text --to 15551234567@s.whatsapp.net --message 'on my way'
wacli send text --to <jid> --message 'got it' --reply-to <msg-id>
wacli send react --to <jid> --id <msg-id> --reaction '👍'
wacli send file --to <jid> --file ./invoice.pdf
```

Агентам — `--read-only --json --compact --max-text 500` к каждому чтению. Ошибка выглядит так:

```console
$ wacli --json send text --to Mom --message 'hi'
{"success":false,"data":null,"error":"--to \"Mom\" is a name: pass a JID or a +E164 phone number (find it with `wacli chats list --query` or `wacli contacts search`)","error_code":"ambiguous_recipient","hint":"find the JID with `wacli --read-only --json chats list --query <name>` or `contacts search <name>` and pass it"}
$ echo $?
2
```

| Код | Что значит | `error_code` |
| --- | ---------- | ------------ |
| 0 | всё хорошо | |
| 1 | другая ошибка | `not_found`, `store_locked`, `timeout`, `error` |
| 2 | неверная команда или получатель не JID | `usage`, `ambiguous_recipient`, `too_long_to_review` |
| 3 | вы отказали или спросить было негде | `denied`, `no_human_channel` |
| 4 | запись выключена или `--read-only` | `writes_off`, `read_only` |
| 5 | аккаунт не привязан | `not_logged_in`, `logged_out` |

`wacli help <группа> <команда>` покажет все флаги. Справочные файлы скилла объясняют то, чего нет
в списке флагов: [чтение](skills/better-wa-cli/reading.md) (формы JSON, правила поиска, страницы)
и [установка и неполадки](skills/better-wa-cli/setup.md). Документация оригинала по каждой команде —
в [docs/](docs/overview.md).

## Запись

```bash
wacli write-access          # off | ask | on
wacli write-access ask      # каждое действие ждёт вашего «да» в окне
wacli write-access on --for 1h
wacli write-access off
```

- **off** (по умолчанию): любое исходящее действие завершается с кодом 4. Чтение, синхронизация и
  локальная уборка работают.
- **ask**: команда агента открывает окно подтверждения с действием, получателем (имя и JID) и полным
  текстом; выполняется, только когда вы нажмёте кнопку, и сдаётся через 90 секунд. Тексты длиннее
  1500 символов отклоняются: такое в окне никто не дочитает.
- **on**: действия выполняются без вопросов, столько, сколько задано в `--for`.

В браузере достаточно нажать «Сохранить». При включении записи через CLI запрашивается отдельное подтверждение. Защита не даёт добросовестному агенту
действовать без вас, но не остановит процесс, который атакует её намеренно (файл сессии не
зашифрован, локальный процесс может изменить файл режима). Подробности и план, как это закрыть, — в
[FORK.md](FORK.md#threat-model-honest).

## Вопросы

**Заблокирует ли WhatsApp мой номер?**
Может. Правила WhatsApp не разрешают неофициальные клиенты, и он следит за поведением, похожим на
бота: массовые и повторные отправки, сообщения тем, кто вам не писал, много действий за короткое
время, новые номера. Безопаснее всего читать и изредка писать так, как написали бы сами. Скилл
запрещает агентам массовые рассылки, циклы по получателям и автоповторы.

**Это бот или WhatsApp Business API?**
Ни то ни другое. Это связанное устройство вашего телефона, как WhatsApp Web, и оно видит то же, что
и вы.

**Может ли агент отправлять сообщения сам?**
Не в режимах `off` и `ask`: в `ask` каждое действие ждёт вашего нажатия в окне подтверждения, на которое
агент не может ответить из шелла, а скилл запрещает ему нажимать его через GUI-инструменты.
Включить `on` может тот, кто управляет страницей настройки. В режиме `on` агент отправляет без вопросов, пока
не истечёт заданное время.

**Чтение отмечает сообщения прочитанными?**
Нет. Чтение идёт из локального зеркала. Отметки о прочтении отправляет только
`wacli chats mark-read`, и это исходящее действие за защитой.

**Почему на телефоне пропали уведомления?**
Обычный `wacli sync` показывает вас в сети, и WhatsApp глушит телефон. Всегда добавляйте
`--presence-mode quiet`.

**Можно несколько аккаунтов?**
Попросите агента подключить рабочий WhatsApp. Он откроет страницу привязки через `wacli --account work onboard`.
Затем попросите «покажи рабочий инбокс» — агент прочитает его через `wacli --account work inbox`.

**Работает ли на Linux или Windows?**
Linux x64/arm64 и Windows x64 поддерживают привязку через браузер, отдельные инбоксы и все три режима записи. В режиме `ask` каждое действие открывает одноразовую страницу в браузере компьютера с CLI. Без подтверждения действие отменяется. Для Windows скачайте ZIP из [релиза](https://github.com/TheVilfer/better-wa-cli/releases/latest) и распакуйте `wacli.exe`.

**Как обновиться?**
`brew upgrade better-wa-cli` или ещё раз строка с `install.sh`. Плагин обновляется через меню
плагинов агента. Из клона: `git pull && pnpm build`.

## Разработка

Для сборки из исходников нужны Go 1.27+, компилятор C, Node.js 24+ и pnpm:

```bash
git clone https://github.com/TheVilfer/better-wa-cli && cd better-wa-cli
pnpm install --frozen-lockfile
pnpm build                                    # → dist/wacli, с поиском FTS5
ln -sfn "$PWD/dist/wacli" ~/.local/bin/wacli
```

Проверки, через которые проходит каждое изменение:

```bash
GOWORK=off pnpm format:check && GOWORK=off pnpm lint && GOWORK=off pnpm lint:deadcode \
  && GOWORK=off pnpm test && GOWORK=off pnpm build && pnpm docs:site && git diff --check
```

Это проверки оригинала, через них проходит каждое изменение. [AGENTS.md](AGENTS.md) описывает
код, [FORK.md](FORK.md) перечисляет все файлы, которые трогает форк, и как сливать обновления.

## Удаление

1. На телефоне: WhatsApp → Настройки → Связанные устройства → нажмите на устройство → Выйти.
2. Удалите хранилище: `rm -rf ~/.wacli` (и хранилища именованных аккаунтов, если добавляли).
3. Если пользовались версией с Keychain, удалите старую настройку: `security delete-generic-password -s better-wa-cli -a write-mode`.
4. Удалите CLI: `brew uninstall better-wa-cli` или `rm ~/.local/bin/wacli` после `install.sh`.
5. Удалите скилл: плагин — в самом агенте, ссылки — `rm ~/.claude/skills/better-wa-cli ~/.codex/skills/better-wa-cli`.

## Приватность

Никакой аналитики. CLI общается только с серверами WhatsApp. Ваши сообщения остаются в локальной
базе SQLite на вашем компьютере, страница входа отдаётся с 127.0.0.1 и ничего не грузит из
интернета.

## Лицензия

MIT, см. [LICENSE](LICENSE). Основан на [openclaw/wacli](https://github.com/openclaw/wacli),
который создал [@steipete](https://github.com/steipete) и поддерживает
[@dinakars777](https://github.com/dinakars777); тот, в свою очередь, вдохновлён
[`whatsapp-cli`](https://github.com/vicentereig/whatsapp-cli) Висенте Рейга. Проект не связан с
WhatsApp и Meta и не одобрен ими; «WhatsApp» — товарный знак своего владельца.
