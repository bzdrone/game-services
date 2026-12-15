# AI assistance

Much of the content in this project — code, documentation, written
material, and media such as images, video and sound — has been written,
generated or assisted by AI tools. The author directs and reviews that work
and is responsible for what is published, but readers should assume that
any part of it may have been AI-generated.

Individual files and commits do not carry AI credits; this document is the
acknowledgment for the whole project. The one exception is model-generated
media, which is labeled where it appears (see below).

## Tools and models

### Writing and code

Agents (the tools that do the work):

- [Claude Code](https://claude.com/claude-code)
- Codex
- [GitHub Copilot](https://github.com/features/copilot)
- Gemini
- Antigravity
- [pi](https://github.com/earendil-works/pi) (coding agent)

Models (the agents use them through several services):

| Models | Maker |
|---|---|
| Claude Opus, Claude Sonnet, Claude Haiku | Anthropic |
| GPT Astra, GPT Sol, GPT Terra | OpenAI |
| Gemini 4 Neon | Google |

A lower-cost model (GPT Terra) is used when other usage limits are
reached. Claude Haiku is not chosen directly, but an agent can use it
incidentally for helper tasks, such as reading web pages.

### Generated media

| Tool | Models | Maker | Output |
|---|---|---|---|
| MiniMax | Hailuo | MiniMax | Video |

Every model used to create content is listed above, including models no
longer in use; the lists are updated when a new one is used.

## Kinds of media

Projects may contain media made in different ways. Each project's README
says which kinds it contains.

- **Code-rendered** — an AI coding agent (a text model) writes code, and
  that code draws every frame and synthesizes every sound locally. No model
  produces the pixels or audio. Reproducing the output requires the exact
  rendering code and inputs, which may not be published with the media.
- **Model-generated** — a generative model (see *Generated media* above)
  produces the frames, images or audio directly from prompts or reference
  inputs. Model-generated media is not reproducible from source.
- **Mixed** — code-rendered media that includes model-generated parts, such
  as clips, images or a voice.

Model-generated and mixed media is labeled where it appears — in its README
or description, and on any platform it is published to — naming the
generator and which parts it made.

## Using AI tools with this project

Some material here can be used with AI coding agents. If you do, it is at
your own risk. AI agents act with your permissions: they can run commands,
change or delete files, expose data, and follow instructions hidden in
content they read. Run them only in an environment you control and are
prepared to lose (for example a container, virtual machine or disposable
account), review what they do, and do not give them credentials you are not
willing to lose. The author accepts no liability for any use of AI tools
with this project; see the license for the full warranty disclaimer.

_Last updated: 2026-12-14_
