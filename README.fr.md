# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · **Français** · [Português](README.pt.md) · [Русский](README.ru.md)

## Claude Code et Codex saturent la RAM et le PC se bloque ?

Ramroom aide Claude Code et Codex à partager la mémoire vive. Les agents continuent à travailler en parallèle. Les tâches lourdes attendent si la RAM vient à manquer.

[Français · Ramroom ↗](https://mcpware.github.io/ramroom/fr/) · [English](README.md)

Un agent laisse son navigateur ouvert, un autre garde une ancienne session. Au moment de lancer deux analyses, chacun croit disposer de toute la mémoire libre.

Ramroom réserve la mémoire au démarrage de chaque tâche dans une file commune. Il tient compte des exécutions précédentes et réduit la réservation quand la consommation se stabilise.

### Exemple sur un PC avec 16 Go de RAM

| Sans Ramroom | Avec Ramroom |
| --- | --- |
| ![Sans Ramroom](docs/img/without.jpg) | ![Avec Ramroom](docs/img/with.jpg) |
| Les tests demandent 3 Go, le backtest 7 Go et la compilation 4 Go. Le navigateur resté ouvert occupe encore 3 Go. Il faudrait 17 Go en tout. Avec 16 Go de RAM, le PC risque de se bloquer. | Les tests et la compilation tournent en parallèle. Le backtest de 7 Go attend. Si la mémoire vient à manquer, Ramroom peut fermer en priorité le navigateur laissé ouvert par l’agent. |

## Premiers pas

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Demandez ensuite à Claude « `set up ramroom` ».

### Codex · Linux / macOS / Windows

[Télécharger · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

Placez le programme adapté à votre système dans le PATH et lancez ces commandes. Remplacez analysis.py par votre script.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

Ajoutez le hook indiqué par `ramroom setup` dans `~/.codex/hooks.json`.

### Faut-il configurer Ramroom dans chaque worktree Git ?

Non. Sur une même machine, les worktrees d’un même compte utilisateur partagent la file par défaut. Lancez les tâches lourdes avec `ramroom run -- <commande>`. Elles peuvent tourner en parallèle tant qu’il reste assez de RAM. Pour voir la file commune, utilisez `ramroom board`.

### Les petites tâches doivent-elles attendre ?

Les tâches peuvent tourner ensemble si la mémoire suffit. Les commandes légères connues sont prioritaires. Une tâche qui demande 8 Gio et reste à 2 Gio pendant deux minutes peut être comptée pour 3 Gio.

### Ramroom peut-il fermer mes sessions ?

Oui, selon vos réglages. Certaines sessions Claude inactives et certains navigateurs automatisés peuvent être fermés. Vous pouvez rouvrir une conversation enregistrée, mais perdre un brouillon.

[Fonctionnement ↗](docs/how-it-works.md) · [Comparer les outils ↗](docs/similar-tools.md) · [MIT](LICENSE)
