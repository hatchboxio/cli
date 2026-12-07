# Hatchbox CLI

Deploy and manage your [Hatchbox](https://hatchbox.io) apps from the terminal: open a Rails
console, run a migration, follow logs and deploy without looking up a server's IP.

```sh
brew install --cask hatchboxio/tap/hatchbox
```

Or download a binary for macOS, Linux or Windows from the
[releases](https://github.com/hatchboxio/cli/releases). The binaries aren't signed, so on macOS
run `xattr -d com.apple.quarantine hatchbox` once after downloading one directly.

## Sign in

```sh
hatchbox login
```

This opens Hatchbox in your browser to approve the CLI. If your browser is on another
computer (say you're connected over SSH), paste the address from the "Return to your app"
page into the terminal.

Where you can't paste into the terminal (a command run by an agent, say), `hatchbox login`
prints the sign-in page and exits. Approve it, then finish within 10 minutes with the address
from the "Return to your app" page, in single quotes:

```sh
hatchbox login 'http://127.0.0.1:53124/callback?code=...'
```

For CI, set `HATCHBOX_API_TOKEN` to a personal API token instead.

## Which app

Inside an app's git repository, the CLI finds the app that deploys from it. When the
repository deploys to more than one environment, pick one with `-e`:

```sh
hatchbox info -e staging
hatchbox info -e production
```

Or name the app with `-a`. `HATCHBOX_APP` and `HATCHBOX_ENV` set defaults.

## Commands

| Command | |
|---|---|
| `hatchbox console` | A Rails console on one of the app's servers (`--sandbox` passes through) |
| `hatchbox rails db:migrate:status` | `bin/rails` with the app's environment; `hatchbox rails dbconsole` for the database |
| `hatchbox run -- bin/rake reports:nightly` | Any command, once, with the app's environment |
| `hatchbox shell` / `hatchbox ssh` | A shell where the app lives, or a plain SSH session as `deploy` |
| `hatchbox logs [-f] [process…]` | Process logs from every server the app runs on |
| `hatchbox deploy [--sha sha]` | Deploy and follow the deploy's log |
| `hatchbox restart [process]` | Restart the app or one process |
| `hatchbox promote staging production` | Deploy what staging runs to production |
| `hatchbox releases` / `hatchbox rollback [sha]` | List releases, or deploy an earlier one again |
| `hatchbox status` / `info` / `open` | Latest deploy and processes, app details, the dashboard page |
| `hatchbox login` / `logout` / `whoami` | Sign in and out |
| `hatchbox completion bash\|zsh\|fish` | Tab completion |

The SSH commands use your own `ssh`, keys and agent, through the cluster's jump server when
it has one. Your SSH key needs to be on the app's account in Hatchbox, which puts it on every
server. They pick a server with the worker or cron role when there is one; `--server` picks
another (`hatchbox status` lists them). When the command you run has its own flags, put it
after `--`, like `hatchbox run -- ls -la`.

## Development

```sh
mise install
go test ./...
go build -o hatchbox .
HATCHBOX_URL=http://localhost:3000 ./hatchbox login
```
