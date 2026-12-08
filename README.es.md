<div align="center">
  <picture>
    <source srcset="assets/banner-dark.png" media="(prefers-color-scheme: dark)"/>
    <source srcset="assets/banner-light.png" media="(prefers-color-scheme: light)"/>
    <img src="assets/banner-light.png" alt="Better-WA-CLI"/>
  </picture>

[![version](https://img.shields.io/badge/version-0.3.0-000000?style=flat&colorA=000000&colorB=000000)](FORK.md)
[![based on wacli](https://img.shields.io/badge/based%20on-openclaw%2Fwacli-000000?style=flat&colorA=000000&colorB=000000)](https://github.com/openclaw/wacli)
[![agent skill](https://img.shields.io/badge/agent-skill-000000?style=flat&colorA=000000&colorB=000000)](skills/better-wa-cli/SKILL.md)
[![platform](https://img.shields.io/badge/macOS-000000?style=flat&colorA=000000&colorB=000000&logo=apple)](#instalación)
[![license](https://img.shields.io/badge/license-MIT-000000?style=flat&colorA=000000&colorB=000000)](LICENSE)

  <p>
    <a href="#instalación">Instalación</a> · <a href="skills/better-wa-cli/SKILL.md">Skill</a> · <a href="FORK.md">Qué cambia el fork</a> · <a href="https://github.com/TheVilfer/better-wa-cli/issues">Issues</a> · <a href="README.md">English</a> · <a href="README.ru.md">Русский</a> · <a href="README.fr.md">Français</a>
  </p>
</div>

**Better-WA-CLI es una CLI de WhatsApp y un skill para agentes de IA** (Claude Code, Codex y
cualquier agente con shell) que funciona en tu propia cuenta de WhatsApp: los agentes leen, buscan y
envían mensajes, y tú apruebas cada envío.

Es un fork de [`openclaw/wacli`](https://github.com/openclaw/wacli): un dispositivo vinculado sobre
el protocolo de WhatsApp Web (a través de [`whatsmeow`](https://github.com/tulir/whatsmeow)) que
copia tus chats en una base SQLite local con búsqueda de texto completo. El comando sigue siendo
`wacli`. El fork añade lo que necesita un agente: un bloqueo de escritura con tu aprobación, un
inicio de sesión en el navegador que el agente nunca ve, un solo formato JSON para resultados y
errores, salida compacta e `inbox`. El hermano pequeño de
[better-tg-cli](https://github.com/TheVilfer/better-tg-cli) para Telegram.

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
> **Tu cuenta, tu riesgo.** Es un cliente no oficial: inicia sesión como dispositivo vinculado de tu
> teléfono. Las condiciones de WhatsApp no permiten clientes no oficiales ni automatizados, y
> WhatsApp bloquea los números que parecen bots: envíos masivos o repetidos, mensajes a
> desconocidos, números nuevos que hacen mucho de golpe. Úsalo como usarías WhatsApp tú mismo,
> mantén la escritura apagada o en modo `ask`, y lee [FORK.md](FORK.md#threat-model-honest) antes de
> dejar escribir a un agente. Los autores no se hacen responsables de números bloqueados.

**Contenido:** [Por qué](#por-qué-better-wa-cli) · [Instalación](#instalación) · [Inicio de sesión](#inicio-de-sesión) · [Uso](#uso) · [Escritura](#escritura) · [Preguntas frecuentes](#preguntas-frecuentes) · [Desarrollo](#desarrollo) · [Privacidad](#privacidad) · [Licencia](#licencia)

## Por qué Better-WA-CLI

Hecho para agentes:

- **Tú apruebas cada envío.** Cada comando tiene una clase: lectura, local o saliente. Las acciones
  salientes (enviar, reaccionar, editar, borrar, reenviar, marcar como leído, administrar grupos,
  perfil, cerrar sesión, `sync --webhook`) siguen un modo de escritura guardado en el equipo: `off` las rechaza, `ask` muestra la acción exacta, el destinatario y el texto completo en
  una ventana de confirmación y la ejecuta solo tras tu sí, `on` las ejecuta. Elige el modo en la página de configuración y pulsa Guardar.
- **Sin adivinar el destinatario.** El destinatario es siempre un JID o un número de teléfono. Un
  nombre de contacto se rechaza (con los candidatos que coinciden, si el nombre se encuentra), así
  que «Mamá» nunca acaba en el chat equivocado.
- **Un inicio de sesión que el agente no ve.** `wacli onboard` abre una página de un solo uso en
  127.0.0.1: ahí escaneas el código QR (generado en local) o escribes un código de vinculación,
  esperas a que se sincronice el historial y eliges el modo de escritura. El agente solo recibe
  eventos JSON: ni el QR, ni el código, ni tus mensajes.
- **Un solo formato JSON.** Con `--json`, cada resultado es un único sobre en stdout, éxito o error,
  con un `error_code` estable, un `hint` con el siguiente paso y `candidates` cuando un nombre es
  ambiguo. Los códigos de salida distinguen error de uso (2), rechazo (3), escritura apagada (4) y
  cuenta no vinculada (5).
- **Salida que ahorra tokens.** `--compact` convierte cada mensaje en un objeto corto (`id`, `chat`,
  `from`, `from_name`, `ts`, `text`) con el nombre del remitente sacado de tus contactos y sin
  campos vacíos; `--max-text` recorta los textos largos. `inbox` devuelve los chats no leídos con
  sus últimos mensajes en una llamada: unos 17 KB para 20 chats en vez de 46 KB.
- **Lecturas que no cambian nada.** Las lecturas salen de la copia local y no marcan nada como
  leído. `--read-only` rechaza cualquier escritura, local o saliente.

### Comparación con wacli original

|                          | Better-WA-CLI                                         | [openclaw/wacli](https://github.com/openclaw/wacli) |
| ------------------------ | ----------------------------------------------------- | --------------------------------------------------- |
| Envío por un agente      | off / ask (ventana de confirmación por acción) / on          | siempre permitido salvo `--read-only`               |
| Destinatario             | solo JID o número                                     | número, JID o nombre aproximado de contacto o chat  |
| Inicio de sesión         | página en el navegador en 127.0.0.1, o `wacli auth`   | QR en la terminal (`wacli auth`)                    |
| Errores en JSON          | un sobre en stdout, `error_code`, códigos de salida   | JSON en stderr, código 1                            |
| JSON de mensajes         | completo, o `--compact` (~3× más pequeño)             | registros completos en PascalCase                   |
| Resumen de no leídos     | `wacli inbox`                                         | `chats list --unread` + un `messages list` por chat |
| Skill para agentes       | [`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md) | ninguno                                           |

Todo lo demás (sincronización, recuperación de historial, búsqueda, multimedia, grupos, canales,
encuestas, cuentas) es wacli original sin cambios. El fork sigue al original; cómo se fusiona está
en [FORK.md](FORK.md).

## Instalación

macOS y Linux, arm64 y x64:

```bash
brew install thevilfer/tap/better-wa-cli
```

Sin Homebrew ni sudo: `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` deja `wacli` en `~/.local/bin` tras comprobar su SHA-256
(`BWA_VERSION=0.3.0` fija una versión, `BWA_INSTALL_DIR` elige otra carpeta). Luego ejecuta
`wacli --version`: debe mostrar `better-wa-cli 0.3.0 (wacli 0.26.1)`.

Si tenías wacli original de Homebrew, desinstálalo primero (`brew uninstall wacli`): no tiene
bloqueo de escritura, y el skill comprueba que `wacli --version` empieza por `better-wa-cli`. Tu
almacén actual en `~/.wacli` sigue funcionando.

| Dónde | Qué obtienes | Instalación |
| --- | --- | --- |
| [Homebrew](https://github.com/TheVilfer/homebrew-tap) | la CLI | `brew install thevilfer/tap/better-wa-cli` |
| `install.sh` | la CLI en `~/.local/bin` | `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` |
| [GitHub Releases](https://github.com/TheVilfer/better-wa-cli/releases) | archivos y `SHA256SUMS` | descarga manual |
| Plugin de Claude Code | el skill | `/plugin install better-wa-cli --marketplace TheVilfer/better-wa-cli` |
| Plugin de Codex | el skill | `codex plugin marketplace add TheVilfer/better-wa-cli`, luego `codex plugin add better-wa-cli@better-wa-cli` |
| [skills CLI](https://skills.sh) | el skill para Cursor, Gemini CLI, OpenCode y otros | `npx skills add TheVilfer/better-wa-cli --skill better-wa-cli` |
| Desde el código | la CLI | ver [Desarrollo](#desarrollo) |

### Como skill para agentes

El skill ([`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md)) enseña a cualquier agente con
shell a usar la CLI con seguridad: comprobar que la copia local está al día, leer con `--compact`,
no cambiar nunca el modo de escritura por su cuenta, escribir solo a JID, no responder nunca a la
ventana de aprobación y evitar lo que lleva a un bloqueo. Los plugins de arriba solo traen el
skill: instala también la CLI. Si trabajas desde un repositorio clonado, mejor enlaza el skill para
que siga a `git pull`:

```bash
ln -sfn "$PWD/skills/better-wa-cli" ~/.claude/skills/better-wa-cli   # Claude Code
ln -sfn "$PWD/skills/better-wa-cli" ~/.codex/skills/better-wa-cli    # Codex
```

## Inicio de sesión

**A través de tu agente** (lo más fácil): pídele que configure WhatsApp, o ejecuta `wacli onboard`
tú mismo. Se abre una página en 127.0.0.1 donde:

1. eliges un código QR o un código de vinculación para tu número;
2. en el teléfono abres WhatsApp → Ajustes → Dispositivos vinculados → Vincular un dispositivo, y
   escaneas el código o lo escribes;
3. esperas la primera sincronización del historial;
4. eliges el modo de escritura: apagado, preguntar cada vez, o escribir libremente (una hora, un
   día, una semana o hasta que lo cambies).

El agente solo lanza el comando y espera `done`. La página responde solo en una ruta secreta
aleatoria, comprueba Host y Origin, no carga nada de internet y se cierra cuando terminas. Se
muestra en inglés, ruso, francés o español según el idioma del navegador.

**A través de tu agente, sin navegador:** el agente ejecuta `wacli --events auth --phone <tu número>`
y te manda al chat el código de vinculación de 8 caracteres, o ejecuta
`wacli --events auth --qr-format png` y te da la ruta de la imagen del QR. Cualquiera de los dos
vincula solo este ordenador, así que pasarlos por el chat es seguro. **En tu propia terminal:**
`wacli auth` dibuja el QR ahí mismo. Después, vuelve a la página de configuración para elegir el modo.

La sesión vive en `~/.wacli/session.db` (archivo solo para el propietario); el modo de escritura, en
`~/.wacli/write-mode` en macOS. El teléfono tiene que conectarse al menos cada ~14
días, o WhatsApp desvincula el dispositivo.

## Uso

```bash
wacli sync --once --presence-mode quiet       # actualizar la copia local (~30 s); quiet mantiene las notificaciones del teléfono
wacli sync --follow --presence-mode quiet     # o mantenerla al día siempre, en una pestaña de terminal visible

wacli inbox --limit 20 --per-chat 5           # chats no leídos con sus últimos mensajes
wacli chats list --query "Nora"               # encontrar un chat y su JID
wacli contacts search "Nora"
wacli messages list --chat 15551234567@s.whatsapp.net --limit 15 --after 2026-11-30
wacli messages search "invoice" --has-media --type document
wacli messages context --chat <jid> --id <msg-id> --before 3 --after 3
wacli media download --chat <jid> --id <msg-id>
wacli history backfill --chat <jid>           # pedir al teléfono mensajes más antiguos

wacli write-access                            # modo actual
wacli send text --to 15551234567@s.whatsapp.net --message 'on my way'
wacli send text --to <jid> --message 'got it' --reply-to <msg-id>
wacli send react --to <jid> --id <msg-id> --reaction '👍'
wacli send file --to <jid> --file ./invoice.pdf
```

Para agentes, añade `--read-only --json --compact --max-text 500` a cada lectura. Un error se ve así:

```console
$ wacli --json send text --to Mom --message 'hi'
{"success":false,"data":null,"error":"--to \"Mom\" is a name: pass a JID or a +E164 phone number (find it with `wacli chats list --query` or `wacli contacts search`)","error_code":"ambiguous_recipient","hint":"find the JID with `wacli --read-only --json chats list --query <name>` or `contacts search <name>` and pass it"}
$ echo $?
2
```

| Código | Significado | `error_code` |
| ------ | ----------- | ------------ |
| 0 | todo bien | |
| 1 | otro error | `not_found`, `store_locked`, `timeout`, `error` |
| 2 | comando inválido, o el destinatario no es un JID | `usage`, `ambiguous_recipient`, `too_long_to_review` |
| 3 | dijiste que no, o no había ventana para preguntarte | `denied`, `no_human_channel` |
| 4 | escritura apagada, o `--read-only` | `writes_off`, `read_only` |
| 5 | cuenta no vinculada | `not_logged_in`, `logged_out` |

`wacli help <grupo> <comando>` muestra todas las opciones. Los archivos de referencia del skill
explican lo que la lista de opciones no cuenta: [lectura](skills/better-wa-cli/reading.md) (formas
del JSON, reglas de búsqueda, paginación) y [instalación y problemas](skills/better-wa-cli/setup.md)
(en inglés). El manual original de cada comando está en [docs/](docs/overview.md).

## Escritura

```bash
wacli write-access          # off | ask | on
wacli write-access ask      # cada acción espera tu sí en una ventana
wacli write-access on --for 1h
wacli write-access off
```

- **off** (por defecto): cualquier acción saliente termina con código 4. Lectura, sincronización y
  limpieza local siguen funcionando.
- **ask**: el comando del agente abre una ventana de confirmación con la acción, el destinatario (nombre y
  JID) y el texto completo; se ejecuta solo si pulsas el botón, y se rinde a los 90 segundos. Los
  textos de más de 1500 caracteres se rechazan: nadie los lee en una ventana. Por ahora las ventanas
  están en ruso.
- **on**: las acciones se ejecutan sin preguntar, durante el tiempo fijado con `--for`.

El modo se guarda directamente en el navegador. El bloqueo impide que un agente honesto
actúe sin ti; no detiene a un proceso que lo ataque a propósito (el archivo de sesión no está
cifrado, el archivo del modo se puede modificar). Detalles y el plan para cerrarlo en
[FORK.md](FORK.md#threat-model-honest).

## Preguntas frecuentes

**¿WhatsApp bloqueará mi número?**
Puede. Las condiciones de WhatsApp no permiten clientes no oficiales, y WhatsApp vigila el
comportamiento de bot: envíos masivos o repetidos, mensajes a gente que nunca te escribió, muchas
acciones en poco tiempo, números nuevos. Leer y escribir de vez en cuando como lo harías tú es lo
más seguro. El skill prohíbe a los agentes envíos masivos, bucles sobre destinatarios y reintentos
automáticos.

**¿Es un bot o la API de WhatsApp Business?**
Ninguna de las dos cosas. Es un dispositivo vinculado a tu teléfono, como WhatsApp Web, y ve lo
mismo que tú.

**¿Puede un agente enviar mensajes por su cuenta?**
No en `off` ni en `ask`: en `ask`, cada acción espera tu clic en una ventana de confirmación que el agente
no puede responder desde su shell, y el skill le prohíbe pulsarla con herramientas de interfaz.
Quien controle la página de configuración puede activar `on`. En `on`, el agente envía sin preguntar
hasta que se acabe el tiempo que elegiste.

**¿Leer marca los mensajes como leídos?**
No. Las lecturas salen de la copia local. Solo `wacli chats mark-read` envía confirmaciones de
lectura, y es una acción saliente detrás del bloqueo.

**¿Por qué el teléfono dejó de mostrar notificaciones?**
Un `wacli sync` normal te muestra en línea, y entonces WhatsApp silencia el teléfono. Usa siempre
`--presence-mode quiet`.

**¿Puedo usar varias cuentas?**
Vincula el número del trabajo en el navegador con `wacli --account work onboard`. Consulta sus chats sin leer con `wacli --account work inbox`.

**¿Funciona en Linux o Windows?**
Linux x64/arm64 y Windows x64 admiten la vinculación por navegador, cuentas separadas y los tres modos. En modo `ask`, cada acción abre una página de confirmación en el navegador local. Sin aprobación, caduca. En Windows, extrae `wacli.exe` del ZIP de la [versión publicada](https://github.com/TheVilfer/better-wa-cli/releases/latest).

**¿Cómo actualizo?**
`brew upgrade better-wa-cli`, o vuelve a ejecutar la línea de `install.sh`. Actualiza el plugin desde el menú
de plugins de tu agente. Desde un repositorio clonado:
`git pull && pnpm build`.

## Desarrollo

Compilar desde el código necesita Go 1.27+, un compilador de C, Node.js 24+ y pnpm:

```bash
git clone https://github.com/TheVilfer/better-wa-cli && cd better-wa-cli
pnpm install --frozen-lockfile
pnpm build                                    # → dist/wacli, con búsqueda FTS5
ln -sfn "$PWD/dist/wacli" ~/.local/bin/wacli
```

Las comprobaciones que pasa cada cambio:

```bash
GOWORK=off pnpm format:check && GOWORK=off pnpm lint && GOWORK=off pnpm lint:deadcode \
  && GOWORK=off pnpm test && GOWORK=off pnpm build && pnpm docs:site && git diff --check
```

Son las comprobaciones originales; todo cambio las pasa. [AGENTS.md](AGENTS.md) describe el código,
[FORK.md](FORK.md) enumera cada archivo que toca el fork y cómo fusionar el original.

## Desinstalación

1. En el teléfono: WhatsApp → Ajustes → Dispositivos vinculados → toca el dispositivo → Cerrar sesión.
2. Borra el almacén: `rm -rf ~/.wacli` (y los almacenes de cuentas con nombre, si añadiste alguno).
3. Si usabas el Llavero, borra la configuración anterior: `security delete-generic-password -s better-wa-cli -a write-mode`.
4. Quita la CLI: `brew uninstall better-wa-cli`, o `rm ~/.local/bin/wacli` si usaste `install.sh`.
5. Quita el skill: desinstala el plugin en tu agente, o
   `rm ~/.claude/skills/better-wa-cli ~/.codex/skills/better-wa-cli` para los enlaces.

## Privacidad

Sin analítica. La CLI solo habla con los servidores de WhatsApp. Tus mensajes se quedan en la base
SQLite local de tu equipo; la página de inicio de sesión se sirve desde 127.0.0.1 y no carga nada de
internet.

## Licencia

MIT, ver [LICENSE](LICENSE). Basado en [openclaw/wacli](https://github.com/openclaw/wacli), creado
por [@steipete](https://github.com/steipete) y mantenido por [@dinakars777](https://github.com/dinakars777),
que a su vez se inspiró en [`whatsapp-cli`](https://github.com/vicentereig/whatsapp-cli) de Vicente
Reig. Sin relación con WhatsApp ni Meta, ni respaldado por ellos; «WhatsApp» es una marca de su
propietario.
