package onboard

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
)

// page returns the onboarding HTML and its Content-Security-Policy. Scripts
// and styles run only with this response's nonce; the page talks only to its
// own origin.
func page() (string, string) {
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
	return strings.ReplaceAll(pageHTML, "{{NONCE}}", nonce), csp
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
<p data-t="lead"></p>

<section id="method" hidden>
  <h2 data-t="methodH"></h2>
  <p data-t="methodNote"></p>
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
  <p data-t="modeNote"></p>
  <label class="opt"><input type="radio" name="mode" value="off"><b data-t="offName"></b><small data-t="offNote"></small></label>
  <label class="opt"><input type="radio" name="mode" value="ask" checked><b data-t="askName"></b><small data-t="askNote"></small></label>
  <label class="opt"><input type="radio" name="mode" value="on"><b data-t="onName"></b><small data-t="onNote"></small></label>
  <p id="forrow"><span data-t="forLabel"></span><select id="for"><option value="" data-t="forAlways"></option><option value="1h" data-t="for1h"></option><option value="1d" data-t="for1d"></option><option value="1w" data-t="for1w"></option></select></p>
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
  title: "Link WhatsApp to Better-WA-CLI",
  lead: "Your agent opened this page. What happens here stays on this computer: the agent never sees the QR code or the pairing code.",
  methodH: "Step 1. How do you want to link?",
  methodNote: "This adds a linked device to your WhatsApp account, like WhatsApp Web. You can remove it any time in WhatsApp → Settings → Linked devices.",
  useQr: "Show a QR code",
  usePhone: "Link with my phone number instead",
  phoneNote: "Enter your WhatsApp number in international format. You will get an 8-character code to type on your phone.",
  phonePh: "+7 999 123-45-67",
  getCode: "Get a code",
  connecting: "Connecting to WhatsApp…",
  scanH: "Step 2. Scan the QR code",
  scanNote: "On your phone: WhatsApp → Settings → Linked devices → Link a device. The code refreshes by itself.",
  codeH: "Step 2. Enter this code on your phone",
  codeNote: "On your phone: WhatsApp → Settings → Linked devices → Link a device → Link with phone number instead.",
  modeH: "Step 3. What may the agent do?",
  modeNote: "Reading and searching always work. You can change this later with wacli write-access off, ask or on.",
  offName: "Read only",
  offNote: "Reads and searches; refuses to send, edit or delete anything.",
  askName: "Ask me each time (recommended)",
  askNote: "Every message or action opens a window on this Mac with the recipient and the full text. It goes out only when you press Send.",
  onName: "Write freely",
  onNote: "Sends, edits and deletes without asking. Only for an agent you trust: a message it reads could talk it into writing as you. A window on this Mac confirms this choice.",
  forLabel: "For",
  forAlways: "until I change it",
  for1h: "1 hour", for1d: "1 day", for1w: "1 week",
  save: "Save",
  syncing: "Linked as {account}. Loading recent history from your phone…",
  synced: "Linked as {account}. History loaded: {n} messages.",
  syncFailed: "Linked as {account}. History sync stopped: {err}. The agent can run wacli sync later.",
  modeWait: "Saved. Finishing the history sync, keep the phone online…",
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
   nothing_to_retry: "There is nothing to retry right now. Wait for the page to update.",
   not_waiting_for_mode: "The write mode can't be changed right now: it was saved already, or a confirmation window is still open (answer it).",
   bad_mode: "Pick one of the options, then press Save.",
   not_confirmed: "Not confirmed in the window. Choose again.",
   store_failed: "Couldn't save the write mode in the Keychain. Choose again, or run wacli write-access in a terminal."
  }
 },
 ru: {
  title: "Подключение WhatsApp к Better-WA-CLI",
  lead: "Эту страницу открыл ваш агент. Всё, что здесь происходит, остаётся на этом компьютере: агент не видит ни QR, ни код привязки.",
  methodH: "Шаг 1. Как подключить?",
  methodNote: "В ваш аккаунт WhatsApp добавится связанное устройство, как WhatsApp Web. Удалить его можно в любой момент: WhatsApp → Настройки → Связанные устройства.",
  useQr: "Показать QR-код",
  usePhone: "Подключить по номеру телефона",
  phoneNote: "Введите свой номер WhatsApp в международном формате. Появится код из 8 символов, его нужно ввести на телефоне.",
  phonePh: "+7 999 123-45-67",
  getCode: "Получить код",
  connecting: "Подключаемся к WhatsApp…",
  scanH: "Шаг 2. Отсканируйте QR-код",
  scanNote: "На телефоне: WhatsApp → Настройки → Связанные устройства → Привязка устройства. Код обновляется сам.",
  codeH: "Шаг 2. Введите этот код на телефоне",
  codeNote: "На телефоне: WhatsApp → Настройки → Связанные устройства → Привязка устройства → Привязать по номеру телефона.",
  modeH: "Шаг 3. Что можно агенту?",
  modeNote: "Читать и искать можно всегда. Поменять потом: wacli write-access off, ask или on.",
  offName: "Только чтение",
  offNote: "Читает и ищет, ничего не отправляет, не правит и не удаляет.",
  askName: "Спрашивать каждый раз (рекомендуем)",
  askNote: "На каждое сообщение или действие на этом Mac откроется окно с получателем и полным текстом. Уйдёт только после кнопки «Отправить».",
  onName: "Писать без вопросов",
  onNote: "Отправляет, правит и удаляет, не спрашивая. Только для агента, которому вы доверяете: прочитанное сообщение может уговорить его написать от вашего имени. Этот выбор подтверждается в окне на Mac.",
  forLabel: "На",
  forAlways: "пока не поменяю",
  for1h: "1 час", for1d: "1 день", for1w: "1 неделю",
  save: "Сохранить",
  syncing: "Подключено: {account}. Загружаем недавнюю историю с телефона…",
  synced: "Подключено: {account}. История загружена: {n} сообщений.",
  syncFailed: "Подключено: {account}. Загрузка истории остановилась: {err}. Агент может запустить wacli sync позже.",
  modeWait: "Сохранено. Догружаем историю, не выключайте телефон…",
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
   nothing_to_retry: "Сейчас нечего повторять. Дождитесь, пока страница обновится.",
   not_waiting_for_mode: "Режим сейчас не поменять: он уже сохранён или открыто окно подтверждения (ответьте в нём).",
   bad_mode: "Выберите вариант и нажмите «Сохранить».",
   not_confirmed: "Не подтверждено в окне. Выберите ещё раз.",
   store_failed: "Не удалось сохранить режим в Keychain. Выберите ещё раз или выполните wacli write-access в терминале."
  }
 }
};
const LANG = (navigator.languages || [navigator.language || '']).map(l => l.toLowerCase().split('-')[0]).find(l => l in S) || 'en';
const L = S[LANG];
document.documentElement.lang = LANG;
document.title = L.title;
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

