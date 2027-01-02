# MikoAI

A lightweight Linux desktop chat for local [Ollama](https://ollama.com/) models.
It remembers your model choice and keeps chat history in memory until you close
the window.

![MikoAI showing a conversation with a local Gemma model about why stars twinkle](docs/mikoai-chat.png)

## Install

```sh
git clone https://github.com/mikothedog/mikoai.git
cd mikoai
./install.sh
```

On Arch Linux and Ubuntu, the installer uses sudo for missing packages and
offers to set up Ollama and a first model if needed. Open **MikoAI** from
your applications menu or run `~/.local/bin/mikoai`.

To update, run `git pull --ff-only` and `./install.sh` again. If upgrading
from browser storage, reselect your model once before sending CLI prompts.

## Chat

Choose a model in the dropdown. **Enter** sends a message and **Shift+Enter**
starts a new line. Use `Ctrl+L` to focus the input and `Ctrl+G` to scroll to the end.

```sh
mikoai --list-models
mikoai --model llama3.2:1b "Why is the sky blue?"
mikoai --no-tools
```

## Tools

- **Web search and page reading** — Save a [TinyFish key](https://agent.tinyfish.ai/api-keys)
  in `~/.config/mikoai/tinyfish.key`, run `chmod 600 ~/.config/mikoai/tinyfish.key`
  and restart. If you use `XDG_CONFIG_HOME`, replace `~/.config` with that directory.
  Tool-capable models can send queries and URLs containing chat details to TinyFish.
- **Files and shell commands** — Each request needs your approval. Commands run
  as your user and return their output to the model.
- **Tool limits** — Each user message allows up to 16 tool calls. If the model
  requests the same tool with the same input a third time, MikoAI skips that
  call and asks the model to answer using the results it already has.
- **Private chat** — Run `mikoai --no-tools` to disable all tools.

[Development and testing](DEVELOPMENT.md) · [MIT license](LICENSE)
