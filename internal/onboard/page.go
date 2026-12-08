package onboard

import (
	"crypto/rand"
	"encoding/base64"
	"html"
	"strconv"
	"strings"
)

// page returns the onboarding HTML and its Content-Security-Policy. Scripts
// and styles run only with this response's nonce; the page talks only to its
// own origin.
func page(canPrompt bool, profile string) (string, string) {
	nonceBytes := make([]byte, 18)
	_, _ = rand.Read(nonceBytes)
	nonce := base64.RawStdEncoding.EncodeToString(nonceBytes)
	csp := strings.Join([]string{
		"default-src 'none'",
		"script-src 'nonce-" + nonce + "'",
		"style-src 'nonce-" + nonce + "'",
		"img-src 'self' data:",
		"connect-src 'self'",
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'none'",
	}, "; ")
	return strings.NewReplacer("{{PROFILE}}", html.EscapeString(profile), "{{NONCE}}", nonce, "{{CAN_PROMPT}}", strconv.FormatBool(canPrompt)).Replace(pageHTML), csp
}

const pageHTML = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>Better-WA-CLI</title>
<style nonce="{{NONCE}}">
:root{--bg:#fff;--fg:#0a0a0a;--dim:#6b6f73;--line:#e4e5e7;--panel:#fafafa;--accent:#128c4a;--err:#c62828;color-scheme:light}
@media (prefers-color-scheme:dark){:root{--bg:#000;--fg:#f2f2f2;--dim:#8d9297;--line:#26282a;--panel:#0b0b0b;--accent:#25d366;--err:#ff6b6b;color-scheme:dark}}
*{box-sizing:border-box}
input[type=radio]{accent-color:var(--accent)}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.55 system-ui,-apple-system,sans-serif}
main{max-width:560px;margin:0 auto;padding:48px 16px 64px}
.brand{font:500 14px/1 ui-monospace,monospace;letter-spacing:1px;margin-bottom:32px}.brand i{font-style:normal;color:var(--accent)}
h1{font-size:28px;line-height:1.15;letter-spacing:-.5px;margin:0 0 10px;text-wrap:balance}
h2{font-size:19px;margin:0 0 10px}
p{margin:0 0 14px;color:var(--dim);text-wrap:pretty}
section{margin-top:28px}
button{display:inline-block;font:inherit;font-weight:500;cursor:pointer;border:0;border-radius:10px;padding:11px 18px;background:var(--fg);color:var(--bg)}
button:disabled{opacity:.5;cursor:default}
input[type=tel]{width:100%;font:inherit;padding:11px 13px;border:1px solid var(--line);border-radius:10px;background:var(--panel);color:var(--fg);margin-bottom:10px}
details{margin-top:18px}summary{cursor:pointer;color:var(--accent)}
details>div{margin-top:12px}
.qr{display:inline-block;background:#fff;padding:10px;border-radius:14px;border:1px solid var(--line)}
.qr svg{display:block;width:264px;height:264px}
.code{font:600 34px/1.2 ui-monospace,monospace;letter-spacing:4px;padding:14px 18px;border:1px solid var(--line);border-radius:12px;background:var(--panel);display:inline-block;font-variant-numeric:tabular-nums}
.err{color:var(--err)}
.mono{font-family:ui-monospace,monospace;word-break:break-word}
.sync{font-size:14px;margin-bottom:18px;font-variant-numeric:tabular-nums}
.opt{display:block;border:1px solid var(--line);border-radius:12px;padding:12px 14px;margin-bottom:10px;cursor:pointer;background:var(--panel)}
.opt:has(input:checked){border-color:var(--accent)}
.opt input{margin:0 8px 0 0}.opt b{color:var(--fg)}.opt small{display:block;color:var(--dim);margin:4px 0 0 24px}
select{font:inherit;padding:8px 10px;border:1px solid var(--line);border-radius:10px;background:var(--panel);color:var(--fg);margin:0 0 14px 6px}
[hidden]{display:none!important}
</style></head><body><main>
<div class="brand">BETTER-WA-CLI<i>.</i></div>
<h1 data-t="title"></h1>
<p id="profile" hidden><span data-t="profileLabel"></span> <strong>{{PROFILE}}</strong></p>
<p data-t="lead"></p>

<section id="method" hidden>
  <h2 data-t="methodH"></h2>
  <p data-t="methodNote"></p>
  <p><b data-t="historyH"></b></p>
  <label class="opt"><input type="radio" name="history" value="recent" checked><b data-t="histRecentName"></b><small data-t="histRecentNote"></small></label>
  <label class="opt"><input type="radio" name="history" value="1y"><b data-t="hist1yName"></b><small data-t="hist1yNote"></small></label>
  <label class="opt"><input type="radio" name="history" value="3y"><b data-t="hist3yName"></b><small data-t="hist3yNote"></small></label>
  <label class="opt"><input type="radio" name="history" value="all"><b data-t="histAllName"></b><small data-t="histAllNote"></small></label>
  <p data-t="historyNote"></p>
  <button id="qrgo" data-t="useQr"></button>
  <details><summary data-t="usePhone"></summary><div>
    <p data-t="phoneNote"></p>
    <input id="phone" type="tel" inputmode="tel" autocomplete="tel" data-ph="phonePh">
    <button id="phonego" data-t="getCode"></button></div></details>
</section>

<section id="connecting" hidden><p data-t="connecting"></p></section>

<section id="scan" hidden>
  <h2 data-t="scanH"></h2><p data-t="scanNote"></p>
  <div class="qr" id="qr"></div>
</section>

<section id="code" hidden>
  <h2 data-t="codeH"></h2><p data-t="codeNote"></p>
  <div class="code" id="paircode"></div>
</section>

<section id="mode" hidden>
  <h2 data-t="modeH"></h2>
  <p class="sync" id="sync"></p>
  <label class="opt"><input type="radio" name="mode" value="off"><b data-t="offName"></b><small data-t="offNote"></small></label>
  <label class="opt"><input type="radio" name="mode" value="ask" checked><b data-t="askName"></b><small data-t="askNote"></small></label>
  <label class="opt"><input type="radio" name="mode" value="on"><b data-t="onName"></b><small data-t="onNote"></small></label>
  <p id="forrow"><span data-t="forLabel"></span><select id="for"><option value="" data-t="forAlways"></option><option value="1h" data-t="for1h"></option><option value="1d" data-t="for1d"></option><option value="1w" data-t="for1w"></option></select></p>
  <p id="sharedmode" hidden data-t="sharedMode"></p>
  <p id="promptnote"></p>
  <button id="modego" data-t="save"></button>
  <p id="modewait" hidden></p>
</section>

<section id="done" hidden><h2 data-t="doneH"></h2><p id="donetext"></p></section>
<section id="error" hidden><h2 data-t="errorH"></h2><p class="mono" id="errtext"></p><button id="retry" data-t="retry"></button></section>
<p class="err" id="msg" role="alert" hidden></p>
</main>
<script nonce="{{NONCE}}">
const S = {
 en: {
  profileLabel: "Account",
  sharedMode: "The write mode applies to all accounts on this computer.",
  title: "Link WhatsApp to Better-WA-CLI",
  lead: "Your agent opened this page. What happens here stays on this computer: the agent never sees the QR code or the pairing code.",
  methodH: "Step 1. How do you want to link?",
  methodNote: "This adds a linked device to your WhatsApp account, like WhatsApp Web. You can remove it any time in WhatsApp → Settings → Linked devices.",
  useQr: "Show a QR code",
  usePhone: "Link with my phone number instead",
  phoneNote: "Enter your WhatsApp number in international format. You will get an 8-character code to type on your phone.",
  phonePh: "+7 999 123-45-67",
  getCode: "Get a code",
  historyH: "How much history to load?",
  histRecentName: "About the last 3 months",
  histRecentNote: "Quick. The same as WhatsApp Web gets.",
  hist1yName: "Up to a year",
  hist1yNote: "The phone sends more history; it usually takes longer.",
  hist3yName: "Up to 3 years",
  hist3yNote: "Usually as far back as a phone goes. It can take a long time: keep the phone online.",
  histAllName: "All the history the phone sends",
  histAllNote: "No limit on how far back. Phones have been seen stopping at about 3 years anyway. Whatever the phone sends later arrives with the next wacli sync."
  historyNote: "You can only choose now: to change it later, unlink this device and link it again. The phone decides how much it actually sends.",
  connecting: "Connecting to WhatsApp…",
  scanH: "Step 2. Scan the QR code",
  scanNote: "On your phone: WhatsApp → Settings → Linked devices → Link a device. The code refreshes by itself.",
  codeH: "Step 2. Enter this code on your phone",
  codeNote: "On your phone: WhatsApp → Settings → Linked devices → Link a device → Link with phone number instead.",
  modeSaved: "WhatsApp {account} is linked. Write mode: {mode}.",
  linkedText: "WhatsApp {account} is linked.",
  modeH: "Step 3. What may the agent do?",
  offName: "Read only",
  offNote: "Reads and searches; refuses to send, edit or delete anything.",
  askName: "Ask me each time (recommended)",
  askNote: "Every message or action opens a window on this computer with the recipient and the full text. It goes out only when you press Send.",
  onName: "Write freely",
  onNote: "Sends, edits and deletes without asking. Only for an agent you trust: a message it reads could talk it into writing as you.",
  forLabel: "For",
  forAlways: "until I change it",
  for1h: "1 hour", for1d: "1 day", for1w: "1 week",
  readOnlyNote: "This computer supports read-only mode.",
  unknownMode: "unavailable",
  save: "Save",
  syncing: "Linked as {account}. Loading recent history from your phone…",
  syncingFull: "Linked as {account}. Loading history from your phone, this can take a while…",
  synced: "Linked as {account}. History loaded: {n} messages.",
  syncFailed: "Linked as {account}. History sync stopped: {err}. The agent can run wacli sync later.",
  modeWait: "Finishing the history sync, keep the phone online…",
  doneH: "Done!",
  doneText: "WhatsApp {account} is linked, {n} messages loaded. Write mode: {mode}. You can close this tab and go back to your agent.",
  errorH: "Could not link",
  retry: "Try again",
  modes: { off: "read only", ask: "ask each time", on: "write freely" },
  gone: "This page can't reach wacli on this computer: the agent may have stopped wacli onboard, or its time ran out. Ask the agent to run it again and open the new link.",
  failed: "Something went wrong.",
  errors: {
   wrong_host: "This page was opened under a different address. Open the exact link your agent gave you; it starts with http://127.0.0.1.",
   not_found: "This link is no longer valid. Open the newest link your agent gave you.",
   wrong_origin: "The request didn't come from this page. Reload it and try again.",
   bad_request: "wacli couldn't read what the page sent. Reload it and try again.",
   already_started: "Linking has already started. Wait for the next step.",
   bad_phone: "Check the number: international format, like +7 999 123-45-67.",
   bad_history: "Pick how much history to load, then try again.",
   nothing_to_retry: "There is nothing to retry right now. Wait for the page to update.",
   not_waiting_for_mode: "The write mode can't be changed right now: it was saved already, or a confirmation window is still open (answer it).",
   bad_mode: "Pick one of the options, then press Save.",
   store_failed: "Could not save the mode in this computer’s settings. WhatsApp is still linked."
  }
 },
 ru: {
  profileLabel: "Аккаунт",
  sharedMode: "Режим записи применяется ко всем аккаунтам на этом компьютере.",
  title: "Подключение WhatsApp к Better-WA-CLI",
  lead: "Эту страницу открыл ваш агент. Всё, что здесь происходит, остаётся на этом компьютере: агент не видит ни QR, ни код привязки.",
  methodH: "Шаг 1. Как подключить?",
  methodNote: "В ваш аккаунт WhatsApp добавится связанное устройство, как WhatsApp Web. Удалить его можно в любой момент: WhatsApp → Настройки → Связанные устройства.",
  useQr: "Показать QR-код",
  usePhone: "Подключить по номеру телефона",
  phoneNote: "Введите свой номер WhatsApp в международном формате. Появится код из 8 символов, его нужно ввести на телефоне.",
  phonePh: "+7 999 123-45-67",
  getCode: "Получить код",
  historyH: "Сколько истории загрузить?",
  histRecentName: "Последние ~3 месяца",
  histRecentNote: "Быстро. Столько же, сколько получает WhatsApp Web.",
  hist1yName: "До года",
  hist1yNote: "Телефон отправит больше истории, обычно это дольше.",
  hist3yName: "До 3 лет",
  hist3yNote: "Обычно глубже телефон не отдаёт. Может занять много времени: держите телефон онлайн.",
  histAllName: "Вся история, которую отдаст телефон",
  histAllNote: "Без ограничения по давности. Раньше телефон всё равно останавливался примерно на 3 годах. То, что телефон пришлёт позже, придёт при следующем wacli sync."
  historyNote: "Выбрать можно только сейчас: чтобы поменять потом, устройство придётся отвязать и подключить заново. Сколько отдать на самом деле, решает телефон.",
  connecting: "Подключаемся к WhatsApp…",
  scanH: "Шаг 2. Отсканируйте QR-код",
  scanNote: "На телефоне: WhatsApp → Настройки → Связанные устройства → Привязка устройства. Код обновляется сам.",
  codeH: "Шаг 2. Введите этот код на телефоне",
  codeNote: "На телефоне: WhatsApp → Настройки → Связанные устройства → Привязка устройства → Привязать по номеру телефона.",
  modeSaved: "WhatsApp {account} подключён. Режим записи: {mode}.",
  linkedText: "WhatsApp {account} подключён.",
  modeH: "Шаг 3. Что можно агенту?",
  offName: "Только чтение",
  offNote: "Читает и ищет, ничего не отправляет, не правит и не удаляет.",
  askName: "Спрашивать каждый раз (рекомендуем)",
  askNote: "На каждое сообщение или действие на этом компьютере откроется окно с получателем и полным текстом. Уйдёт только после кнопки «Отправить».",
  onName: "Писать без вопросов",
  onNote: "Отправляет, правит и удаляет, не спрашивая. Только для агента, которому вы доверяете: прочитанное сообщение может уговорить его написать от вашего имени.",
  forLabel: "На",
  forAlways: "пока не поменяю",
  for1h: "1 час", for1d: "1 день", for1w: "1 неделю",
  readOnlyNote: "На этом компьютере доступно только чтение.",
  unknownMode: "не удалось проверить",
  save: "Сохранить",
  syncing: "Подключено: {account}. Загружаем недавнюю историю с телефона…",
  syncingFull: "Подключено: {account}. Загружаем историю с телефона, это может занять время…",
  synced: "Подключено: {account}. История загружена: {n} сообщений.",
  syncFailed: "Подключено: {account}. Загрузка истории остановилась: {err}. Агент может запустить wacli sync позже.",
  modeWait: "Догружаем историю, не выключайте телефон…",
  doneH: "Готово!",
  doneText: "WhatsApp {account} подключён, загружено сообщений: {n}. Режим записи: {mode}. Вкладку можно закрыть и вернуться к агенту.",
  errorH: "Не получилось подключить",
  retry: "Попробовать ещё раз",
  modes: { off: "только чтение", ask: "спрашивать каждый раз", on: "писать без вопросов" },
  gone: "Страница не может связаться с wacli на этом компьютере: возможно, агент остановил wacli onboard или вышло время. Попросите агента запустить его ещё раз и откройте новую ссылку.",
  failed: "Что-то пошло не так.",
  errors: {
   wrong_host: "Страница открыта по другому адресу. Откройте ровно ту ссылку, которую дал агент: она начинается с http://127.0.0.1.",
   not_found: "Ссылка больше не действует. Откройте самую свежую ссылку от агента.",
   wrong_origin: "Запрос пришёл не с этой страницы. Обновите её и попробуйте ещё раз.",
   bad_request: "wacli не смог прочитать, что отправила страница. Обновите её и попробуйте ещё раз.",
   already_started: "Подключение уже идёт. Дождитесь следующего шага.",
   bad_phone: "Проверьте номер: международный формат, например +7 999 123-45-67.",
   bad_history: "Выберите, сколько истории загрузить, и попробуйте ещё раз.",
   nothing_to_retry: "Сейчас нечего повторять. Дождитесь, пока страница обновится.",
   not_waiting_for_mode: "Режим сейчас не поменять: он уже сохранён или открыто окно подтверждения (ответьте в нём).",
   bad_mode: "Выберите вариант и нажмите «Сохранить».",
   store_failed: "Не удалось сохранить режим в настройках компьютера. WhatsApp уже подключён."
  }
 },
 fr: {
  profileLabel: "Compte",
  sharedMode: "Le mode d’écriture s’applique à tous les comptes de cet ordinateur.",
  title: "Associer WhatsApp à Better-WA-CLI",
  lead: "Votre agent a ouvert cette page. Ce qui se passe ici reste sur cet ordinateur : l'agent ne voit jamais le QR code ni le code d'association.",
  methodH: "Étape 1. Comment associer ?",
  methodNote: "Un appareil connecté sera ajouté à votre compte WhatsApp, comme WhatsApp Web. Vous pouvez le retirer à tout moment : WhatsApp → Paramètres → Appareils connectés.",
  useQr: "Afficher un QR code",
  usePhone: "Associer plutôt avec mon numéro",
  phoneNote: "Saisissez votre numéro WhatsApp au format international. Vous recevrez un code de 8 caractères à taper sur votre téléphone.",
  phonePh: "+33 6 12 34 56 78",
  getCode: "Obtenir un code",
  historyH: "Combien d'historique charger ?",
  histRecentName: "Environ les 3 derniers mois",
  histRecentNote: "Rapide. Autant que WhatsApp Web.",
  hist1yName: "Jusqu'à un an",
  hist1yNote: "Le téléphone envoie plus d'historique ; c'est généralement plus long.",
  hist3yName: "Jusqu'à 3 ans",
  hist3yNote: "Le plus loin qu'un téléphone remonte d'habitude. Cela peut être long : gardez le téléphone en ligne.",
  histAllName: "Tout l'historique que le téléphone envoie",
  histAllNote: "Sans limite d'ancienneté. Les téléphones se sont souvent arrêtés vers 3 ans de toute façon. Ce qu'il enverra plus tard arrivera au prochain wacli sync."
  historyNote: "Ce choix se fait maintenant seulement : pour le changer plus tard, déconnectez cet appareil puis associez-le à nouveau. Le téléphone décide de ce qu'il envoie réellement.",
  connecting: "Connexion à WhatsApp…",
  scanH: "Étape 2. Scannez le QR code",
  scanNote: "Sur votre téléphone : WhatsApp → Paramètres → Appareils connectés → Connecter un appareil. Le code se renouvelle tout seul.",
  codeH: "Étape 2. Saisissez ce code sur votre téléphone",
  codeNote: "Sur votre téléphone : WhatsApp → Paramètres → Appareils connectés → Connecter un appareil → Connecter avec le numéro de téléphone.",
  modeSaved: "WhatsApp {account} est associé. Mode d’écriture : {mode}.",
  linkedText: "WhatsApp {account} est associé.",
  modeH: "Étape 3. Que peut faire l'agent ?",
  offName: "Lecture seule",
  offNote: "Lit et cherche ; refuse d'envoyer, de modifier ou de supprimer quoi que ce soit.",
  askName: "Me demander à chaque fois (recommandé)",
  askNote: "Chaque message ou action ouvre une fenêtre sur cet ordinateur avec le destinataire et le texte complet. Rien ne part tant que vous n'avez pas appuyé sur le bouton d'envoi.",
  onName: "Écrire librement",
  onNote: "Envoie, modifie et supprime sans demander. Seulement pour un agent de confiance : un message qu'il lit pourrait le pousser à écrire en votre nom.",
  forLabel: "Pour",
  forAlways: "jusqu'à ce que je change",
  for1h: "1 heure", for1d: "1 jour", for1w: "1 semaine",
  readOnlyNote: "Seule la lecture est disponible ici.",
  unknownMode: "indisponible",
  save: "Enregistrer",
  syncing: "Associé : {account}. Chargement de l'historique récent depuis votre téléphone…",
  syncingFull: "Associé : {account}. Chargement de l'historique depuis votre téléphone, cela peut prendre du temps…",
  synced: "Associé : {account}. Historique chargé : {n} messages.",
  syncFailed: "Associé : {account}. La synchronisation de l'historique s'est arrêtée : {err}. L'agent pourra lancer wacli sync plus tard.",
  modeWait: "Fin de la synchronisation de l'historique, gardez le téléphone en ligne…",
  doneH: "C'est fait !",
  doneText: "WhatsApp {account} est associé, {n} messages chargés. Mode d'écriture : {mode}. Vous pouvez fermer cet onglet et revenir à votre agent.",
  errorH: "Association impossible",
  retry: "Réessayer",
  modes: { off: "lecture seule", ask: "demander à chaque fois", on: "écrire librement" },
  gone: "Cette page ne joint plus wacli sur cet ordinateur : l'agent a peut-être arrêté wacli onboard, ou le délai a expiré. Demandez à l'agent de le relancer et ouvrez le nouveau lien.",
  failed: "Une erreur s'est produite.",
  errors: {
   wrong_host: "Cette page a été ouverte sous une autre adresse. Ouvrez exactement le lien donné par votre agent ; il commence par http://127.0.0.1.",
   not_found: "Ce lien n'est plus valide. Ouvrez le lien le plus récent donné par votre agent.",
   wrong_origin: "La requête ne vient pas de cette page. Rechargez-la et réessayez.",
   bad_request: "wacli n'a pas pu lire ce que la page a envoyé. Rechargez-la et réessayez.",
   already_started: "L'association est déjà en cours. Attendez l'étape suivante.",
   bad_phone: "Vérifiez le numéro : format international, par exemple +33 6 12 34 56 78.",
   bad_history: "Choisissez combien d'historique charger, puis réessayez.",
   nothing_to_retry: "Il n'y a rien à réessayer pour l'instant. Attendez que la page se mette à jour.",
   not_waiting_for_mode: "Le mode d'écriture ne peut pas être changé maintenant : il est déjà enregistré, ou une fenêtre de confirmation est encore ouverte (répondez-y).",
   bad_mode: "Choisissez une option, puis appuyez sur Enregistrer.",
   store_failed: "Impossible d’enregistrer le mode sur cet ordinateur. WhatsApp reste associé."
  }
 },
 es: {
  profileLabel: "Cuenta",
  sharedMode: "El modo de escritura se aplica a todas las cuentas de este equipo.",
  title: "Vincular WhatsApp con Better-WA-CLI",
  lead: "Tu agente abrió esta página. Lo que pasa aquí se queda en este ordenador: el agente nunca ve el código QR ni el código de vinculación.",
  methodH: "Paso 1. ¿Cómo quieres vincular?",
  methodNote: "Se añadirá un dispositivo vinculado a tu cuenta de WhatsApp, como WhatsApp Web. Puedes quitarlo cuando quieras: WhatsApp → Ajustes → Dispositivos vinculados.",
  useQr: "Mostrar un código QR",
  usePhone: "Vincular con mi número de teléfono",
  phoneNote: "Escribe tu número de WhatsApp en formato internacional. Recibirás un código de 8 caracteres para escribir en el teléfono.",
  phonePh: "+34 612 34 56 78",
  getCode: "Obtener un código",
  historyH: "¿Cuánto historial cargar?",
  histRecentName: "Aproximadamente los últimos 3 meses",
  histRecentNote: "Rápido. Lo mismo que recibe WhatsApp Web.",
  hist1yName: "Hasta un año",
  hist1yNote: "El teléfono envía más historial; suele tardar más.",
  hist3yName: "Hasta 3 años",
  hist3yNote: "Lo más atrás que suele llegar un teléfono. Puede tardar bastante: mantén el teléfono en línea.",
  histAllName: "Todo el historial que envíe el teléfono",
  histAllNote: "Sin límite de antigüedad. Los teléfonos se han detenido hacia los 3 años de todos modos. Lo que envíe más tarde llegará con el siguiente wacli sync."
  historyNote: "Solo puedes elegirlo ahora: para cambiarlo después, desvincula este dispositivo y vuelve a vincularlo. El teléfono decide cuánto envía en realidad.",
  connecting: "Conectando con WhatsApp…",
  scanH: "Paso 2. Escanea el código QR",
  scanNote: "En el teléfono: WhatsApp → Ajustes → Dispositivos vinculados → Vincular un dispositivo. El código se renueva solo.",
  codeH: "Paso 2. Escribe este código en el teléfono",
  codeNote: "En el teléfono: WhatsApp → Ajustes → Dispositivos vinculados → Vincular un dispositivo → Vincular con el número de teléfono.",
  modeSaved: "WhatsApp {account} est associé. Mode d’écriture : {mode}.",
  modeSaved: "WhatsApp {account} está vinculado. Modo de escritura: {mode}.",
  linkedText: "WhatsApp {account} está vinculado.",
  modeH: "Paso 3. ¿Qué puede hacer el agente?",
  offName: "Solo lectura",
  offNote: "Lee y busca; se niega a enviar, editar o borrar nada.",
  askName: "Preguntarme cada vez (recomendado)",
  askNote: "Cada mensaje o acción abre una ventana en este equipo con el destinatario y el texto completo. Solo se envía cuando pulsas el botón de enviar.",
  onName: "Escribir libremente",
  onNote: "Envía, edita y borra sin preguntar. Solo para un agente de confianza: un mensaje que lea podría convencerlo de escribir en tu nombre.",
  forLabel: "Durante",
  forAlways: "hasta que lo cambie",
  for1h: "1 hora", for1d: "1 día", for1w: "1 semana",
  readOnlyNote: "Aquí solo está disponible la lectura.",
  unknownMode: "sin verificar",
  save: "Guardar",
  syncing: "Vinculado: {account}. Cargando el historial reciente desde tu teléfono…",
  syncingFull: "Vinculado: {account}. Cargando el historial desde tu teléfono, puede tardar un rato…",
  synced: "Vinculado: {account}. Historial cargado: {n} mensajes.",
  syncFailed: "Vinculado: {account}. La sincronización del historial se detuvo: {err}. El agente puede ejecutar wacli sync más tarde.",
  modeWait: "Terminando de sincronizar el historial, mantén el teléfono en línea…",
  doneH: "¡Listo!",
  doneText: "WhatsApp {account} está vinculado, {n} mensajes cargados. Modo de escritura: {mode}. Puedes cerrar esta pestaña y volver a tu agente.",
  errorH: "No se pudo vincular",
  retry: "Reintentar",
  modes: { off: "solo lectura", ask: "preguntar cada vez", on: "escribir libremente" },
  gone: "Esta página no puede comunicarse con wacli en este ordenador: puede que el agente haya detenido wacli onboard o que se acabara el tiempo. Pide al agente que lo vuelva a ejecutar y abre el nuevo enlace.",
  failed: "Algo salió mal.",
  errors: {
   wrong_host: "Esta página se abrió con otra dirección. Abre exactamente el enlace que te dio el agente; empieza por http://127.0.0.1.",
   not_found: "Este enlace ya no es válido. Abre el enlace más reciente que te dio el agente.",
   wrong_origin: "La petición no vino de esta página. Recárgala y vuelve a intentarlo.",
   bad_request: "wacli no pudo leer lo que envió la página. Recárgala y vuelve a intentarlo.",
   already_started: "La vinculación ya ha empezado. Espera al siguiente paso.",
   bad_phone: "Revisa el número: formato internacional, por ejemplo +34 612 34 56 78.",
   bad_history: "Elige cuánto historial cargar y vuelve a intentarlo.",
   nothing_to_retry: "Ahora no hay nada que reintentar. Espera a que la página se actualice.",
   not_waiting_for_mode: "El modo de escritura no se puede cambiar ahora: ya está guardado o hay una ventana de confirmación abierta (respóndela).",
   bad_mode: "Elige una opción y pulsa Guardar.",
   store_failed: "No se pudo guardar el modo en este equipo. WhatsApp sigue vinculado."
  }
 }
};
const LANG = (navigator.languages || [navigator.language || '']).map(l => l.toLowerCase().split('-')[0]).find(l => l in S) || 'en';
const L = S[LANG];
document.documentElement.lang = LANG;
const profile = document.querySelector('#profile strong').textContent;
document.title = profile ? profile + ' · ' + L.title : L.title;
for (const el of document.querySelectorAll('[data-t]')) el.textContent = L[el.dataset.t];
for (const el of document.querySelectorAll('[data-ph]')) el.placeholder = L[el.dataset.ph];
const $ = id => document.getElementById(id);
const base = location.pathname;
const msg = t => { $('msg').textContent = t || ''; $('msg').hidden = !t; };
const explain = code => code === 'offline' ? L.gone : (Object.hasOwn(L.errors, code) ? L.errors[code] : L.failed + ' ' + code);
const fmt = (t, v) => t.replace(/\{(\w+)\}/g, (_, k) => v[k] ?? '');
const acct = s => s.account ? '+' + s.account : '';

async function post(route, body, btn) {
  msg(''); if (btn) btn.disabled = true;
  try {
    let res;
    try { res = await fetch(base + route, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) }); }
    catch { throw 'offline'; }
    if (!res.ok) { let d = {}; try { d = await res.json(); } catch {} throw d.error || ('HTTP ' + res.status); }
  } catch (code) { msg(explain(code)); }
  finally { if (btn) btn.disabled = false; }
  await poll();
}

const pickedHistory = () => document.querySelector('input[name=history]:checked').value;
$('qrgo').onclick = () => post('start', { history: pickedHistory() }, $('qrgo'));
$('phonego').onclick = () => post('start', { phone: $('phone').value, history: pickedHistory() }, $('phonego'));
$('phone').onkeydown = e => { if (e.key === 'Enter') $('phonego').click(); };
$('retry').onclick = () => post('retry', {}, $('retry'));
const canPrompt = {{CAN_PROMPT}};
const modes = document.querySelectorAll('input[name=mode]');
if (!canPrompt) {
  for (const radio of modes) {
    radio.disabled = radio.value !== 'off';
    radio.checked = radio.value === 'off';
  }
}
$('profile').hidden = !profile;
$('sharedmode').hidden = !profile;
const picked = () => document.querySelector('input[name=mode]:checked').value;
function updateChoice() {
  $('forrow').hidden = picked() === 'off';
}
for (const r of modes) r.onchange = updateChoice;
$('modego').onclick = () => post('mode', { mode: picked(), for: picked() === 'off' ? '' : $('for').value }, $('modego'));

let lastQr = '', timer, seeded = false, historySeeded = false;
async function poll() {
  if (!timer) return;
  let s;
  try { const res = await fetch(base + 'state', { cache: 'no-store' }); s = await res.json(); if (!res.ok) { msg(explain(s.error)); clearInterval(timer); timer = undefined; return; } }
  catch { msg(L.gone); return; }
  if ($('msg').textContent === L.gone) msg('');
  for (const id of ['method', 'connecting', 'scan', 'code', 'mode', 'done', 'error']) $(id).hidden = s.step !== id;
  // The SVG is drawn by this local wacli from WhatsApp's login code, never fetched from a site
  if (s.step === 'method' && !historySeeded && s.history) {
    const r = document.querySelector('input[name=history][value="' + s.history + '"]'); if (r) r.checked = true; historySeeded = true;
  }
  if (s.step === 'scan' && s.qrSvg !== lastQr) { $('qr').innerHTML = s.qrSvg; lastQr = s.qrSvg; }
  if (s.step === 'code') $('paircode').textContent = s.pairCode || '';
  if (s.step === 'mode') {
    if (canPrompt && !seeded && (s.mode === 'off' || s.mode === 'ask' || s.mode === 'on')) {
      const r = document.querySelector('input[name=mode][value="' + (s.mode === 'off' && !s.alreadyLinked ? 'ask' : s.mode) + '"]'); if (r) r.checked = true; seeded = true;
      $('forrow').hidden = picked() === 'off';
    }
    updateChoice();
    $('promptnote').textContent = L.readOnlyNote;
    $('promptnote').hidden = s.modeSet || canPrompt;
    $('sync').textContent = s.alreadyLinked ? fmt(L.linkedText, { account: acct(s) }) : s.syncing ? fmt(s.history && s.history !== 'recent' ? L.syncingFull : L.syncing, { account: acct(s) }) : s.syncError ? fmt(L.syncFailed, { account: acct(s), err: s.syncError }) : fmt(L.synced, { account: acct(s), n: s.messages });
    $('modego').hidden = !!s.modeSet; for (const el of document.querySelectorAll('#mode .opt, #forrow')) el.hidden = !!s.modeSet || (el.id === 'forrow' && picked() === 'off');
    $('modewait').hidden = !s.modeSet; $('modewait').textContent = L.modeWait;
    if (s.error) msg(explain(s.error));
  }
  if (s.step === 'error') $('errtext').textContent = s.error || '';
  if (s.step === 'done') {
    msg('');
    const summary = s.alreadyLinked ? L.modeSaved : L.doneText;
    $('donetext').textContent = fmt(summary, { account: acct(s), n: s.messages, mode: L.modes[s.mode] || L.unknownMode });
    clearInterval(timer); timer = undefined;
  }
}
timer = setInterval(poll, 1000);
poll();
</script></body></html>`
