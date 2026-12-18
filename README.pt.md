# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · **Português** · [Русский](README.ru.md)

## Claude Code e Codex consomem toda a RAM e o PC trava?

O Ramroom ajuda o Claude Code e o Codex a compartilhar a RAM. Os agentes continuam trabalhando em paralelo. As tarefas pesadas esperam quando falta memória.

[Português · Ramroom ↗](https://mcpware.github.io/ramroom/pt/) · [English](README.md)

Um agente deixa o navegador aberto e outro mantém uma sessão antiga. Quando iniciam análises de dados ao mesmo tempo, os dois contam com toda a memória disponível.

O Ramroom reserva memória para cada tarefa ao iniciar, em uma fila compartilhada. Ele aprende com execuções anteriores e reduz a reserva quando o consumo se estabiliza.

### Exemplo com 16 GB de RAM

| Sem Ramroom | Com Ramroom |
| --- | --- |
| ![Sem Ramroom](docs/img/without.jpg) | ![Com Ramroom](docs/img/with.jpg) |
| Os testes usam 3 GB, o backtest usa 7 GB e a compilação usa 4 GB. O navegador que ficou aberto ocupa mais 3 GB. Ao todo são 17 GB e um computador com 16 GB de RAM pode travar. | Os testes e a compilação rodam juntos. O backtest de 7 GB espera. Se faltar memória, o Ramroom pode fechar primeiro o navegador que o agente deixou aberto. |

## Primeiros passos

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Depois, diga ao Claude “`set up ramroom`”.

### Codex · Linux / macOS / Windows

[Baixar · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

Coloque o programa para seu sistema no PATH e execute estes comandos. Substitua analysis.py pelo seu próprio script.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

Adicione a `~/.codex/hooks.json` o hook que aparece ao executar `ramroom setup`.

### Preciso configurar o Ramroom em cada worktree do Git?

Não. No mesmo computador, todos os worktrees da mesma conta de usuário compartilham a fila por padrão. Use `ramroom run -- <comando>` para tarefas pesadas. Elas podem rodar em paralelo enquanto houver RAM suficiente. Veja a fila com `ramroom board`.

### As tarefas pequenas também esperam?

Se houver memória, elas rodam em paralelo. Comandos leves conhecidos têm prioridade. Se uma tarefa pedir 8 GiB e usar apenas 2 GiB por dois minutos, a fila pode considerar 3 GiB.

### O Ramroom pode fechar minhas sessões?

Sim, conforme a configuração. Ele pode fechar certas sessões ociosas do Claude e navegadores automatizados. É possível reabrir conversas salvas, mas você pode perder rascunhos.

[Como funciona ↗](docs/how-it-works.md) · [Comparar ferramentas ↗](docs/similar-tools.md) · [MIT](LICENSE)