$('qrgo').onclick = () => post('start', {}, $('qrgo'));
$('phonego').onclick = () => post('start', { phone: $('phone').value }, $('phonego'));
$('phone').onkeydown = e => { if (e.key === 'Enter') $('phonego').click(); };
$('retry').onclick = () => post('retry', {}, $('retry'));
const picked = () => document.querySelector('input[name=mode]:checked').value;
for (const r of document.querySelectorAll('input[name=mode]')) r.onchange = () => { $('forrow').hidden = picked() === 'off'; };
$('modego').onclick = () => post('mode', { mode: picked(), for: picked() === 'off' ? '' : $('for').value }, $('modego'));

let lastQr = '', timer, seeded = false;
async function poll() {
  if (!timer) return;
  let s;
  try { const res = await fetch(base + 'state', { cache: 'no-store' }); s = await res.json(); if (!res.ok) { msg(explain(s.error)); clearInterval(timer); timer = undefined; return; } }
  catch { msg(L.gone); return; }
  if ($('msg').textContent === L.gone) msg('');
  for (const id of ['method', 'connecting', 'scan', 'code', 'mode', 'done', 'error']) $(id).hidden = s.step !== id;
  // The SVG is drawn by this local wacli from WhatsApp's login code, never fetched from a site
  if (s.step === 'scan' && s.qrSvg !== lastQr) { $('qr').innerHTML = s.qrSvg; lastQr = s.qrSvg; }
  if (s.step === 'code') $('paircode').textContent = s.pairCode || '';
  if (s.step === 'mode') {
    if (!seeded && (s.mode === 'off' || s.mode === 'ask' || s.mode === 'on')) {
      const r = document.querySelector('input[name=mode][value="' + (s.mode === 'off' ? 'ask' : s.mode) + '"]'); if (r) r.checked = true; seeded = true;
      $('forrow').hidden = picked() === 'off';
    }
    $('sync').textContent = s.syncing ? fmt(L.syncing, { account: acct(s) }) : s.syncError ? fmt(L.syncFailed, { account: acct(s), err: s.syncError }) : fmt(L.synced, { account: acct(s), n: s.messages });
    $('modego').hidden = !!s.modeSet; for (const el of document.querySelectorAll('#mode .opt, #forrow')) el.hidden = !!s.modeSet || (el.id === 'forrow' && picked() === 'off');
    $('modewait').hidden = !s.modeSet; $('modewait').textContent = L.modeWait;
    if (s.error) msg(explain(s.error));
  }
  if (s.step === 'error') $('errtext').textContent = s.error || '';
  if (s.step === 'done') {
    $('donetext').textContent = fmt(L.doneText, { account: acct(s), n: s.messages, mode: L.modes[s.mode] || s.mode });
    clearInterval(timer); timer = undefined;
  }
}
timer = setInterval(poll, 1000);
poll();
</script></body></html>`
