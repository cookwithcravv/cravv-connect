# Windows checklist

For a person testing a release of cravv-connect on a real Windows PC. It covers
what automated tests cannot see: Windows Hello, notifications, signing in,
console windows and real editors.

Do the parts in this order:

- **[Part 1](#part-1-at-the-screen)** must be done at the PC's own screen.
- **[Part 2](#part-2-over-ssh)** can be done over SSH, also by someone else. It
  needs the daemon that part 1 set up.
- **[Part 3](#part-3-uninstall-at-the-screen)** is at the screen again and
  removes everything.

Tick a box only if you saw exactly what it says. Otherwise leave it open and
note what happened. If you skip something, write "skipped" and why.

| Fill in | |
|---|---|
| Version (`cravv-connect version`) | |
| Windows version (`winver`) and processor (amd64 or arm64) | |
| Account: local, Microsoft, work (Entra) or domain | |
| Administrator account: yes or no | |
| Windows Hello: face, fingerprint, PIN or none | |
| Claude Code: version, and native install, npm or only the VS Code extension | |
| Date and name | |

## What you need

- A PC with Windows 10 22H2 or Windows 11, and a normal PowerShell window (not
  "Run as administrator").
- A second machine with cravv-connect that is already on a relay, such as a
  Mac, and somebody at it. It is called `mac` below.
- Claude Code on the PC, in a terminal and in VS Code.
- For the runs without Git for Windows: do those first, then install Git.

**Wrong passwords count.** Run `net accounts` and look at "Lockout threshold".
If it says 5 or less, or this is a company PC, skip the checks marked **(wrong
password)**: they could lock your Windows account.

To install a prerelease, take the installer and the programs of the same tag:

```powershell
$env:CRAVV_VERSION = 'v0.3.0-rc.1'
irm https://raw.githubusercontent.com/cookwithcravv/cravv-connect/v0.3.0-rc.1/scripts/install.ps1 | iex
```

`CRAVV_VERSION` stays set in that window until you close it, so every later
install there takes the same version. Other windows, and SSH, need it again.

To test a build that is not released, copy `cravv-connect.exe`,
`cravv-connect-background.exe` and `cravv-relay.exe` to
`%LOCALAPPDATA%\Programs\cravv-connect` and add that folder to your `PATH`
([CONTRIBUTING.md](../CONTRIBUTING.md) says how to build them). Then the
installer checks (1.1, 1.10 and the one in 2.1) stay open.

## Part 1: at the screen

### 1.1 Install

- [ ] The install line in the README runs without an error and without asking
      for admin rights.
- [ ] Neither Defender nor SmartScreen blocked anything. If one did, copy its
      text.
- [ ] `cravv-connect version` works in the same window, and in a new PowerShell
      window after closing the old ones.

### 1.2 Set up and pair

On `mac`, run `cravv-connect pair`. On the PC, run
`cravv-connect setup --join <code>`.

- [ ] Setup names the right relay and asks before it joins.
- [ ] A Windows Hello prompt appears **in front of** the other windows. If not,
      note where you found it.
- [ ] The number in the prompt is the same as the one in the terminal.
- [ ] After approving, setup asks for a name for the other machine. A second
      prompt appears, with a new matching number, and names that machine.
- [ ] Setup adds cravv-connect to Claude Code, or prints exactly what to add by
      hand if there is no `claude` command.
- [ ] No console window opened, not even for a moment.
- [ ] `cravv-connect peers` lists `mac`, and `mac` lists the PC.

Cancelling must pair nothing. Unpair on both sides and use a new code each time
(`cravv-connect join <code>`). After you cancel a prompt, press Ctrl+C if the
password is asked for:

- [ ] Cancel the first prompt: nothing is paired on either machine.
- [ ] Approve the first and cancel the second: nothing is paired on the PC.
- [ ] Pair again, for the checks below.

### 1.3 Talk to the other machine

Do all rows for each column you can. Restart Claude Code or VS Code completely
after the install, and again after installing Git for Windows. Write "yes",
"no" or "skipped".

| Check | Terminal, no Git | Terminal, with Git | VS Code, no Git | VS Code, with Git |
|---|---|---|---|---|
| `/cravv` shares the chat and starts the listener in the background | | | | |
| Starting the listener needs no permission prompt | | | | |
| A link to a chat on `mac` works in both directions | | | | |
| A message goes each way | | | | |
| A task goes each way, and its result comes back | | | | |
| A file goes each way and opens correctly | | | | |
| The chat is idle, `mac` sends a message, and the chat wakes up by itself | | | | |
| No hook error appears in the chat | | | | |

- [ ] `/hooks` in Claude Code lists the cravv-connect hooks. With the listener
      stopped, your next prompt gets a line saying that it is not running.
- [ ] Two chats on the PC link to each other (`local/<name>`).
- [ ] If Claude Code came from npm (`where.exe claude` shows `claude.cmd`):
      `cravv-connect install claude` works, and `claude mcp list` shows
      cravv-connect.
- [ ] If you use Codex: `cravv-connect install codex` works, and a Codex chat
      can share itself and wait for a message.

### 1.4 Decisions in a chat

On `mac`, ask for a link to a chat on the PC.

- [ ] In a terminal, the chat shows a form. Accepting there works.
- [ ] In VS Code, a Windows Hello prompt appears. It names the machine, the
      session and the level, and has no number.
- [ ] Cancelling it leaves the request waiting (`cravv-connect links`).
- [ ] When `mac` asks for `tasks-auto`, approving the prompt gives `tasks-ask`,
      not `tasks-auto`.
- [ ] On a `tasks-ask` link, a short task is shown in full in the prompt.
      Approving it hands it to the chat.

### 1.5 Long prompts

Send these from `mac` on a `tasks-ask` link and look at them from a chat in VS
Code. Count the characters.

- [ ] A task of 270 to 280 characters that ends in the word `LASTWORD`: the
      prompt shows all of it, up to and including `LASTWORD`. Note whether you
      had to scroll.
- [ ] The same with three attached files with long names (60 characters or more
      each): the prompt shows everything, or says that the files are not shown.
- [ ] A task of 300 characters: no Windows Hello prompt for it. The chat sends
      you to the web UI or the terminal.
- [ ] That long task is shown in full on the Approvals page of
      `cravv-connect ui`.

**If any text was cut off in a prompt, stop and report it.** You must never be
able to approve something you cannot read.

### 1.6 Windows Hello itself

- [ ] Click into another program right after starting something that asks: the
      prompt still comes to the front.
- [ ] **Face recognition:** look at the camera while the prompt appears and
      touch nothing. Note whether it approves before you clicked anything. If
      it does, report it: you had no time to read.
- [ ] Start `cravv-connect pair` in two windows at once: only one prompt is
      open at a time.
- [ ] Leave a prompt open for more than 2 minutes: it ends, and nothing is
      approved.
- [ ] Press Ctrl+C in the terminal while a prompt is open. Note whether the
      prompt closes. Approving it, if it is still there, changes nothing.
- [ ] Over Remote Desktop, if you use it: note whether a prompt appears. If
      not, the password works.
- [ ] Last, because it turns prompts off for a while: approve one prompt first,
      then cancel 3 in a row. (A prompt left open for 2 minutes counts as one
      of the 3.) The next request shows no prompt and asks for the password.
      After 15 minutes, prompts come back. (Do 1.7 in the meantime.)

### 1.7 The password

Cancel the Windows Hello prompt to get here, or use a PC without it.

- [ ] The question is "Windows password (not your PIN)", in the terminal and in
      the web UI. On a PC without Windows Hello, a line before it says where to
      add a PIN, and so do the pages of the web UI that ask for the password.
- [ ] The Windows password (not the PIN) is accepted. Note the account type.
- [ ] What you type is not shown.
- [ ] Press Ctrl+C at the password question, then type something: you can see
      it. Run the command again: it works. Try this in Windows Terminal, in the
      VS Code terminal and in the old console window.
- [ ] The same at a question that is not a password, in `cravv-connect setup`.
- [ ] In Git Bash's own window, a command that needs the password stops at once
      and names PowerShell or Windows Terminal.
- [ ] **(wrong password)** After 1 wrong password the command warns before the
      last try. After 2, it ends and names the 30 minutes, and the right one is
      refused too. It works again after 30 minutes, and not earlier after
      `cravv-connect daemon stop` and `daemon start`.

### 1.8 Web UI, notifications and files

- [ ] `cravv-connect ui` opens your browser.
- [ ] On the Status page, turn on the kill switch, then resume with Windows
      Hello: the page and the prompt show the same number.
- [ ] A link request from `mac` shows a notification with the title "Link
      request". It names the machine and has no code and no text from the other
      side.
- [ ] On the Managed page, and with `cravv-connect offers set`, making an offer
      is refused as not available on Windows yet.
- [ ] If `mac` or a Linux machine offers a managed session, a chat on the PC
      can connect to it and gets an answer.
- [ ] A file in a OneDrive folder that is only in the cloud ("Available when
      online") can be sent, or is refused with a clear message.
- [ ] In a chat whose project is on a network share or mapped drive, sending a
      file is refused. Write down the exact message, also if it does not tell
      you the reason.

### 1.9 Signing in, and the daemon

- [ ] Sign out and in again: no console window appears, not even for a moment.
      `cravv-connect daemon status` says it is running. Note how long it took.
- [ ] Restart the PC: the same.
- [ ] After signing in, `/cravv` with the same name in the same folder works,
      and messages arrive again.
- [ ] In Task Manager, Details, with the column "Session ID":
      `cravv-connect.exe` has the same number as `explorer.exe`, not 0, and
      `cravv-connect-background.exe` is not running.
- [ ] A command that needs approval still shows its prompt now.
- [ ] End `cravv-connect.exe daemon run` in Task Manager: it stays off.
      `cravv-connect daemon start` starts it, without a window.
- [ ] `cravv-connect daemon install` while it runs: afterwards there is one
      daemon, with a new process ID.
- [ ] Start the daemon from the VS Code terminal and from a Claude Code chat,
      then close that program. The daemon still runs, or a note had said that
      it may stop. Write down when the note appears.
- [ ] Task Manager, Startup apps, lists cravv-connect. Turn it off and sign in
      again: the daemon does not start. `cravv-connect daemon install` says
      that it is turned off. Turn it on again.
- [ ] Rename `cravv-connect-background.exe`: `daemon status` warns about it,
      and after `daemon stop`, `daemon start` names the missing file. Rename it
      back.
- [ ] In a PowerShell window opened with "Run as administrator",
      `cravv-connect status` works or fails. Note which, and the text.
- [ ] If your Windows user name has a space or a letter such as é: 1.2, 1.3 and
      the first two checks here work with it.

### 1.10 Update

Do this with a chat open, so that a program is in use, and in a normal
PowerShell window.

- [ ] Run the install line for the same tag again. It prints
      `Stopping the daemon...` and `Starting the daemon again...`, and
      afterwards `cravv-connect daemon status` says that it is running.
- [ ] From the second prerelease on: set `CRAVV_VERSION` to the new tag and
      update from the previous one. `cravv-connect version` shows the new
      version, and `cravv-connect status` works.
- [ ] After restarting Claude Code, the shared chat works again with `/cravv`
      and the same name.
- [ ] The commands under "Check a Windows release" in the README work in
      Windows PowerShell 5.1 as they are, with the names of this release. The
      attestation succeeds and `same` is printed three times.
- [ ] Only if your own account is an administrator (otherwise Windows asks for
      another account and installs into that one's profile): update once from a
      window opened with "Run as administrator". Note the process ID of
      `cravv-connect.exe daemon run` in Task Manager before and after. Either
      it changes, or the installer says that it could not tell or changed
      nothing. If the old daemon keeps running and the installer does not say
      so, report it.
- [ ] After that, update again in a normal window. If it says that the daemon
      did not stop, so nothing was replaced, note the text and run the line
      again.

## Part 2: over SSH

Windows Hello cannot appear here, and that is part of what you check. Use
PowerShell in the SSH session.

An SSH session of an administrator account usually has administrator rights. If
a command cannot talk to the daemon that was started at the screen, note the
text: it is the same check as "Run as administrator" in 1.9.

### 2.1 What must be refused

Do these with the real daemon set up at the screen and running, and without
`CRAVV_HOME` in the SSH session. For the install line, set `CRAVV_VERSION` as
above.

- [ ] `cravv-connect setup --reset`, answered with `y`, refuses and says to do
      it at the PC. The daemon still runs and nothing changed.
- [ ] `cravv-connect daemon install` says that it did not start the daemon, and
      the running one is left alone.
- [ ] The install line refuses to update and says that nothing was changed.
      `cravv-connect version` and `daemon status` are as before.
- [ ] Copy a `cravv-connect.exe` that prints another version (for the first
      release, one you built yourself) to a folder of its own and run its
      `daemon start`: the running daemon stays.
- [ ] After `cravv-connect daemon stop`, `cravv-connect daemon start` refuses
      and says why. It stays stopped until part 3.

### 2.2 A daemon of its own

This uses a test folder and a test relay, and leaves the real setup alone. In
one SSH window:

```powershell
cravv-relay --admin-token dev-token
```

In a second one:

```powershell
$env:CRAVV_HOME = "$env:LOCALAPPDATA\cravv-check"
cravv-connect init --relay http://127.0.0.1:8787 --relay-token dev-token
cravv-connect daemon start
cravv-connect status
```

If the daemon does not start and its log is about encrypting the identity, sign
in to SSH with your password instead of a key and try again, and note it.

- [ ] `status` shows the relay as connected.
- [ ] `icacls $env:CRAVV_HOME\store.db` lists only your user and SYSTEM. The
      same for `config.toml` and `audit.log`.
- [ ] `cravv-connect kill` works, and `cravv-connect log` shows it.
- [ ] `cravv-connect setup --reset --relay http://127.0.0.1:8787`, answered
      with `y`, refuses. The test daemon still runs, and
      `reg query HKCU\Software\Microsoft\Windows\CurrentVersion\Run` shows no
      entry for the test folder.
- [ ] `cravv-connect daemon stop` says that it stopped, and `daemon start`
      works right after it.

Clean up in the second window. Then stop the test relay with Ctrl+C in the
first one: Windows cannot delete or replace a program that is running.

```powershell
cravv-connect daemon stop
Remove-Item -Recurse -Force $env:CRAVV_HOME
Remove-Item Env:CRAVV_HOME
```

### 2.3 The automated tests on this PC

This needs Go and a clone of the repository. Turn on Developer Mode first (in
Settings, search for "Developer settings"), or the tests that make symlinks
fail or are skipped.

```powershell
$env:CGO_ENABLED = '0'
go test ./... -count=1 -timeout 20m
go test ./internal/pathguard ./internal/privfile ./internal/ipc ./internal/install ./internal/cli -count=1 -v | Select-String -Pattern '--- (FAIL|SKIP)'
```

- [ ] The first command passes. Copy the names of tests that fail.
- [ ] Copy the skipped tests that the second command lists.

## Part 3: uninstall, at the screen

Do this last. In a normal PowerShell window:

- [ ] `cravv-connect daemon start` starts the daemon that part 2 stopped, and
      `cravv-connect peers` still lists `mac`.
- [ ] Follow the uninstall steps in the README. `mac` then shows the PC as
      unpaired or no longer lists it.
- [ ] Claude Code starts without an error about cravv-connect.
- [ ] The program folder is gone, and so is its entry in `PATH`.
- [ ] Nothing of cravv-connect starts at the next sign-in, and Task Manager no
      longer lists it under Startup apps.

## Afterwards

Send back this file with the boxes, the table and your notes. Leave out
passwords, join codes, relay tokens and anything private from a screenshot.
