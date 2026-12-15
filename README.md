# claude-office

![claude-office: watch your Claude Code sessions in a pixel-art office](docs/hero.png)

English | [日本語](README.ja.md)

A local tool that lays out your running Claude Code sessions in a pixel-art office.
It is for people who give each of many Claude Code sessions its own role, to keep the work clearly divided and moving efficiently. When you come back to your desk, you can see at a glance which sessions are working and which are waiting on you.

![Demo: a hand goes up when a session waits for you, the card with its trust level and your ball, answering the boss's questions in the decision box, a session moving up a level, and one-click update to a new version](docs/demo.gif)

The UI is currently in Japanese.

## Why

An idea comes up, so you start another `claude`. Before you know it there are ten tabs.
Which session is about what, which one is waiting for your reply, which one is getting heavy? **Context and task progress end up scattered across as many sessions as you have open.** Remembering all that and cycling through tabs was itself slowing me down.

claude-office puts that scattered state into one office.

- **See what each session is doing**: working, your turn, or idle, shown by how the character moves. Decide where to start without opening every tab.
- **See context usage**: each session has a usage gauge, so you can `/compact` or start a fresh conversation before it gets heavy.
- **Decide with one click**: a boss session leaves the questions it needs you to decide in the decision box. Click Mochi and pick an answer. Nothing to set up.
- **Spend fewer tokens as a side effect**: you stop working in bloated contexts, notice and close idle sessions, and stop re-explaining the same thing in another session. The tool itself never calls Claude, so it uses zero tokens.

![Claude Code sessions running in terminal tabs, laid out in the claude-office office (sample data)](docs/why.en.png)

- **Read-only**: you keep giving instructions in the terminal. This screen sends nothing to Claude.
- **No tokens**: it never calls Claude. It only reads local files.
- **Local only**: it listens on `127.0.0.1` and sends nothing out.
- **No dependencies**: Go standard library only, a single binary.

## Features

| | |
|---|---|
| Three states | Working (typing at the desk) / Your turn (a reply arrived, or it is waiting for a permission prompt; raises a hand and bounces) / Idle (30 minutes since the last reply; dozing off). A closed session leaves the office right away |
| Islands | The island name (the part of the session name before `@`) decides which island (business or project) it sits at. Create, edit, and delete islands from the screen |
| Boss | A session named `boss` (or `boss@…`) stands at the boss desk by the wall instead of sitting at an island: a session that looks over the others and tells them what to do next. When the boss sends a session an instruction, that session's name tag shows a megaphone and its card shows the instruction |
| Drag to move | Drag a character onto an island to get the `/rename` command for it, ready to copy. It waits there as "移り待ち" (moving) until you run the command in that tab |
| Whiteboard | Sessions on "your turn", longest-waiting first. Orange after 10 minutes |
| Card | Click a character to see its working directory, the start of its last reply, and a button to copy its session name |
| Decision box | Mochi, a rice-cake character standing below the wall, holds the questions the boss leaves for you (the more are waiting, the bigger and more restless it gets). Click Mochi, then click an option or press its number. Urgent ones come first, and the count goes down as you answer. Nothing to set up. The boss passes your answers on |
| Balls | Who holds the next step of each task. A pixel ball at the right end of a name tag: red = you, navy = the session, dotted = waiting on someone outside; a brick wall next to it when it is stuck. The card shows three lines (task, how far, why it is stopped) with [済んだ] done, [あとで] later, [詰まった] stuck, and [コピー] copy. The whiteboard lists "your balls" under "your turn", including manual tasks that belong to no session. The boss places the balls and passes your marks on |
| Ball page | [ボール N] at the bottom right opens a page with every ball in three columns: you, the session, outside. Each card shows how far it is toward the goal (80%, the steps, and the step name), why it is stopped, and the next step. A band at the top shows the whole: steps done over all steps. It opens over the office as `#balls`, and Back or Esc returns to the same place |
| Trust levels | Each session climbs four levels as the boss's reviews pass: Apprentice → Crafter → Artisan → Master. The desk grows (a small desk with a laptop → your own desk with a plant → an L-shaped desk with two screens and a lamp → a booth with a window and bookshelf) and so does the character (a beginner's badge → headphones → a cardigan and glasses → a jacket with a gold pin). From Crafter up, the name tag shows the level. When a session goes up, a speech bubble says so once. No ranking. On the boss's card, [戻す] undoes a call the boss made for you |
| Context | A usage gauge under each name tag (yellow at 60%, red at 80% with a "time to /compact" hint) |
| Usage | On the top wall, usage of the 5-hour and weekly limits and time until reset |
| Today | A "今日の日報" (daily report) board on the wall: total time sessions spent working today, number of prompts, and time per island. Island signs show "今日 2時間10分", and the card shows that session's time with a timeline of when it worked. Click the board for the full day by island and the busiest sessions |
| Other | Zoom, plus "全体" (fit all islands on one screen); the room goes dark in dark mode; the browser tab shows how many are waiting |

