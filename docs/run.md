# Run and install

The app needs Flutter with desktop support enabled.

Needs [Flutter](https://docs.flutter.dev/get-started/install) with desktop enabled.

```bash
# Linux deps (Debian/Ubuntu/Mint)
sudo apt install libgtk-3-dev libayatana-appindicator3-dev libsqlite3-dev rsync

git clone https://github.com/mmdmcy/fluttAIrbar.git
cd fluttAIrbar
flutter pub get
flutter run -d linux
# or: flutter build linux --release
```

On macOS, install the Xcode command-line components once, then use the native
Apple Silicon desktop target:

```bash
sudo xcodebuild -license accept
sudo xcodebuild -runFirstLaunch

flutter config --enable-macos-desktop
flutter pub get
flutter run -d macos
# or: flutter build macos --release
```

The release bundle is written to
`build/macos/Build/Products/Release/fluttairbar.app`. To install it locally:

```bash
ditto build/macos/Build/Products/Release/fluttairbar.app \
  /Applications/fluttAIrbar.app
open /Applications/fluttAIrbar.app
```

Install the complete release bundle in a stable location before configuring it
as a login application. Development builds must not be registered for startup.
On Linux, `tool/install_linux.sh` does all of the following and also installs
`fluttairbar-cli` (the previous bundle is kept as `fluttairbar.bak-TIME`):

```bash
tool/install_linux.sh
```

By hand, the same steps:

```bash
flutter build linux --release
mkdir -p "$HOME/.local/opt/fluttairbar" "$HOME/.local/bin"
# Replace x64 with the generated architecture directory when needed.
rsync -a --delete build/linux/x64/release/bundle/ \
  "$HOME/.local/opt/fluttairbar/"
ln -sfn "$HOME/.local/opt/fluttairbar/fluttairbar" \
  "$HOME/.local/bin/fluttairbar"
```

Configure the desktop's startup manager to run `fluttairbar --background`. The app
then starts quietly in the tray; click the tray icon to open the small usage
panel. It does not need administrator permissions and never changes startup
configuration itself.

Headless smoke check (Codex only; run only in a private terminal because it
prints account and usage details):

```bash
dart run tool/smoke_codex.dart
```
