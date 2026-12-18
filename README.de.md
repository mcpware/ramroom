# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · **Deutsch** · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

## Claude Code und Codex belegen zu viel RAM? Was hilft, wenn der PC einfriert

Ramroom verteilt den Arbeitsspeicher zwischen Claude Code und Codex. Die Agenten arbeiten parallel weiter. Bei knappem RAM warten große Aufgaben.

[Deutsch · Ramroom ↗](https://mcpware.github.io/ramroom/de/) · [English](README.md)

Ein Agent lässt den Browser offen, ein anderer eine alte Sitzung. Starten beide eine Datenanalyse, rechnet jeder mit dem gesamten freien Speicher.

Ramroom reserviert beim Start Speicher in einer gemeinsamen Warteschlange. Es lernt aus früheren Läufen und gibt überschüssige Reserven frei, sobald der Verbrauch stabil ist.

### Beispiel mit 16 GB RAM

| Ohne Ramroom | Mit Ramroom |
| --- | --- |
| ![Ohne Ramroom](docs/img/without.jpg) | ![Mit Ramroom](docs/img/with.jpg) |
| Tests brauchen 3 GB, ein Backtest 7 GB und der Build 4 GB. Dazu kommen 3 GB für den offenen Browser. Zusammen sind das 17 GB. Ein Rechner mit 16 GB RAM kann dabei einfrieren. | Tests und Build laufen parallel. Der Backtest mit 7 GB wartet. Bei knappem RAM kann Ramroom zuerst den Browser schließen, den der Agent offen gelassen hat. |

## Erste Schritte

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Bitte Claude anschließend um „`set up ramroom`“.

### Codex · Linux / macOS / Windows

[Download · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

Legen Sie das Programm für Ihr System im PATH ab und führen Sie diese Befehle aus. Ersetzen Sie analysis.py durch Ihr Skript.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

Füge den von `ramroom setup` angezeigten Hook in `~/.codex/hooks.json` ein.

### Brauche ich für jeden Git-Worktree eine eigene Warteschlange?

Nein. Auf demselben Rechner nutzen alle Worktrees eines Benutzerkontos standardmäßig dieselbe Warteschlange. Starte schwere Aufgaben mit `ramroom run -- <Befehl>`. Sie laufen parallel, solange der RAM reicht. Mit `ramroom board` siehst du die gemeinsame Warteschlange.

### Müssen auch kleine Aufgaben warten?

Bei genügend RAM laufen Aufgaben parallel. Bekannte kleine Befehle haben Vorrang. Eine Aufgabe meldet 8 GiB an und braucht zwei Minuten lang nur 2 GiB. Dann kann Ramroom mit 3 GiB rechnen.

### Kann Ramroom Sitzungen schließen?

Ja, je nach Einstellung kann es bestimmte inaktive Claude-Sitzungen und automatisierte Browser schließen. Gespeicherte Chats lassen sich wieder öffnen. Entwürfe können verloren gehen.

[Funktionsweise ↗](docs/how-it-works.md) · [Werkzeuge vergleichen ↗](docs/similar-tools.md) · [MIT](LICENSE)