## Install

**macOS / Linux**

```sh
git clone https://github.com/jose-sugisawa/claude-office.git
cd claude-office
./install.sh
```

**Windows (PowerShell)**

```powershell
git clone https://github.com/jose-sugisawa/claude-office.git
cd claude-office
.\install.ps1      # if blocked: powershell -ExecutionPolicy Bypass -File .\install.ps1
```

What `install` does, in order (it asks only twice; pass `-y` / `-Yes` to answer yes to everything):

1. Places the binary (`~/.local/bin/claude-office`; on Windows `%LOCALAPPDATA%\claude-office`). Builds from this folder if Go is installed, otherwise downloads it from [Releases](https://github.com/jose-sugisawa/claude-office/releases)
2. Sets it to start at login and starts it now (launchd on macOS, systemd --user on Linux, the Startup folder on Windows)
3. Registers it as the Claude Code status line (**asks first**. Adds one `statusLine` entry to `~/.claude/settings.json` and keeps the original as `settings.json.bak`. If you already have a different status line, it asks again before replacing it. The replaced one is kept and restored on uninstall. If it cannot ask, e.g. when piped, it answers "no" unless `-y` is given)
4. Offers to add the binary's folder to PATH if it is missing, then opens http://127.0.0.1:7777 in your browser

To remove: `./install.sh uninstall` (on Windows `.\install.ps1 -Uninstall`). Your island list and other data stay in `~/.claude/office/`; delete it if you no longer need it.

**Updating**: when a new release is out, the office shows "a new version is available" with [更新する] (update) and [変わったこと] (what changed) to what changed. [更新する] downloads it, checks it against the release's `checksums.txt`, swaps it in (the old one is kept as `claude-office.bak`), and restarts the office. From a terminal, `claude-office update` does the same. Nothing is updated unless you ask.

- To know a new version is out, the office asks GitHub for the latest release once at start and then once a day (only the version number is sent, in the User-Agent). Set `CLAUDE_OFFICE_NO_UPDATE_CHECK=1` to turn this off. Builds that are not a release (cloned and built with `go build`) never check.
- [更新する] appears only when the office runs from autostart (`install`). Otherwise the screen shows `claude-office update` to run yourself, then restart the office.
- `checksums.txt` protects against a broken or tampered download, not against a compromised release: it comes from the same place as the files.
- Releases up to v0.4.0 do not have this. Run `./install.sh` once more to get it.
- Built from a clone with Go: only a checkout of a release tag (for example `git checkout v0.5.0`) counts as a release; `install.sh` then builds it with that version. On `main` or any other commit, nothing is checked; update with `git pull && ./install.sh`.

**Other ways to install**

- With Go 1.23 or later: `go install github.com/jose-sugisawa/claude-office@latest`, then `claude-office install` and `claude-office statusline install`
- Without autostart, the office is available only while `claude-office` is running
- To check the look without Claude Code: `claude-office serve -demo`
- To change the port: `CLAUDE_OFFICE_ADDR=127.0.0.1:8787 ./install.sh`

## Usage

**Start sessions with a name**

```sh
claude -n app@review       # sits at the "app" island with the name tag "review"
claude -n blog@draft
```

- The part before `@` is the island name, the part after is the role name. Joining with `-`, as in `app-review`, also seats it at that island. Case-insensitive.
- Forgot to name it? Type `/rename app@review` in that session and it moves to the island. You can also drag the character onto an island: the screen shows the `/rename` command to copy (with the role name filled in), and tells you once it has moved. Dropping it on "＋ 島を作る" creates a new island first.
- Names that match no island sit at "その他" (Other).
- When you run sessions in [Warp](https://www.warp.dev/), **sessions in the same tab (split panes) sit at the same island**. If their names match islands you created, the whole tab sits at the island most of them match; otherwise each tab gets its own island (named after the tab's custom title, or else the most common island name, in the tab's color). A tab with no named session stays in "その他". A session sharing its tab with other sessions can't be dragged (move the pane to another tab in Warp instead); a session alone in its tab can still be moved by dragging and `/rename`. Sessions inside tmux, screen, or zellij are seated by name. In today's report, all of such a session's time today counts toward the island it sits at now. The office only reads the tab list Warp keeps on disk, using the OS's `sqlite3` command; without Warp or `sqlite3`, or on Windows, islands come from names only. It only looks when a session is running inside Warp. If macOS asks whether to allow access to another app's data, allow it to seat by Warp tab (if you don't, islands come from names). macOS doesn't carry this permission over when claude-office is reinstalled or updated, so while the tabs can't be read the office shows "Warp のタブを読めません" in the bottom-left corner (closing it with × hides it for the rest of the day). Its 手順を見る link shows the fix:
  1. If macOS shows the access prompt, click Allow (that's all it takes).
  2. Only if no prompt appears: open System Settings → Privacy & Security → Full Disk Access. It is a broad permission, so use it only when step 1 doesn't work.
  3. If claude-office is already in the list, select it and remove it with − (the old permission doesn't apply to the new program). Click +, enter your password or Touch ID, press ⌘⇧G, paste claude-office's location (shown on the screen), click Open and turn it on.
  4. Restart claude-office (with autostart: `launchctl kickstart -k gui/$(id -u)/dev.claude-office`; in a terminal: stop it with Ctrl-C and start it again). It takes effect only after a restart.

  When you start `claude-office` from a terminal, macOS asks on behalf of the terminal app (Terminal, iTerm, …). In steps 2–3 add that app instead of claude-office, and reopen the app too.
- A session named `boss` (anything may follow `@`, as in `boss@patrol`) stands at the boss desk instead of an island. See "Boss" below. `boss` cannot be used as an island name (an existing `boss` island is ignored).
- Spaces, `!`, `*`, `#` and the like in names mean something else to the shell. `-` `_` `@` `.` and Japanese are fine.

**Boss**: you can set one session as the boss, a session that looks over the others and asks them to carry on. Start it with `claude -n boss`, or type `/rename boss` in a running session (dragging a character onto the boss desk by the wall shows that command too), and it stands next to the whiteboard. Waiting between rounds is the boss's job, so an idle boss is never listed under "あなたの番" (your turn) and never falls asleep; only a permission prompt is shown. When the boss sends another session an instruction with Claude Code's cross-session messages, that session's name tag shows a megaphone until it finishes replying, and its card shows "ボスから" (from the boss) with the first line of the instruction. A paper plane flies from the boss desk at the moment it is sent. The boss's card lists the sessions it asked today. The boss session sends the instructions itself; this screen never sends anything.

**Decision box**: the boss leaves "things for you to decide" here and you answer on this screen (`~/.claude/office/decisions.json`). Click Mochi below the wall (its name tag shows how many are waiting) to open the tray at the first urgent question. Click an option or press its number (Enter for the recommended one) to answer and move to the next. Once the urgent ones are done you can stop there. You can also add a memo (M), answer later (L), ask to talk it over (A), or undo the last one (Z). This screen sends nothing to any session: the boss reads your answers on its next round and passes them on. The boss uses these endpoints with curl (a POST without an Origin header, such as from curl, is accepted; a POST from another site's page is refused).

| Endpoint | What it does |
|---|---|
| `GET /api/decisions` | Questions, answers, and instructions |
| `POST /api/decisions/questions` | Add or replace questions (`[{"id","island","title","context","options":[{"v","label","rec","note"}],"links","due","session","auto","tier","secs","impact"}]`. `tier` is `urgent`, `important`, or `droppable`; without it a question due today or earlier is urgent and the rest are important. `secs` is the estimated time to answer, `impact` says what answering unblocks, and an option's `note` says what choosing it leads to) |
| `POST /api/decisions/answer` | Answer (`{"id","choice","note","by"}`; `choice` is an option's `v`, `later`, `ask`, or `drop` (withdraw); set `by` when copying an answer given somewhere else, such as claude.ai) |
| `POST /api/decisions/relayed` | Mark as passed on (`{"answers":[id],"notes":[id]}`; a question whose chosen answer was passed on is closed) |

**Balls**: a ball is one task, and its holder is who has to make the next move (`~/.claude/office/balls.json`). The boss places the whole list; a ball with a `session` shows on that session's name tag and card, and one without a session (a manual task) shows only on the whiteboard. On the card or on a whiteboard row, press [済んだ] done (D), [あとで] later (L), [詰まった] stuck (S, with a short note), or [コピー] copy (C). Done can be undone for 5 seconds on the whiteboard, and from the card until the boss reads it (for a manual task, while its card stays open). `crew` and `outside` balls show on the name tag and card only while that session is running. Balls do not count toward the orange strip or the "(N)" in the tab title. [ボール N] at the bottom right (shown only when there are balls) opens the ball page (`#balls`): you, the session, and outside in three columns, stuck → idle → urgent → oldest. The percent comes from the steps (`step` / `steps`); the whole and each column add up the steps, so a ball with more steps weighs more, and a ball without steps is not counted. Balls marked done are left out, and the heading shows how many were done this week. As with the decision box, this screen sends nothing to any session.

| Endpoint | What it does |
|---|---|
| `GET /api/balls` | Balls, marks, and stats for the last 7 days (done in the office, on the ball page, and reported in chat; stuck; ball page opens; the median time from placed to done; done this week) |
| `POST /api/balls` | Replace the whole list (`[{"id","title","holder","progress","why","next","step","steps","stepLabel","session","island","copy","links","urgent","created"}]`. `holder` is `you`, `crew`, or `outside`; `crew` and `outside` need a `session`. `title`, `progress`, `why`, and `next` are one line each, up to 80 characters. `steps` (1–20) is the number of steps to the goal and `step` (0–`steps`) how many are done; `step` and `stepLabel` (the current step, up to 20 characters) need `steps`. Without `created`, a ball keeps the date it was first placed. Marks the boss has read are cleared; unread marks are kept, even for balls left out of the list) |
| `POST /api/balls/mark` | Set or clear a mark (`{"id","mark","note","by"}`; `mark` is `done`, `later`, `stuck`, or empty to clear. When the boss copies a "done" it heard in chat, it sets `by` to `chat`; the ball page sends `page`. `{"mark":"open"}` without an `id` records that the ball page was opened, once a day with a count) |
| `POST /api/balls/relayed` | Mark as read by the boss (`{"marks":[{"id","at"}]}`, with the `at` of each mark as `GET` returned it; a mark changed on the screen after that is not marked read. A read mark can no longer be changed from the screen, and is cleared when the list is replaced) |

**Trust levels**: the boss records each review with `POST /api/reviews` (curl), and the office keeps them in `~/.claude/office/reviews.json` and reads them to show each session's level. Do not edit the file by hand: the office also writes to it when you press [戻す] (a "revert"), and a hand edit made at the same moment would be lost. With no reviews at all, no levels are shown and the desks look as before.

| Level | Goes up when | The boss may decide for you |
|---|---|---|
| Apprentice (見習い) | Where everyone starts | Nothing (finishing touches also come to you through the boss) |
| Crafter (職人) | 10+ reviews, 70%+ passed first time, 0 reverted | Finishing touches on something whose direction is already set, that can be undone, and that you would OK with 80%+ likelihood |
| Artisan (親方) | 30+ reviews, 80%+, 0 reverted | The same, with 70%+ likelihood |
| Master (名人) | 60+ reviews, 90%+, 0 reverted | The same, with 60%+ likelihood |

- The count is every review the session has had. The percent and "reverted" look at the last 20 reviews (all of them if fewer).
- "Passed first time" means the boss OK'd it without changes (`result: ok`). "Reverted" means you pressed [戻す] on something the boss decided for you. Each revert drops the session one level (never below Apprentice), and while that review is among the last 20 it does not go up again. Days without work never drop a level.
- Levels are not stored. The office reads the records oldest first: after each review it checks the next level's conditions and goes up at most one level; each revert goes down one. The same records always give the same levels.
- The right-hand column describes the boss's rule; the office does not decide anything. At every level, anything new (screens, designs, architecture, specs), money, publishing, sending outside, deploying, and deleting stay with you.
- `role` is the session name as the office shows it on the card (such as `app@review`), compared without case. `boss` and `boss@…` have no level.
- When a session goes up, its seat shows "app が親方になりました" once for 4 seconds (with a short sparkle, skipped with reduced motion). If it went up while the office was closed, it shows the next time you open it. Going down shows nothing.

| Endpoint | |
|---|---|
| `GET /api/reviews` | Levels by session (`roles`: `level` 0–3, `reviews`, and in the last 20: `window`, `ok`, `reverted`, `clear_in` = reviews until a reverted one leaves), the level conditions (`steps`), and what the boss decided for you, newest first (`decided`, with `reverted`, `revert_id`, `relayed`) |
| `POST /api/reviews` | Add or replace reviews (`[{"id","at","role","kind":"review","result","title","decided_by_boss","likelihood","basis","undo"}]`. `at` is RFC 3339, `result` is `ok` or `fix`. `decided_by_boss` needs a `title`, `result: ok`, and a `likelihood` (1–100); `likelihood`, `basis`, and `undo` are kept only then. A review you have reverted can no longer be replaced) |
| `POST /api/reviews/revert` | Undo a call the boss made (`{"ref"}`; from this screen's [戻す], once per review) |
| `POST /api/reviews/relayed` | Mark reverts as passed on to the session (`{"ids":[revert_id]}`) |
| `GET /api/version` | The running version (`current`), and when a newer release is out: `latest` (`version`, `url`), `can_update`, or the `command` to run yourself |
| `POST /api/update` | Update to `latest` and restart (from this screen's [更新する]; only when `can_update`) |

**Create islands**: use "＋ 島を作る" (create island) at the end of the island row, type the island name (lowercase letters, digits, `-`) into the blank in the start command, then choose the sign name and a color. Matching the color to your terminal tab color makes sessions easier to find. Right after creating it, type a role name into the notice that appears to copy the full start command, such as `claude -n app@review` (as many as you like, one after another). Click an island's sign to rename it, change its color, or delete it.

**Getting back to a session**: click the character, copy its session name, and open the terminal tab with that name (a browser cannot jump straight to a specific terminal tab).

## Supported environments

| | Server & UI | Autostart | Tested |
|---|---|---|---|
| macOS | ○ | launchd | Used daily on real hardware |
| Linux | ○ | systemd --user | CI (GitHub Actions): tests and startup, plus install and uninstall with install.sh |
| Windows | ○ | Startup folder | CI (GitHub Actions, on every PR): tests and startup. **install.ps1 and autostart are untested on real hardware** |

Tested with Claude Code 2.1.29x.

## How it works and caveats

- Running sessions are read from `~/.claude/sessions/<pid>.json` (state, name, working directory), and the last reply from the tail of the conversation log (`~/.claude/projects/*/<session id>.jsonl`). **Neither is a published Claude Code spec.** A Claude Code update may break reading them.
- Context and usage come straight from `context_window.used_percentage` and `rate_limits`, which Claude Code passes to the status line. The numbers appear once that session's screen has redrawn at least once after registration.
- Today's time is counted from the timestamps in the conversation logs: from a prompt until Claude finishes replying (the log's `turn_duration` marker). A stretch of more than 30 minutes with nothing happening is not counted; while a tool is running (a subagent, a long build) it waits up to 3 hours, so a permission prompt left unanswered for a long time is counted until it is answered. `/compact` summaries are not counted as prompts, and lines copied into a new file by `--fork-session` are counted once. Time from sessions running at once is added up, so the total can exceed the clock time. A day starts at local midnight. When a session is renamed with `/rename`, time from then on goes to the new island; time before the first name goes to that first name.
- Instructions from the boss are recognized by the sender name in the `<cross-session-message from-name="…">` that Claude Code writes into the conversation log. It does not depend on how the boss is built (which skill or prompt it patrols with).
- If `CLAUDE_CONFIG_DIR` is set, it is read instead of `~/.claude`.
- Editing islands is accepted only from this screen (`127.0.0.1`, `localhost`, or `[::1]` on the same port). Writes sent to your local port from other sites are refused.
- Reads are answered only when the page is opened as `127.0.0.1`, `localhost`, or `[::1]` (this stops another site from pointing its own hostname at 127.0.0.1 to read conversation excerpts).
- `-addr` accepts local addresses only. Listening on `0.0.0.0` or a LAN IP requires `-allow-remote`. There is no password, so anyone on the same network can see conversation excerpts. Autostart (`install`) is local only.
- The screen shows the start of each session's last reply, and the task and next step of each ball. Be careful when showing your screen to others.
- This is not an official Anthropic tool.

## Development

```sh
go test ./...
go run . serve -dev web   # reads web/index.html from disk on every request (edit and reload)
go run . serve -demo      # with sample data
```

```
main.go              subcommands and flags only; hands off to internal/
web/                 the page (index.html), embedded into the binary
internal/
  claudehome/        where ~/.claude lives, and the files claude-office keeps under office/
  atomicfile/        writes files so an interrupted write never leaves a broken one
  session/           reads running sessions and the last reply from ~/.claude
  island/            reads, checks, and writes islands.json
  warp/              reads which Warp tab each session is in (via sqlite3)
  boss/              recognizes the boss by name and reads instructions it sent
  decision/          reads, checks, and writes the decision box (decisions.json)
  ball/              reads, checks, and writes balls (balls.json), and counts them
  review/            reads, checks, and writes the boss's reviews (reviews.json), and works out each session's level
  update/            checks for a new release, and downloads, checks, and swaps it in
  worklog/           today's report (time worked, counted from log timestamps)
  statusline/        the status line, and registering it in settings.json
  autostart/         launchd / systemd / Windows startup
  server/            the HTTP API, the Host/Origin checks, and -demo data
```

## Issues and requests

This is a tool I built for my own use, so pull requests are not accepted. Please report bugs or "it doesn't work like this" in Issues (fixes may take a while). If you want to modify it, feel free to fork.

## License

MIT
