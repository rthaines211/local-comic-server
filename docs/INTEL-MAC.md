# LCS on an Intel Mac

LCS, the Mac app, needs a Mac with Apple silicon (M1 or newer). Its server runs on an
Intel Mac too, without the window: you set it up once in Terminal, and after that it
starts by itself when you log in. Takes about ten minutes.

Not sure which Mac you have? Apple menu → **About This Mac**. "Processor: Intel" means
this page is for you.

## Set it up

Open **Terminal** (⌘Space, type Terminal). Paste each gray box and press Return.

1. **Apple's tools.** A window asks: choose **Install**, and wait until it is done.

   ```sh
   xcode-select --install
   ```

2. **Go.** Download the Intel version (`darwin-amd64.pkg`) from
   [go.dev/dl](https://go.dev/dl/) and open it. Then close Terminal and open it again.

3. **LCS's server.** Takes a few minutes and says little.

   <!-- test: install -->
   ```sh
   go install github.com/rthaines211/gutter-server@latest
   ```

4. **A folder for your comics.** Put them in `Comics` in your home folder, one folder for
   each series. Keep them out of Documents, Desktop and Downloads: macOS
   asks for permission there.

   <!-- test: folders -->
   ```sh
   mkdir -p ~/Comics ~/Library/LCS
   open ~/Comics
   ```

5. **A password.** Type one of your own in place of `four-words-of-yours`. Letters,
   numbers and dashes only.

   <!-- test: settings -->
   ```sh
   cat > ~/Library/LCS/config.yaml <<END
   port: 8081
   password: "four-words-of-yours"
   comic_dirs: ["$HOME/Comics"]
   db_path: "$HOME/Library/LCS/library.db"
   END
   chmod 600 ~/Library/LCS/config.yaml
   ```

6. **Start it,** now and every time you log in.

   <!-- test: start -->
   ```sh
   mkdir -p ~/Library/LaunchAgents
   cat > ~/Library/LaunchAgents/lcs-server.plist <<END
   <?xml version="1.0" encoding="UTF-8"?>
   <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
   <plist version="1.0"><dict>
     <key>Label</key><string>lcs-server</string>
     <key>ProgramArguments</key><array>
       <string>$HOME/go/bin/gutter-server</string>
       <string>-config</string><string>$HOME/Library/LCS/config.yaml</string>
     </array>
     <key>WorkingDirectory</key><string>$HOME/Library/LCS</string>
     <key>RunAtLoad</key><true/>
     <key>KeepAlive</key><true/>
     <key>StandardErrorPath</key><string>$HOME/Library/LCS/server.log</string>
   </dict></plist>
   END
   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/lcs-server.plist
   ```

   Does macOS ask whether it may accept connections? Choose **Allow**.

## Read on your iPad

1. On the Mac, open `http://localhost:8081`. The password is the one you typed; the name
   can be anything.
2. Press **Show Scan Code**.
3. In SpinRack: **Add server** → **LCS** → **Scan the code in LCS**.

The iPad has to be on the same Wi-Fi, and the Mac has to be awake.

## Later

| You want to | Do this |
|---|---|
| Add comics | Put them in `Comics`. LCS looks every half hour, or press **Scan** in `http://localhost:8081/_admin/`. |
| Update | Step 3 again, then the line below. |
| See what is wrong | `tail -20 ~/Library/LCS/server.log`. A start that failed ends with `stopped because:` and the reason. |
| Stop it for good | `launchctl bootout gui/$(id -u)/lcs-server`, and throw away `lcs-server.plist` in `~/Library/LaunchAgents`. Your comics stay. |

After an update or a change in `config.yaml`:

<!-- test: restart -->
```sh
launchctl kickstart -k gui/$(id -u)/lcs-server
```

## Tested

GitHub follows steps 3 to 6 on an Intel Mac with macOS 15 each time this page changes, up to
the picture of a page and a restart (`scripts/check-intel-guide.sh`). Not tried: older
versions of macOS, a real iPad with it, and the two installers of steps 1 and 2.
