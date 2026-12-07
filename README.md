# Hatchbox CLI

Deploy and manage your [Hatchbox](https://hatchbox.io) apps from the terminal.

> Early development. Not released yet.

## Sign in

```sh
hatchbox login
```

This opens Hatchbox in your browser to approve the CLI. If your browser is on another
computer (say you're connected over SSH), paste the address from the "Return to your app"
page into the terminal.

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
| `hatchbox login` / `logout` / `whoami` | Sign in and out |
| `hatchbox info` | The app's environment, repository and last deploy |

## Development

```sh
mise install
go test ./...
go build -o hatchbox .
HATCHBOX_URL=http://localhost:3000 ./hatchbox login
```
