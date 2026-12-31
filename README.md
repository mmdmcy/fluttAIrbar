# fluttAIrbar

System-tray app that shows the usage limits of Codex (ChatGPT), Claude and Cursor, read from the sessions already on the device, plus `fluttairbar-cli`, a command line for the AI coding tools on that device. Built with Flutter for Linux, Windows and macOS.

It never asks for a password or signs in. It reads the local CLI sessions only. Inspired by [steipete/CodexBar](https://github.com/steipete/CodexBar).


## Layout

- `lib/`: The app: tray and panel, the usage providers, the CLI sessions and auth readers, harness and skill management.
- `cli/`: Pure-Go `fluttairbar-cli` (stdlib only, zero third-party deps), cross-compiles to Linux, macOS, and Windows from any host.
- `tool/`: `fluttairbar_cli.dart` (Dart entrypoint), `install_linux.sh`, `smoke_codex.dart`, `update_harnesses.dart`.
- `test/`: Unit tests.
- `assets/`: Tray and app icons.
- `docs/`: [Features](docs/features.md), [authentication](docs/auth.md), [run and install](docs/run.md), [harness updates](docs/harness-updates.md), [command line](docs/cli.md), [privacy and platforms](docs/privacy-and-platforms.md), and [the harness runbooks](docs/harnesses/README.md).
- `plugins/pstack/`, `skills/fluttairbar/`: A plugin and a skill for coding agents.


## Status

| Check                                     | Linux | macOS | Windows |
|-------------------------------------------|-------|-------|---------|
| `go test ./...` (`cli/`)                  | Y     | N     | N       |
| `GOOS=darwin GOARCH=arm64 go build` (`cli/`) | Y  | Y     | -       |
| `GOOS=windows GOARCH=amd64 go build` (`cli/`) | Y | -     | Y       |
| `flutter analyze`                         | Y     | N     | N       |
| `flutter test` (192 tests)                | Y     | N     | N       |
| `dart run tool/fluttairbar_cli.dart --help` | Y   | N     | N       |
| `flutter build linux --release`           | N     | -     | -       |
| The tray panel, run by hand               | N     | N     | N       |

N: not run there. `-`: not a target of that check.


## Use

Build the standalone command-line tool (no Flutter or Dart needed):

```sh
cd cli
go build -o ~/.local/bin/fluttairbar-cli ./cmd/fluttairbar-cli
fluttairbar-cli usage
```

Run the desktop tray app:

```sh
flutter pub get
flutter run -d linux
```

`tool/install_linux.sh` installs the Linux bundle and `fluttairbar-cli`. The run and install steps for each system are in [docs/run.md](docs/run.md). The command line is in [docs/cli.md](docs/cli.md).


## Build

Flutter with desktop support enabled:

```sh
flutter build linux --release
flutter build macos --release
```

Windows: `flutter build windows --release`. The tests are in `test/` and run with `flutter test`.


## License

MIT, see [LICENSE](LICENSE). Unofficial: not affiliated with OpenAI, Anthropic, Cursor or CodexBar.
