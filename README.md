# VX

Read and live-watch your own local chat history from a desktop messaging app, on macOS, entirely offline.

VX extracts the messaging app's local SQLCipher database key from the running process, decrypts the local databases on your machine, and serves them through a local HTTP API and an MCP server so you (or an AI agent) can query chats, messages, contacts, and search. Nothing is uploaded anywhere.

## Legal / ethics

> **Use VX only on your own data, from your own account, on your own computer.**
>
> - Reading another process's memory requires **System Integrity Protection (SIP) to be disabled**. Disabling SIP lowers your Mac's security. Understand the risk before doing so, and consider re-enabling SIP when you are done.
> - You are responsible for complying with the messaging app's terms of service and the laws that apply to you.
> - Do not use VX to access anyone else's data.
>
> See [DISCLAIMER.md](DISCLAIMER.md).

## Requirements

- macOS on Apple Silicon (arm64)
- SIP disabled
- The messaging app installed, signed in to your own account, and its local data present on this Mac
- Go 1.24+ only if you install from source

Windows and Linux are not supported.

## Install

Install script (downloads the latest release binary, falls back to `go install` if Go is present):

```sh
curl -fsSL https://raw.githubusercontent.com/SichangHe/vx/main/install.sh | sh
```

Or with Go:

```sh
go install github.com/SichangHe/vx@latest
```

The binary is named `vx`. If the install script places it in `$HOME/.local/bin`, make sure that directory is on your `PATH`.

## Quick start

1. Capture the database key. The reliable way is to let VX restart the app so the key is derived at startup while VX is attached:

   ```sh
   vx key --restart
   ```

   Without `--restart`, VX attaches to the running app and waits for you to open a chat (which opens a database). The captured key is stored in VX's local config, so you only do this once.

2. Start the local server and keep it synced as new messages arrive:

   ```sh
   vx server --auto-decrypt
   ```

   The server listens on `127.0.0.1:5030` by default and serves a REST JSON API (chats, messages, contacts, search) and MCP.

3. Point an AI agent at it. Configure an MCP client with the SSE endpoint:

   ```
   http://127.0.0.1:5030/sse
   ```

   The agent can then call tools to query chats, messages, and contacts.

## Commands reference

| Command | Description |
| --- | --- |
| `vx` | Launch the interactive terminal UI. |
| `vx key` | Capture the database master key from the running app and store it in VX's local config. Add `--restart` / `-r` to restart the app for a reliable one-shot capture. |
| `vx decrypt` | Decrypt all local databases into a work directory using the captured key. |
| `vx server` | Start the local HTTP + MCP server (default `127.0.0.1:5030`). |

`vx decrypt` and `vx server` share these flags:

| Flag | Description |
| --- | --- |
| `-k`, `--data-key` | Database key (defaults to the key captured by `vx key`). |
| `-d`, `--data-dir` | The app's local data directory. |
| `-w`, `--work-dir` | Directory for decrypted output. |
| `-p`, `--platform` | Platform, `darwin`. |
| `-v`, `--version` | App major version, `4`. |

`vx server --auto-decrypt` keeps the decrypted databases synced live as new messages arrive.

## How it works

1. `vx key` reads the app's local database key from the running process (via a debugger breakpoint).
2. `vx decrypt` uses that key to decrypt the app's SQLCipher v4 databases into a work directory on your machine.
3. `vx server` serves the decrypted data over a local REST JSON API and MCP (SSE at `/sse`). With `--auto-decrypt` it re-decrypts as the source databases change.

Everything runs locally. Treat the key and decrypted output as sensitive: they contain your private messages.

## Credits

VX is a fork of [chatlog](https://github.com/sjzar/chatlog) by sjzar, licensed under the Apache License 2.0. Thanks to the upstream authors and contributors. Upstream copyright and license notices are retained.

## License

Apache License 2.0. See [LICENSE](LICENSE).
