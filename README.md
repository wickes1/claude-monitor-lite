<div align="center">

# Claude Monitor Lite

**Your Claude and GitHub Copilot usage limits, live in the macOS menu bar.**

[![Release](https://img.shields.io/github/v/release/wickes1/claude-monitor-lite)](https://github.com/wickes1/claude-monitor-lite/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/wickes1/claude-monitor-lite/total)](https://github.com/wickes1/claude-monitor-lite/releases)
[![License](https://img.shields.io/github/license/wickes1/claude-monitor-lite)](LICENSE)
![Platform](https://img.shields.io/badge/platform-macOS-lightgrey?logo=apple)

<img src="demo-menubar.png" width="640" alt="The menu: two Claude accounts, each limit with its usage at API prices, and a GitHub Copilot account with its AI credits; the menu bar shows the 5-hour session at 62%">

</div>

- **One number in the menu bar**: a traffic light, the percentage used, and the time until it resets.
- **Every limit your plan has** in the menu, for **every account** you use. The rows come from Claude's own list, so a new limit needs no update.
- **What it would have cost**: next to your 5-hour and weekly Claude limits, the same usage at API prices. A comparison, not a charge.
- **GitHub Copilot too**: AI credits used this month, next to your Claude accounts.
- **Nothing to set up.** It reuses Claude Code's login, read-only: no API key, no token stored.
- **Live while you work**: opt in, and the numbers follow Claude Code within seconds.

## Install

Needs macOS 13 or later, and [Claude Code](https://code.claude.com/docs) logged in with a Claude subscription. For [Copilot](#github-copilot) alone, the GitHub CLI is enough.

```bash
brew install --cask wickes1/tap/claude-monitor-lite
claude-monitor-lite            # start it
claude-monitor-lite install    # and start it at every login
```

<details>
<summary>Without Homebrew, or through your coding agent</summary>

```bash
go install github.com/wickes1/claude-monitor-lite@latest
```

Builds are on the [releases page](https://github.com/wickes1/claude-monitor-lite/releases/latest), for Apple silicon and Intel.

To have Claude Code or another agent do it, paste:

```text
Install claude-monitor-lite on this Mac: run `brew install --cask wickes1/tap/claude-monitor-lite`,
then `claude-monitor-lite` and show me its output (stop if it reports no Claude Code login),
then `claude-monitor-lite install`. Ask me before `claude-monitor-lite statusline install`.
Docs: https://github.com/wickes1/claude-monitor-lite
```

</details>

## Use

| Menu bar | Meaning |
|---|---|
| 🟢 `12% (4h30m)` | Under 50% used; the time is what is left until the limit resets |
| 🟡 `62% (2h10m)` | 50% to 79% |
| 🔴 `91% (0h40m)` | 80% or more |
| ⚪ `Loading...` `Login` `Error` | No number to show: see [Troubleshooting](#troubleshooting) |

Click a row in the menu to pin it to the menu bar; the checkmark is on the row it shows. Until you pin one, it shows the limit Claude itself marks as the one to watch, in the first account.

Run `claude-monitor-lite` again to print the last numbers in the terminal.

## Several accounts

Claude Code keeps a second account in its own directory, selected with `CLAUDE_CONFIG_DIR`. Add that directory once and it becomes a group in the menu, named after the account:

```bash
claude-monitor-lite add ~/.claude-work      # undo with: remove ~/.claude-work
```

Log in there first (`CLAUDE_CONFIG_DIR=~/.claude-work claude`, then `/login`). An account that fails to load says so in its own group and leaves the menu bar alone. If your only login is in such a directory, add it and then `claude-monitor-lite remove default`.

## GitHub Copilot

A Copilot account becomes a group like any other. It uses the login of the [GitHub CLI](https://cli.github.com), so log in there first (`gh auth login`):

```bash
claude-monitor-lite add copilot             # the account gh is using now
claude-monitor-lite add copilot:octocat     # another account gh is logged in to
```

`remove` takes the same names; with several Copilot accounts, name the one you mean. Logging in to the Copilot CLI or an editor is not enough: they keep their login where other apps cannot read it. To watch Copilot alone, add it and then `claude-monitor-lite remove default`.

## Usage at API prices

`Weekly (All): 8% (≈$41.20 at API prices, …)` means the usage behind that 8% would have cost about $41.20 through the Claude API. Each amount covers the same account, window and model as the percentage beside it. It is only in the menu and the terminal, not in the menu bar.

It is worked out on your computer from the token counts in Claude Code's own transcripts, at Anthropic's [list prices](https://platform.claude.com/docs/en/about-claude/pricing), and updated with every poll. Things to know:

- Only Claude Code on this computer leaves transcripts. Usage from claude.ai, the desktop chat or another machine raises the percentage and not the amount.
- Transcripts do not say whose they are. After logging in to another account in the same directory, the amounts cover both until the window resets.
- The prices are built in. `≈$41.20+` means a model newer than your version was used too: upgrade to have it counted.

## Live updates

The numbers refresh every 3 minutes, about the most Claude's usage endpoint allows other tools. The 5-hour and weekly ones can follow Claude Code within seconds instead, read from its [status line](https://code.claude.com/docs/en/statusline):

```bash
claude-monitor-lite statusline install      # undo with: statusline uninstall
```

Your own status line command keeps running unchanged, and `settings.json` is first backed up next to itself, as `settings.json.claude-monitor-lite.bak`. For an added account, run it with that directory: `CLAUDE_CONFIG_DIR=~/.claude-work claude-monitor-lite statusline install`.

## Your login stays yours

- **Reads** Claude Code's login from where Claude Code keeps it (the Keychain), and holds it in memory only. For a Copilot account it asks `gh auth token` instead.
- **Sends** it to the usage endpoint Claude Code itself uses, as `claude-monitor-lite/<version>`, and nowhere else. A Copilot login goes only to the GitHub endpoint Copilot's own clients use.
- **Transcripts** are read for their token counts only, and nothing from them leaves the computer.
- **Never** stores a token, refreshes one, or writes to the credential store. Renewing it from outside could sign Claude Code out, so an account you have not used for some hours shows `Waiting for Claude Code` with its last reading until Claude Code runs there again.
- **macOS permissions: none.** No Accessibility, Screen Recording or Full Disk Access.

## Troubleshooting

| You see | Do |
|---|---|
| ⚪ `Login` | Log in to Claude Code with a Claude subscription; an API key or Console login has no plan limits |
| `No GitHub login` on a Copilot group | Run `gh auth login` for that account |
| `Waiting for Claude Code` on a group | Nothing: it resumes after Claude Code runs in that account |
| ⚪ `Error`, or the monitor does not start | Read `~/.claude-monitor-lite.log`; a settings file that is not valid JSON is named there |
| The menu does not respond | `claude-monitor-lite stop`, then `claude-monitor-lite` |

## Reference

<details>
<summary>Commands</summary>

| Command | Does |
|---|---|
| `claude-monitor-lite` (or `start`) | Starts the monitor; prints usage when it is already running |
| `claude-monitor-lite stop` | Stops it |
| `claude-monitor-lite add <dir>` | Also watches the Claude Code account in `<dir>` |
| `claude-monitor-lite add copilot[:<login>]` | Also watches a GitHub Copilot account |
| `claude-monitor-lite remove <dir>` | Stops watching it; `default` names `~/.claude`, and `copilot[:<login>]` a Copilot account |
| `claude-monitor-lite install` / `uninstall` | Starts the monitor at every login, or undoes that and stops it |
| `claude-monitor-lite statusline install` / `uninstall` | Live updates from Claude Code's status line, or your status line restored |
| `claude-monitor-lite version` / `help` | Prints the version, or the commands |

</details>

<details>
<summary>Plans and the rows they show</summary>

The menu shows whatever the usage endpoint reports for the account; there is no built-in list.

| Plan | Rows to expect |
|---|---|
| Pro, Max, Team | 5-hour session and weekly (all models), plus a per-model weekly row where the plan has one |
| Ultra | Weekly rows; a 5-hour row only until Anthropic has verified the account |
| Enterprise | Like Team for seats with usage limits. A usage-based seat has none, and the menu says so |
| Usage credits turned on | A **Usage Credits** row: percent of the monthly limit (`--` without one) and the amount spent |
| Copilot Business and other paid plans | **AI Credits** used this month; **Premium Requests** on an account still billed that way |
| Copilot Free | Chat and completions |

Unlimited Copilot meters are left out. Checked against Claude Max and Team and Copilot Business and Free accounts; the rest follows Anthropic's plan descriptions and VS Code's reading of the same Copilot data. Neither usage endpoint is a documented API. Not covered, having no plan limits to read: API key and Console logins, Amazon Bedrock, Google Vertex AI, Claude's Free plan. Copilot on GitHub Enterprise hosts other than github.com is not covered either.

</details>

<details>
<summary>Files, upgrade and uninstall</summary>

| Path | Holds |
|---|---|
| `~/.claude-monitor-lite.json` | Settings: `profiles` (account directories and `copilot:<login>` entries, in menu order; an empty string is the default) and the menu bar selection |
| `~/.claude-monitor-lite.log` | Log |
| `~/.claude-monitor-lite.*` | Usage cache and live update feed, one set per account |
| `~/Library/LaunchAgents/io.github.wickes1.claude-monitor-lite.plist` | Start at login |

```bash
# upgrade; install restarts the monitor on the new version and keeps it starting at login
brew upgrade --cask claude-monitor-lite && claude-monitor-lite install

# uninstall; the first two lines undo live updates, the second once per added account
claude-monitor-lite statusline uninstall
CLAUDE_CONFIG_DIR=~/.claude-work claude-monitor-lite statusline uninstall
claude-monitor-lite uninstall                        # also stops the monitor
brew uninstall --zap --cask claude-monitor-lite      # zap: settings, log and caches too
```

</details>

What changed in each version: [releases](https://github.com/wickes1/claude-monitor-lite/releases).
