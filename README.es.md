# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · **Español** · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

## ¿Claude Code y Codex agotan la RAM y se congela tu PC?

Ramroom ayuda a Claude Code y Codex a compartir la RAM. Los agentes siguen trabajando en paralelo. Las tareas pesadas esperan cuando falta memoria.

[Español · Ramroom ↗](https://mcpware.github.io/ramroom/es/) · [English](README.md)

Un agente deja el navegador abierto y otro mantiene una sesión antigua. Al iniciar dos análisis de datos a la vez, cada uno cuenta con toda la memoria libre.

Ramroom reserva memoria al iniciar cada tarea en una cola compartida. Aprende de ejecuciones anteriores y reduce la reserva cuando el consumo se estabiliza.

### Ejemplo con 16 GB de RAM

| Sin Ramroom | Con Ramroom |
| --- | --- |
| ![Sin Ramroom](docs/img/without.jpg) | ![Con Ramroom](docs/img/with.jpg) |
| Las pruebas necesitan 3 GB, el backtest 7 GB y la compilación 4 GB. El navegador que quedó abierto ocupa otros 3 GB. En total son 17 GB y un equipo con 16 GB de RAM puede bloquearse. | Las pruebas y la compilación se ejecutan a la vez. El backtest de 7 GB espera. Si falta memoria, puedes configurar Ramroom para que cierre primero el navegador que el agente dejó abierto. |

## Primeros pasos

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Luego dile a Claude «`set up ramroom`».

### Codex · Linux / macOS / Windows

[Descargar · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

Añade el programa de tu sistema al PATH y ejecuta estos comandos. Sustituye analysis.py por tu propio archivo.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

Añade a `~/.codex/hooks.json` el hook que muestra `ramroom setup`.

### ¿Tengo que configurar Ramroom en cada worktree de Git?

No. En el mismo equipo, todos los worktrees de una cuenta de usuario comparten la cola por defecto. Usa `ramroom run -- <comando>` para las tareas pesadas. Si hay suficiente RAM, se ejecutan en paralelo. Con `ramroom board` puedes ver la cola compartida.

### ¿También esperan las tareas pequeñas?

Si hay memoria suficiente, las tareas se ejecutan en paralelo. Los comandos ligeros conocidos tienen prioridad. Si una tarea pide 8 GiB y usa 2 GiB durante dos minutos, la cola puede contar 3 GiB.

### ¿Puede cerrar mis sesiones?

Sí, según la configuración. Puede cerrar ciertas sesiones inactivas de Claude y navegadores automatizados. Puedes recuperar las conversaciones guardadas, pero perder borradores.

[Cómo funciona ↗](docs/how-it-works.md) · [Comparar herramientas ↗](docs/similar-tools.md) · [MIT](LICENSE)
