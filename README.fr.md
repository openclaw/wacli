<div align="center">
  <picture>
    <source srcset="assets/banner-dark.png" media="(prefers-color-scheme: dark)"/>
    <source srcset="assets/banner-light.png" media="(prefers-color-scheme: light)"/>
    <img src="assets/banner-light.png" alt="Better-WA-CLI"/>
  </picture>

[![version](https://img.shields.io/badge/version-0.3.0-000000?style=flat&colorA=000000&colorB=000000)](FORK.md)
[![based on wacli](https://img.shields.io/badge/based%20on-openclaw%2Fwacli-000000?style=flat&colorA=000000&colorB=000000)](https://github.com/openclaw/wacli)
[![agent skill](https://img.shields.io/badge/agent-skill-000000?style=flat&colorA=000000&colorB=000000)](skills/better-wa-cli/SKILL.md)
[![platform](https://img.shields.io/badge/macOS-000000?style=flat&colorA=000000&colorB=000000&logo=apple)](#installation)
[![license](https://img.shields.io/badge/license-MIT-000000?style=flat&colorA=000000&colorB=000000)](LICENSE)

  <p>
    <a href="#installation">Installation</a> · <a href="skills/better-wa-cli/SKILL.md">Skill</a> · <a href="FORK.md">Ce que change le fork</a> · <a href="https://github.com/TheVilfer/better-wa-cli/issues">Issues</a> · <a href="README.md">English</a> · <a href="README.ru.md">Русский</a> · <a href="README.es.md">Español</a>
  </p>
</div>

**Better-WA-CLI est une CLI WhatsApp et un skill pour agents IA** (Claude Code, Codex et tout agent
qui a un shell) qui fonctionne sur votre propre compte WhatsApp : les agents lisent, cherchent et
envoient des messages, et vous approuvez chaque envoi.

C'est un fork de [`openclaw/wacli`](https://github.com/openclaw/wacli) : un appareil connecté sur le
protocole WhatsApp Web (via [`whatsmeow`](https://github.com/tulir/whatsmeow)) qui copie vos
discussions dans une base SQLite locale avec recherche plein texte. La commande reste `wacli`. Le
fork ajoute ce dont un agent a besoin : un verrou d'écriture avec votre accord, une connexion dans
le navigateur que l'agent ne voit jamais, un seul format JSON pour les résultats et les erreurs, une
sortie compacte et `inbox`. Le petit frère de [better-tg-cli](https://github.com/TheVilfer/better-tg-cli)
pour Telegram.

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
> **Votre compte, votre risque.** C'est un client non officiel : il se connecte comme appareil
> associé à votre téléphone. Les conditions de WhatsApp n'autorisent pas les clients non officiels
> ou automatisés, et WhatsApp bannit les numéros qui se comportent comme des bots : envois en masse
> ou répétés, messages à des inconnus, nouveaux numéros très actifs d'un coup. Utilisez-le comme
> vous utiliseriez WhatsApp vous-même, laissez l'écriture coupée ou en mode `ask`, et lisez
> [FORK.md](FORK.md#threat-model-honest) avant de laisser un agent écrire. Les auteurs ne sont pas
> responsables des numéros bannis.

**Sommaire :** [Pourquoi](#pourquoi-better-wa-cli) · [Installation](#installation) · [Connexion](#connexion) · [Utilisation](#utilisation) · [Écriture](#écriture) · [FAQ](#faq) · [Développement](#développement) · [Confidentialité](#confidentialité) · [Licence](#licence)

## Pourquoi Better-WA-CLI

Conçu pour les agents :

- **Vous approuvez chaque envoi.** Chaque commande a une classe : lecture, locale ou sortante. Les
  actions sortantes (envoi, réaction, modification, suppression, transfert, marquer comme lu,
  administration de groupe, profil, déconnexion, `sync --webhook`) suivent un mode d'écriture
  enregistré sur votre ordinateur : `off` les refuse, `ask` affiche l'action exacte, le destinataire
  et le texte complet dans une fenêtre de confirmation et ne l'exécute qu'après votre oui, `on` les exécute.
  Choisissez le mode sur la page de configuration et cliquez sur Enregistrer.
- **Pas de destinataire deviné.** Le destinataire est toujours un JID ou un numéro de téléphone. Un
  nom de contact est refusé (avec les candidats correspondants quand le nom est trouvé), donc
  « Maman » ne part jamais dans la mauvaise discussion.
- **Une connexion que l'agent ne voit pas.** `wacli onboard` ouvre une page à usage unique sur
  127.0.0.1 : vous y scannez le QR code (généré en local) ou saisissez un code d'association,
  attendez la synchronisation de l'historique et choisissez le mode d'écriture. L'agent ne reçoit
  que des événements JSON : ni le QR, ni le code, ni vos messages.
- **Un seul format JSON.** Avec `--json`, chaque résultat est une seule enveloppe sur stdout, succès
  ou échec, avec un `error_code` stable, un `hint` pour la suite et des `candidates` quand un nom est
  ambigu. Les codes de sortie distinguent erreur d'usage (2), refus (3), écriture coupée (4) et
  compte non associé (5).
- **Sortie économe en tokens.** `--compact` transforme chaque message en un petit objet (`id`,
  `chat`, `from`, `from_name`, `ts`, `text`) avec le nom de l'expéditeur tiré de vos contacts et
  sans champs vides ; `--max-text` raccourcit les longs textes. `inbox` renvoie les discussions non
  lues avec leurs derniers messages en un appel : environ 17 Ko pour 20 discussions au lieu de 46 Ko.
- **Des lectures qui ne changent rien.** Les lectures viennent de la copie locale et ne marquent
  rien comme lu. `--read-only` refuse toute écriture, locale ou sortante.

### Comparaison avec wacli d'origine

|                           | Better-WA-CLI                                          | [openclaw/wacli](https://github.com/openclaw/wacli) |
| ------------------------- | ------------------------------------------------------ | --------------------------------------------------- |
| Envoi par un agent        | off / ask (fenêtre de confirmation par action) / on              | toujours permis sauf `--read-only`                  |
| Destinataire              | JID ou numéro uniquement                               | numéro, JID ou nom approximatif de contact ou de discussion |
| Connexion                 | page dans le navigateur sur 127.0.0.1, ou `wacli auth` | QR dans le terminal (`wacli auth`)                  |
| Erreurs JSON              | une enveloppe sur stdout, `error_code`, codes de sortie | JSON sur stderr, code 1                            |
| JSON des messages         | complet, ou `--compact` (~3× plus petit)               | enregistrements complets en PascalCase              |
| Vue des non-lus           | `wacli inbox`                                          | `chats list --unread` + un `messages list` par discussion |
| Skill pour agent          | [`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md) | aucun                                              |

Tout le reste (synchronisation, récupération d'historique, recherche, médias, groupes, chaînes,
sondages, comptes) est wacli d'origine sans changement. Le fork suit l'original ; voir
[FORK.md](FORK.md) pour la fusion.

## Installation

macOS et Linux, arm64 et x64 :

```bash
brew install thevilfer/tap/better-wa-cli
```

Sans Homebrew ni sudo : `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` place `wacli` dans `~/.local/bin` après avoir vérifié son SHA-256
(`BWA_VERSION=0.3.0` fixe une version, `BWA_INSTALL_DIR` choisit un autre dossier). Lancez ensuite
`wacli --version` : vous devez voir `better-wa-cli 0.3.0 (wacli 0.26.1)`.

Si vous aviez wacli d'origine via Homebrew, désinstallez-le d'abord (`brew uninstall wacli`) : il
n'a pas de verrou d'écriture, et le skill vérifie que `wacli --version` commence par
`better-wa-cli`. Votre stockage existant dans `~/.wacli` continue de fonctionner.

| Où | Ce que vous obtenez | Installation |
| --- | --- | --- |
| [Homebrew](https://github.com/TheVilfer/homebrew-tap) | la CLI | `brew install thevilfer/tap/better-wa-cli` |
| `install.sh` | la CLI dans `~/.local/bin` | `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` |
| [GitHub Releases](https://github.com/TheVilfer/better-wa-cli/releases) | archives et `SHA256SUMS` | téléchargement manuel |
| Plugin Claude Code | le skill | `/plugin install better-wa-cli --marketplace TheVilfer/better-wa-cli` |
| Plugin Codex | le skill | `codex plugin marketplace add TheVilfer/better-wa-cli`, puis `codex plugin add better-wa-cli@better-wa-cli` |
| [skills CLI](https://skills.sh) | le skill pour Cursor, Gemini CLI, OpenCode et d'autres | `npx skills add TheVilfer/better-wa-cli --skill better-wa-cli` |
| Depuis les sources | la CLI | voir [Développement](#développement) |

### Comme skill pour agent

Le skill ([`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md)) apprend à tout agent avec un
shell à utiliser la CLI sans danger : vérifier que la copie locale est à jour, lire avec
`--compact`, ne jamais changer le mode d'écriture de lui-même, n'écrire qu'à des JID, ne jamais
répondre à la fenêtre d'approbation et éviter ce qui mène au bannissement. Les plugins ci-dessus
ne contiennent que le skill : installez aussi la CLI. Depuis un dépôt cloné, reliez plutôt le skill
pour qu'il suive `git pull` :

```bash
ln -sfn "$PWD/skills/better-wa-cli" ~/.claude/skills/better-wa-cli   # Claude Code
ln -sfn "$PWD/skills/better-wa-cli" ~/.codex/skills/better-wa-cli    # Codex
```

## Connexion

**Via votre agent** (le plus simple) : demandez-lui de configurer WhatsApp, ou lancez
`wacli onboard` vous-même. Une page s'ouvre sur 127.0.0.1, où vous :

1. choisissez un QR code ou un code d'association pour votre numéro ;
2. sur le téléphone, ouvrez WhatsApp → Paramètres → Appareils connectés → Connecter un appareil,
   puis scannez le code ou saisissez-le ;
3. attendez la première synchronisation de l'historique ;
4. choisissez le mode d'écriture : coupé, demander à chaque fois, ou écrire librement (une heure,
   un jour, une semaine ou jusqu'à ce que vous le changiez).

L'agent se contente de lancer la commande et d'attendre `done`. La page ne répond que sur un chemin
secret aléatoire, vérifie Host et Origin, ne charge rien depuis Internet et se ferme quand vous avez
fini. Elle s'affiche en anglais, russe, français ou espagnol selon la langue du navigateur.

**Via votre agent, sans navigateur :** l'agent lance `wacli --events auth --phone <votre numéro>` et
vous envoie le code d'association de 8 caractères dans la discussion, ou lance
`wacli --events auth --qr-format png` et vous donne le chemin de l'image du QR. L'un comme l'autre
n'associe que cet ordinateur, on peut donc les faire passer par la discussion. **Dans votre propre
terminal :** `wacli auth` y dessine le QR code. Ensuite, rouvrez la page de configuration pour choisir le mode.

La session est dans `~/.wacli/session.db` (fichier accessible au seul propriétaire) ; le mode
d'écriture est dans `~/.wacli/write-mode` sur macOS. Votre téléphone doit se connecter
au moins tous les ~14 jours, sinon WhatsApp dissocie l'appareil.

## Utilisation

```bash
wacli sync --once --presence-mode quiet       # rafraîchir la copie locale (~30 s) ; quiet garde les notifications du téléphone
wacli sync --follow --presence-mode quiet     # ou la garder à jour en continu, dans un onglet de terminal visible

wacli inbox --limit 20 --per-chat 5           # discussions non lues avec leurs derniers messages
wacli chats list --query "Nora"               # trouver une discussion et son JID
wacli contacts search "Nora"
wacli messages list --chat 15551234567@s.whatsapp.net --limit 15 --after 2026-11-30
wacli messages search "invoice" --has-media --type document
wacli messages context --chat <jid> --id <msg-id> --before 3 --after 3
wacli media download --chat <jid> --id <msg-id>
wacli history backfill --chat <jid>           # demander au téléphone des messages plus anciens

wacli write-access                            # mode actuel
wacli send text --to 15551234567@s.whatsapp.net --message 'on my way'
wacli send text --to <jid> --message 'got it' --reply-to <msg-id>
wacli send react --to <jid> --id <msg-id> --reaction '👍'
wacli send file --to <jid> --file ./invoice.pdf
```

Pour les agents, ajoutez `--read-only --json --compact --max-text 500` à chaque lecture. Un échec
ressemble à ceci :

```console
$ wacli --json send text --to Mom --message 'hi'
{"success":false,"data":null,"error":"--to \"Mom\" is a name: pass a JID or a +E164 phone number (find it with `wacli chats list --query` or `wacli contacts search`)","error_code":"ambiguous_recipient","hint":"find the JID with `wacli --read-only --json chats list --query <name>` or `contacts search <name>` and pass it"}
$ echo $?
2
```

| Code | Signification | `error_code` |
| ---- | ------------- | ------------ |
| 0 | tout va bien | |
| 1 | autre erreur | `not_found`, `store_locked`, `timeout`, `error` |
| 2 | commande invalide, ou le destinataire n'est pas un JID | `usage`, `ambiguous_recipient`, `too_long_to_review` |
| 3 | vous avez refusé, ou aucune fenêtre n'a pu vous demander | `denied`, `no_human_channel` |
| 4 | écriture coupée, ou `--read-only` | `writes_off`, `read_only` |
| 5 | compte non associé | `not_logged_in`, `logged_out` |

`wacli help <groupe> <commande>` affiche toutes les options. Les fichiers de référence du skill
expliquent ce que la liste des options ne dit pas : [lecture](skills/better-wa-cli/reading.md)
(formes JSON, règles de recherche, pagination) et [installation et dépannage](skills/better-wa-cli/setup.md)
(en anglais). Le manuel d'origine de chaque commande est dans [docs/](docs/overview.md).

## Écriture

```bash
wacli write-access          # off | ask | on
wacli write-access ask      # chaque action attend votre oui dans une fenêtre
wacli write-access on --for 1h
wacli write-access off
```

- **off** (par défaut) : toute action sortante se termine avec le code 4. Lecture, synchronisation
  et nettoyage local fonctionnent.
- **ask** : la commande de l'agent ouvre une fenêtre de confirmation avec l'action, le destinataire (nom et
  JID) et le texte complet ; elle ne s'exécute que si vous appuyez sur le bouton, et abandonne après
  90 secondes. Les textes de plus de 1500 caractères sont refusés : personne ne les lit dans une
  fenêtre. Les fenêtres sont pour l'instant en russe.
- **on** : les actions s'exécutent sans question, pendant la durée fixée par `--for`.

Enregistrez le mode directement dans le navigateur. Le verrou empêche un agent honnête
d'agir sans vous ; il n'arrête pas un processus qui l'attaque délibérément (le fichier de session
n'est pas chiffré, le fichier du mode peut être modifié). Détails et plan pour combler cela dans
[FORK.md](FORK.md#threat-model-honest).

## FAQ

**WhatsApp va-t-il bannir mon numéro ?**
C'est possible. Les conditions de WhatsApp n'autorisent pas les clients non officiels, et WhatsApp
surveille les comportements de bot : envois en masse ou répétés, messages à des gens qui ne vous ont
jamais écrit, beaucoup d'actions en peu de temps, numéros récents. Lire et écrire de temps en temps
comme vous le feriez vous-même est le plus sûr. Le skill interdit aux agents les envois en masse,
les boucles sur des destinataires et les nouvelles tentatives automatiques.

**C'est un bot ou l'API WhatsApp Business ?**
Ni l'un ni l'autre. C'est un appareil connecté à votre téléphone, comme WhatsApp Web, et il voit ce
que vous voyez.

**Un agent peut-il envoyer des messages tout seul ?**
Pas en `off` ni en `ask` : en `ask`, chaque action attend votre clic dans une fenêtre de confirmation à
laquelle l'agent ne peut pas répondre depuis son shell, et le skill lui interdit de la cliquer avec
des outils d'interface. La personne qui contrôle la page peut activer le mode `on`. En `on`, l'agent
envoie sans demander jusqu'à la fin de la durée choisie.

**La lecture marque-t-elle les messages comme lus ?**
Non. Les lectures viennent de la copie locale. Seul `wacli chats mark-read` envoie des confirmations
de lecture, et c'est une action sortante derrière le verrou.

**Pourquoi mon téléphone n'affiche plus de notifications ?**
Un simple `wacli sync` vous montre en ligne, et WhatsApp coupe alors les notifications du
téléphone. Passez toujours `--presence-mode quiet`.

**Puis-je utiliser plusieurs comptes ?**
Associez le numéro professionnel dans le navigateur avec `wacli --account work onboard`. Consultez ses discussions non lues avec `wacli --account work inbox`.

**Ça marche sous Linux ou Windows ?**
Linux x64/arm64 et Windows x64 prennent en charge la liaison par navigateur, les comptes séparés et les trois modes. En mode `ask`, chaque action ouvre une page de confirmation dans le navigateur local. Sans accord, elle expire. Sous Windows, extrayez `wacli.exe` du ZIP de la [release](https://github.com/TheVilfer/better-wa-cli/releases/latest).

**Comment mettre à jour ?**
`brew upgrade better-wa-cli`, ou relancez la ligne `install.sh`. Mettez à jour le plugin depuis le
menu des plugins de votre agent. Depuis un dépôt cloné :
`git pull && pnpm build`.

## Développement

La compilation depuis les sources demande Go 1.27+, un compilateur C, Node.js 24+ et pnpm :

```bash
git clone https://github.com/TheVilfer/better-wa-cli && cd better-wa-cli
pnpm install --frozen-lockfile
pnpm build                                    # → dist/wacli, avec la recherche FTS5
ln -sfn "$PWD/dist/wacli" ~/.local/bin/wacli
```

Les vérifications que passe chaque changement :

```bash
GOWORK=off pnpm format:check && GOWORK=off pnpm lint && GOWORK=off pnpm lint:deadcode \
  && GOWORK=off pnpm test && GOWORK=off pnpm build && pnpm docs:site && git diff --check
```

Ce sont les vérifications d'origine ; chaque changement les passe. [AGENTS.md](AGENTS.md) décrit le
code, [FORK.md](FORK.md) liste chaque fichier touché par le fork et la façon de fusionner l'original.

## Désinstallation

1. Sur le téléphone : WhatsApp → Paramètres → Appareils connectés → touchez l'appareil → Déconnexion.
2. Supprimez le stockage : `rm -rf ~/.wacli` (et les stockages des comptes nommés, s'il y en a).
3. Si vous utilisiez le Trousseau, supprimez l’ancien réglage : `security delete-generic-password -s better-wa-cli -a write-mode`.
4. Retirez la CLI : `brew uninstall better-wa-cli`, ou `rm ~/.local/bin/wacli` après `install.sh`.
5. Retirez le skill : désinstallez le plugin dans votre agent, ou
   `rm ~/.claude/skills/better-wa-cli ~/.codex/skills/better-wa-cli` pour les liens.

## Confidentialité

Aucune analyse d'usage. La CLI ne parle qu'aux serveurs de WhatsApp. Vos messages restent dans la
base SQLite locale sur votre machine ; la page de connexion est servie depuis 127.0.0.1 et ne charge
rien depuis Internet.

## Licence

MIT, voir [LICENSE](LICENSE). Basé sur [openclaw/wacli](https://github.com/openclaw/wacli), créé par
[@steipete](https://github.com/steipete) et maintenu par [@dinakars777](https://github.com/dinakars777),
lui-même inspiré de [`whatsapp-cli`](https://github.com/vicentereig/whatsapp-cli) de Vicente Reig.
Sans lien avec WhatsApp ni Meta, ni approuvé par eux ; « WhatsApp » est une marque de son
propriétaire.
