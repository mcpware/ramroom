# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · **Русский**

## Claude Code и Codex занимают всю оперативную память и компьютер зависает?

Ramroom помогает Claude Code и Codex делить оперативную память. Агенты работают параллельно. Если памяти мало, тяжёлые задачи ждут своей очереди.

[Русский · Ramroom ↗](https://mcpware.github.io/ramroom/ru/) · [English](README.md)

Один агент оставил браузер открытым, другой забыл про старый сеанс. Когда оба запускают анализ данных, каждый рассчитывает на всю свободную память.

Ramroom ведёт общую очередь и резервирует память при запуске задачи. Он учитывает прошлые запуски и уменьшает резерв, когда расход памяти стабилизируется.

### Пример для компьютера с 16 ГБ ОЗУ

| Без Ramroom | С Ramroom |
| --- | --- |
| ![Без Ramroom](docs/img/without.jpg) | ![С Ramroom](docs/img/with.jpg) |
| Тестам нужно 3 ГБ, бэктесту 7 ГБ, сборке 4 ГБ. Ещё 3 ГБ занимает открытый браузер. Всего нужно 17 ГБ, и компьютер с 16 ГБ ОЗУ может зависнуть. | Тесты и сборка идут параллельно. Бэктесту нужно 7 ГБ, поэтому он ждёт. Если памяти мало, Ramroom может сначала закрыть браузер, который агент оставил открытым. |

## Быстрый старт

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Затем напишите Claude «`set up ramroom`».

### Codex · Linux / macOS / Windows

[Скачать · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

Добавьте программу для своей системы в PATH и выполните эти команды. Замените analysis.py своим скриптом.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

Добавьте в `~/.codex/hooks.json` хук, который покажет `ramroom setup`.

### Мелкие задачи тоже ждут?

Если памяти хватает, задачи идут параллельно. Знакомые лёгкие команды получают приоритет. Если задача запросила 8 ГиБ и две минуты использует только 2 ГиБ, очередь может учитывать 3 ГиБ.

### Может ли Ramroom закрыть мой сеанс?

Да, в зависимости от настроек. Он может закрывать некоторые неактивные сеансы Claude и браузеры под управлением агентов. Сохранённые чаты можно открыть снова, но черновики могут пропасть.

[Как это работает ↗](docs/how-it-works.md) · [Сравнить инструменты ↗](docs/similar-tools.md) · [MIT](LICENSE)
