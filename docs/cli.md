# CLI reference

## Install

Your server hands out its own CLI, from the same release, so they always
match. The command with your server's address is on your Account page.

```sh
curl -fsSL https://docktrine.example.com/cli.sh | sh
```

It picks the right build, checks it against the server's checksums, and
installs to `/usr/local/bin` (or `~/.local/bin` without `sudo`). Then it offers
to [log in](#logging-in). Run it again any time to reinstall.

When the directory isn't on your `PATH`, it's added to your shell's startup
file, between `# >>> docktrine >>>` markers, and the installer says which file
it changed: `~/.bashrc` (on macOS `~/.bash_profile`, or the login file you
have), `~/.zshrc`, `~/.config/fish/config.fish`, or `~/.profile` for plain
`sh`, which is read when you log in. Open a new terminal after that, or run the
line it prints.

| Variable | What it does |
| --- | --- |
| `DOCKTRINE_INSTALL_DIR` | Install to this directory instead. |
| `DOCKTRINE_NO_MODIFY_PATH=1` | Don't change your `PATH`; print what to add. |
| `DOCKTRINE_NO_LOGIN=1` | Don't offer to log in. Without a terminal, it never asks. |

Put them on the `sh` side: `curl -fsSL https://docktrine.example.com/cli.sh |
DOCKTRINE_INSTALL_DIR=~/bin sh`.

The binaries are also at `/cli/docktrine-<os>-<arch>` (with `.exe` for
Windows), with sums at `/cli/checksums.txt`.

### Windows

In PowerShell:

```powershell
irm https://docktrine.example.com/cli.ps1 | iex
```

Or in Git Bash:

```sh
curl -fsSL https://docktrine.example.com/cli.sh | sh
```

Both install to `%LOCALAPPDATA%\Programs\docktrine` and add it to your user
`PATH`, so PowerShell, cmd and Git Bash share one install and one login. Open a
new window afterwards; an editor with a built-in terminal has to be restarted.
The variables above work in both (`$env:DOCKTRINE_NO_LOGIN = 1` in PowerShell).
Building images needs Docker Desktop.

### Git Bash

Git Bash rewrites arguments that look like Unix paths before a program sees
them: `/healthz` arrives as `C:/Program Files/Git/healthz`. The CLI undoes that
for `routes add --health` and `--path`, and for the values in `secrets set`. When it can't tell what you typed, as with `/c/data` or
`/bin/sh`, it stops and changes nothing. Then turn the rewriting off for that
command:

```sh
MSYS_NO_PATHCONV=1 docktrine secrets set prod DATA_DIR=/c/data
```

A value that starts with two slashes loses one without a trace, so use
`MSYS_NO_PATHCONV=1` for those too. Arguments that are files, like `--file`,
`--cert` and `--key`, need the rewriting: leave it on for them.

### Uninstalling

Remove the saved logins first, while there's still a CLI to do it, then the
binary and the `PATH` entry. Revoke the key on your Account page if you're done
with it.

On macOS and Linux:

```sh
docktrine logout --all
sudo rm /usr/local/bin/docktrine    # or: rm ~/.local/bin/docktrine
```

If the installer changed your startup file, delete the lines from
`# >>> docktrine >>>` to `# <<< docktrine <<<`.

On Windows, in PowerShell:

```powershell
docktrine logout --all
Remove-Item -Recurse "$env:LOCALAPPDATA\Programs\docktrine"
```

Then remove `%LOCALAPPDATA%\Programs\docktrine` from `Path`, under "Edit
environment variables for your account" in the Start menu.

## Logging in

```sh
docktrine login https://docktrine.example.com
```

It asks for an API key, which you create on your Account page, without showing
it. It checks the key with the server, then saves it in your config directory,
readable only by you: `~/.config/docktrine/login.json` on Linux,
`~/Library/Application Support/docktrine/login.json` on macOS, and
`%AppData%\docktrine\login.json` on Windows. The key isn't encrypted there, so
treat the file like an SSH key.

| Command | What it does |
| --- | --- |
| `login [url]` | Log in, or replace the key of a server you're logged in to. `--key-stdin` reads the key from a pipe. |
| `whoami` | The server, your account and role, the key's name, and where each setting came from. |
| `servers` | The servers you're logged in to. `*` marks the one commands use. |
| `servers use <server>` | Switch to another one, by address or hostname. |
| `logout [server]` | Remove the current login, or the given one; `--all` removes them all. The key works until you revoke it on your Account page. |

A saved key is only sent to the server it was saved for. With another address
from a flag or a variable, or when the server redirects elsewhere, the CLI
stops and says so.

### CI and scripts

Flags come first, then variables, then the saved login:

1. `--api-url` and `--api-key`
2. `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY`
3. the login you saved

In CI, set the two variables from your CI's secrets; nothing is written to
disk. To save a login from a script, pipe the key in:

```sh
docktrine login https://docktrine.example.com --key-stdin < key.txt
```

If you used the variables before, they keep working. To move to a login, run
`docktrine login`, then take them out of your shell's files.

## Versions and updates

`docktrine version` shows the CLI's and the server's versions. After the
server is upgraded:

```sh
docktrine update          # replace this binary with the server's CLI
docktrine update --check  # only say whether they differ
```

If the binary's directory isn't writable, it asks you to use `sudo`.

When versions differ, commands print one warning; a CLI older than the
server supports stops until you update. Development builds aren't compared.
`GET /api/version` returns the server's version and the oldest CLI it supports.

## Commands

Commands use the server you're [logged in](#logging-in) to. App commands read the app from `docktrine.yaml`, or take
`--app`; preview commands use the current git branch, or `--branch`.

| Command | What it does |
| --- | --- |
| `init [name]` | Write a starting `docktrine.yaml` from what's in the repo and on the server. See [init](#init). |
| `deploy <env>` | Build, push and deploy. Flags: `--tag`, `--no-build`, `--branch`, `--detach`. See [deploy](#deploy). |
| `status` | What runs where, for this app, and its [links to private services](manifest.md#private-services). `--all` shows every app. |
| `history <env>` | Deployments of an environment, newest first. |
| `logs <env>` | Container logs. `-f` follows, `--tail N` limits lines, `--since` and `--until` (a time, or a duration ago like `1h`) keep the lines in between. |
| `rollback <env>` | Redeploy the previous successful version, or the deployment given by `--to <id>`. |
| `scale <env> <n>` | Run the environment as `n` replicas, one per node, rolled one at a time behind the gateway's health checks. `--nodes n1,n2` pins some, `--dry-run` shows where they'd go, or why it can't. See [Replicas](manifest.md#replicas). `status` shows each replica's node, state and health (`node lost`, `replaced`, `asleep` when its node is away). |
| `restart <env>` | Restart the environment's containers as they are, without deploying. |
| `destroy <env>` | Remove containers and hostnames. `--purge` also deletes volumes, except ones taken over from an import, which it lists. `--quarantined` also destroys one in quarantine, which is refused otherwise. |
| `backups <env>` | An app's [backups](operations.md#keeping-backups-elsewhere): in which places, the newest that can be restored, and what is wrong. `--json`. |
| `backups create <env>` | Back it up now, and wait until it's in every place. The app stops meanwhile. `--detach`. Needs `backups.manage`, as do the next three. |
| `backups places <env>` | Where its new backups go: `--to own-node --to offsite=10,30d` (the last 10, and all from 30 days), or `--follow` for where everyone's go. `--daily 03:00` (in your time) also takes one [every day](operations.md#every-day), `off` stops that. |
| `backups restore <env> <id>` | Replace its data with the backup's, and deploy what ran then. `--node n2` [on another node](operations.md#restoring-on-another-node), `--from offsite` from that place only, `--data-only` without deploying. Asks first; `-y` doesn't. |
| `backups delete <env> <id>` | Delete it from every place. Asks first; `-y` doesn't. |
| `storage backups` | How every app's backups are doing. `--json`. |
| `storage destinations` | The [places besides the apps' own nodes](operations.md#keeping-backups-elsewhere): `add <name> --address https://s3.example.com --bucket backups --access-key AKIA...` asks for the secret key (`--secret-key-file -` pipes it in), `add <name> --node n2` uses a node's disk, `set` changes the keys or the address, `test`, `remove`. Needs `storage.view`, or `storage.manage` to change them. |
| `storage send --to <place>...` | Where every app's new backups go, unless it says otherwise. Needs `storage.manage`. |
| `quarantine <app> <env>` | Cut an app off and keep it as it is to look at: routes stop, containers are paused and leave every network. `--reason`, `-y`. Needs `containers.control`. See [Quarantine](containers.md#quarantine). |
| `quarantine show <app> <env>` | What was done on each node, and what the app could read, to rotate. `--json`. |
| `quarantine lift <app> <env>` | End it: `--deploy` deploys it again from its image, `--resume` lets the same containers go on. Asks for [approval](access.md#approving-what-a-key-does). |
| `security show <app> <env>` | The [security profile](manifest.md#security-profiles) it runs with, its nodes' minimum, and how the latest try went. `--json`. |
| `security try <app> <env> <profile>` | Run what's deployed with a stricter profile, watch it, and [go back if that doesn't work](containers.md#moving-an-app-to-a-stricter-profile). `--user`, `--writable`, `--pids`, `--cap-add`, `--sandbox gvisor`, `--service name=<profile>`, `--minutes` (3), `--anyway`, `-y`. `--check` only says what it would do. Needs `apps.deploy`. |
| `db list` | The managed PostgreSQL databases: version, node, memory and state. `--json`. |
| `db create <name>` | Create one: checks the node's memory and disk, then waits until it answers. `--version` (major), `--memory 2GB` (1 GB by default), `--cpus`, `--node`, `--detach`. `--dry-run` only shows the checks. Needs `databases.manage`. |
| `db status <name>` | How it is right now, with its connections and size, its private name, the apps linked to it, and what was last done to it. `--json`. |
| `db logs <name>` | PostgreSQL's log, with the flags of `logs`. Statements that failed are in it. `--replica <node>` for a replica's. |
| `db console <name>` | `psql` as the superuser, through the server: nothing to install or reach here. Needs a terminal (in Git Bash's own window, `winpty docktrine db console <name>`) and `databases.console`, and asks for [approval](access.md#approving-what-a-key-does). Closes after 30 minutes without input. |
| `db start\|stop\|restart <name>` | Start, stop or restart it; `start` also brings back a destroyed one whose data was kept. `--detach`. Needs `databases.manage`. |
| `db snapshot <name>` | Take a [snapshot](databases.md#snapshots) now, while it runs, and wait until it's done. `--note "before the migration"`, `--detach`. Needs `databases.manage`. |
| `db snapshots <name>` | Which moments it can be restored to, and each snapshot with its ID. `--at 03:00` (in your time) and `--keep-days 14` change when the daily one is taken and how long they're kept, with `databases.manage`; `--target s3` for those in S3. `--json`. |
| `db restore <name>` | [Go back](databases.md#restore) to a time, `--to "2026-12-24 09:29:30"` (in your time), or to a snapshot, `--snapshot <id>`. `--into <name>` makes a new database of it, with `--node`, `--memory` and `--cpus` (as the first one); `--in-place` puts the database itself back. Shows the checks, then asks (`-y` doesn't); `--dry-run` only shows them. `--from node` or `s3`, `--detach`. After one in place, `--keep` deletes the data from before and `--undo` goes back to it. Needs `databases.manage`; in place, `--keep` and `--undo` need `databases.destroy` and ask for approval. |
| `db import <name> <app/env>` | [Copy a database](databases.md#import) that runs in an app's own stack into a new one in it, or with `--from-url` one at an address: asks for the connection string, or `--from-url-file` (`-` is standard input). Shows the checks, then asks (`-y` doesn't); `--dry-run` only shows them. Then says how to switch the app over and how to go back, and `--guide <database>` says it again. `--list` shows what is in your apps (`--json`). `--service`, `--source-database`, `--database` (what the copy is called), `--detach`. Needs `databases.manage`, and `containers.shell` on the app, which asks for approval. |
| `db s3 set <name>` | Keep [a second copy in S3](databases.md#a-second-copy-in-s3): `--endpoint https://s3.example.com --bucket backups`, `--region`, `--path` (the database's name), `--access-key`, `--ca-cert`, `--keep-days`, `--at`. Asks for the secret key, or `--secret-key-file`. Tests it, shows the encryption key once and asks for it back; without a terminal, `--save-key <file>` writes it there. `--key-file` for a folder that has this database's snapshots already. Run it again to change something. Needs `databases.manage`. |
| `db s3 test\|remove <name>` | Test the connection now, or stop using S3; what is in the bucket stays. Needs `databases.manage`. |
| `db link <name> <app/env>` | Give an app a database and user of its own there, and its connection string as a secret: [managed databases](databases.md#linked-apps). Applies on the app's next deploy. `--secret` (`DATABASE_URL`), `--database` (the app's name), `--replicas-secret DATABASE_RO_URL` for one more that only reads, from its replicas (empty removes it), `--detach`. Also approves a link a deploy asked for; `app/preview` approves all previews. Needs `databases.manage`, and unless the app asked, `apps.deploy` and `secrets.write` on it. |
| `db rotate <name> <app/env>` | A new password for the app: sets the secret, deploys the app as it is, then ends the old password. If the deploy fails both keep working; run it again to finish. `--detach`. Needs the same. |
| `db unlink <name> <app/env>` | Shows what it does, then asks (`-y` doesn't). Closes the network, cuts the app's connections and removes the secret. The data stays unless `--delete-data`, which needs `databases.destroy` and asks for approval. `--dry-run`, `--detach`. Needs `databases.manage`. |
| `db contents <name>` | The PostgreSQL databases in it with their size and extensions, its users, and the extensions on offer. `--json`. |
| `db database add\|drop <name> <database>` | Add an empty PostgreSQL database, or delete one with its data and the users that were for it. `drop` shows what goes, then asks (`-y` doesn't), is refused while an app is linked to it, needs `databases.destroy` and asks for approval. `--dry-run`. |
| `db extension add\|remove <name> <database> <extension>...` | Turn extensions on or off. All of them or none; one that something uses stays. |
| `db user add <name> <user>` | A user for a person, or something that isn't an app here: reads every table of one database, or with `--write` changes rows too. `--database` (if there is more than one), `--limit 5` connections. Prints the password and connection string, once. |
| `db user password\|limit\|remove <name> <user>` | A new password (the old one stops at once), another limit of connections (0 for none; also for a linked app's user, named as its database), or no user any more. |
| `db settings <name> [setting=value]...` | Without values: its memory, CPUs and the settings that were changed; `--all` lists what can be. With them: checks them, says which need a restart, asks before one (`-y` doesn't), then applies them. If PostgreSQL doesn't start with them, the old ones come back. `--reset <setting>`, `--memory 2GB`, `--cpus 2`, `--dry-run`, `--detach`, `--json`. |
| `db monitor <name>` | How it was over the last days: size and growth, when the disk is full, connections, replicas and the [slowest queries](databases.md#monitoring). `--days 1`, `7` or `30`, `--json`. |
| `db alerts <name>` | When it [alerts](databases.md#monitoring) about its disk, replicas and connections; `--disk-days 30`, `--lag-minutes 10` and `--connections 90` change it, which needs `databases.manage`. |
| `db upgrade <name>` | Go to the [newest minor version](databases.md#newer-versions) of its PostgreSQL, such as from 18.6 to 18.7, on the same data. Shows the checks and which apps can't connect for about 10 seconds, then asks (`-y` doesn't). If the new version doesn't work, the one from before comes back. `--version 18.7` goes to no other, `--dry-run`, `--detach`. Another major version is refused. Needs `databases.manage`. |
| `db replica list <name>` | Its [read replicas](databases.md#read-replicas), how each is and how far behind. `--json`. |
| `db replica add <name> --node <node>` | Copy it to another node and keep the copy up to date; checks the node first (`--dry-run` only does that), and needs `databases.manage` on it too. `--detach`. |
| `db replica rebuild\|remove <name> <node>` | Copy it again, for one that can't catch up, or remove it with its copy of the data (asks, unless `-y`). `--detach`. |
| `db replica promote <name> <node>` | [Make it the primary](databases.md#promoting-a-replica): shows the checks and what happens, then asks (`--yes` doesn't). Nothing is lost, and apps can't connect for a few seconds. If the primary doesn't answer it's refused, unless `--force`: that can lose data, needs `databases.destroy` and the name typed, and asks for approval. `--dry-run`, `--detach`. Needs `databases.manage` on both nodes. |
| `db destroy <name>` | Shows what goes and what stays, then asks (`-y` doesn't). The data and its snapshots stay on the node unless `--delete-data`, which deletes both for good and frees the name. `--dry-run`, `--detach`. Needs `databases.destroy`, and asks for approval. |
| `links [env]` | This app's [links to private services](manifest.md#private-services), both ways: allowed, pending (and why) or revoked, port by port, and live grants no link uses yet. `--all`, `--json`. |
| `links approve\|revoke\|lift <env> <consumer>` | A live grant or revocation on this app's environment, with no deploy: `approve` lets the consumer (`app/env`, `app/preview`, `app/*`) connect, `revoke` refuses it whatever the file says and cuts its open connections (asks first; `-y` doesn't), `lift` goes back to what the files say. Applies within seconds, audited. Needs `apps.deploy` on the provider. |
| `secrets list\|set\|unset <env>` | See [Secrets](manifest.md#secrets). |
| `nodes list\|remove` | List nodes, the machines your apps run on, or remove one from Docktrine (its containers keep running). Add or edit nodes with `nodes join` or on the Nodes page. |
| `nodes label <node> [key=value] [key-]` | Set a node's labels, or remove one with a trailing `-`, for [`placement.labels`](manifest.md#replicas). `--dry-run` shows the result. |
| `nodes join [name]` | Print a one-time command that turns a new machine into a node. `--ingress-port` (default 8880), `--address`. |
| `nodes health <name>` | Check that a node is reachable, and its Docker and ingress status. Says when the ingress should be installed again, with the command. |
| `nodes ingress <name>` | Install or update the node's Traefik, and `docktrine-socket`, the filter it reads containers through. `--port` (default 8880), `--bind`. |
| `nodes isolation <node> [on\|off]` | Without `on` or `off`, samples the node's connections (`--seconds`, 10) and lists the apps that talk outside declared links, with the [`private:` and `uses:`](manifest.md#private-services) lines that would declare them, and the environments to deploy again first. `on` takes the node's apps off the network they share, with no restart; `off` puts them back. New nodes start with it on. |
| `nodes host-ports <node> [close\|open]` | Without `close` or `open`, samples the node's connections (`--seconds`, 10) and lists which containers opened [the node's own ports](containers.md#the-nodes-own-ports), with the [`host_ports:`](manifest.md#the-nodes-ports) lines that keep them open. `close` closes the others to the node's containers, on trial: if Docktrine no longer reaches the node, they open again. `open` undoes it. Neither restarts anything. |
| `nodes minimum <node> [docker\|default\|strict]` | Without a profile, the node's [least security profile](containers.md#a-nodes-minimum) and what runs below it; `--for strict` lists what would be below that. With one, set it: nothing restarts. Lowering it asks for [approval](access.md#approving-what-a-key-does). |
| `nodes checks <node>` | [Check its security](containers.md#checking-a-nodes-security): the versions of Docker and runc, seccomp, AppArmor or SELinux, the kernel, a waiting reboot, and what Docktrine set up there, the worst first. `--gateway` instead of a node checks the machine Docktrine runs on. `--json`. |
| `nodes containers <node>` | [Check what runs there](containers.md#checking-what-runs-on-a-node) against what was deployed: containers with more than their deployment gave them, and those Docktrine didn't start that reach the node. `--json`. |
| `nodes accept <node> <container>` | Accept one that Docktrine didn't start, with `--reason "why"`. `--revoke` withdraws it. |
| `nodes prune <name>` | Remove dangling images. `--all` removes every image no container uses, including ones Docktrine didn't create. |
| `keys list\|create\|rename\|revoke` | Manage API keys. `create` takes `--expires <days\|never>` `--allow <address>` and `--unattended`. See [API keys](access.md#api-keys). |
| `keys renew <name>` | Make a key last again from now, for the default time or `--expires`. |
| `keys assign <name> <username>` | Give a key [without an owner](access.md#keys-without-an-owner) to a user. Needs `keys.manage`; asks first, `-y` doesn't. |
| `keys allow <name> <address>...\|any` | The IP addresses and networks a key works from. |
| `keys unattended <name>` | Let a key do sensitive actions without its owner's [approval](access.md#approving-what-a-key-does), for CI. `--off` makes it ask again. |
| `keys expiry [days\|never]` | How long new keys last (90 days by default). Setting it needs `keys.manage`. |
| `registry` | Where the [built-in registry](server.md#built-in-registry) is and how much it holds. Logs Docker in to it with your API key if it isn't already, so `docker push` and `docker pull` work. |
| `registry ls` | Repositories, with their size and last push. |
| `registry tags <repo>` | Tags of a repository: digest, size, platforms, who pushed it, and which environments run it. |
| `registry rm <repo>:<tag>` | Delete a tag. Asks first, and says if an environment runs it; `-y` doesn't ask. |
| `routes [list]` | The load balancer's routes: source, hostnames and paths, backends, TLS, on or off. See [Routes](routes.md). |
| `routes status [id\|name]` | Each route's backends (health, node, requests in flight, whether they take traffic, which are backups) and its traffic over the last 5 minutes, and whether it's running on its backups. See [Health and traffic](routes.md#health-and-traffic). |
| `routes add` | Add a custom route: `--host` and `--backend` (repeatable; `host:port=3` weighs 3), `--backup` (repeatable; only used when every `--backend` is down, see [Backup backends](routes.md#backup-backends)), `--path`, `--tls`, `--disabled`, `--health PATH` (or `tcp`, with `--health-port`), `--balance`, `--sticky`, `--retry-methods`, `--max-requests`, `--firewall off\|detect\|block`, or `--file route.json` for every option (with an `id`, it replaces that route). `--dry-run` says what would change. Needs `routes.manage`. |
| `routes set <id\|name>` | Change a route's settings; for now `--firewall off\|detect\|block\|default` (the [firewall](firewall.md)'s mode, keeping its other settings). `--dry-run`. Needs `routes.manage`. |
| `routes rm <id\|name>` | Delete a custom or imported route. Asks first; `-y` doesn't. `--dry-run`. |
| `routes test <url>` | Which route a URL would hit, and why. `-X` sets the method. |
| `routes import` | What NPM's proxy hosts would become; `--apply` creates the imported routes, switched off. |
| `routes balance <app/env>` | An app route's load balancing: what applies and what `docktrine.yaml` says. `--balance`, `--sticky`, `--max-requests`, `--retry-methods`, `--retry-duration`, `--health-interval`, `--health-timeout`, `--health-fall`, `--health-rise`, `--health-status`, `--drain` change it without a deploy, `--reset key` (or `all`) puts the file's back, `--dry-run`. Kept until the next deploy; prints the yaml that keeps it. Needs deploy on the environment. See [Routes](routes.md#changing-an-apps-balancing-without-a-deploy). |
| `routes move <hostname> lb\|npm` | Move a hostname between NPM and the load balancer during the migration. `--dry-run`. |
| `routes certs` | Which certificate each hostname gets (issuer, expiry, or none yet) and the uploaded ones; `--check` checks now. `routes certs add --name --cert --key` uploads one, `routes certs rm <id>` deletes it. See [Routes](routes.md#certificates). |
| `waf [status]` | The [web application firewall](firewall.md): the default, and each HTTP route's mode, paranoia, body limit, exclusions, rate limits and events over the last day. |
| `waf events [route]` | Its events, newest first: `--route`, `--app` with `--env`, `--rule`, `--client`, `--action blocked\|would_block\|logged`, `--since`, `--until`, `--limit`, `--before <id>` for the next page; `--by rule\|route\|client` counts them instead. |
| `waf set [route]` | Change a route's firewall: `--mode off\|detect\|block\|default`, `--paranoia`, `--body-limit 64KiB`, `--uploads` and `--others pass\|refuse`, `--exclude rule[:/path]` and `--include` to remove one, `--patch-off VP-0001` and `--patch-on` for [virtual patches](firewall.md#virtual-patches), `--reset` to follow the default. Without a route, the default, and `--keep-days`, `--keep-events` for events. `--dry-run`. Needs `routes.manage`. |
| `waf limits [route]` | The [rate limits](firewall.md#rate-limits) of a route, or of every route. |
| `waf limit <route> [/path]` | Limit how many requests a visitor makes: `--sign-in` for a sign-in page (`POST /login`, 10 a minute, block), or `--requests`, `--per` and `--mode off\|detect\|block`; `--method` for only some. `--remove` takes a limit away. `--dry-run`. Needs `routes.manage`. |
| `waf proxies [address...]` | The [proxies in front of the gateway](firewall.md#behind-a-cdn-or-another-proxy), whose `X-Forwarded-For` says who the visitor is; with addresses, replaces the list. `--none` empties it. `--dry-run`. Needs `routes.manage`. |
| `waf bans [address or request ID]` | The visitors [banned](firewall.md#bans) now, and when visitors are. `--limit`. |
| `waf ban <address>` | Refuse an address for some time: `--for 48h` (24h by default), `--reason`. Needs `routes.manage`. |
| `waf unban <address>` | Lift a ban; `--all` lifts every one. Needs `routes.manage`. |
| `waf ban-settings` | When visitors are banned: `--on`, `--off`, `--hits`, `--window`, `--first`, `--longest`, `--allow` (replaces the list; `--no-allow` empties it), `--own-hostnames`. `--dry-run`. Needs `routes.manage`. |
| `waf patches` | The [virtual patches](firewall.md#virtual-patches) in the gateway's image: ID, CVEs, fixed versions, advisory. |
| `waf candidates [CVE]` | [Patch candidates](firewall.md#patch-candidates): CVEs a virtual patch could be written for, from open data; with a CVE, its advisories, versions, scores, templates and rules. `--limit` (20; 0 for all). `skip <CVE> --reason` and `unskip <CVE>` need `routes.manage`. Needs `routes.view`. |
| `waf findings [app env]` | [CVE findings](firewall.md#vulnerable-images) in the images environments run: severity, fixed version, exploited in the wild (CISA KEV), EPSS, the virtual patch that covers it. Without an environment, each one's counts and what to fix now. `--severity`, `--exploited`, `--fixable`, `--alerting`, `--limit` (30; 0 for all). Needs `apps.view` on the environment. |
| `waf hold <app> <env> [on\|off]` | The environment's [deploy hold](firewall.md#deploy-holds): refuse deploys of images with a critical or exploited vulnerability that has a fix, unless its risk is accepted. Without on or off, shows it and the accepted risks; `--history` adds expired and withdrawn ones. Changing it needs `apps.deploy`. |
| `waf accept <app> <env> <CVE>...` | Accept CVEs' risk so the deploy hold lets them through: `--reason` and `--for 30d` or `--until 2027-01-31` (a year at most), audited. `--revoke` withdraws it. Needs `apps.deploy` on the environment. |
| `waf patch test FILE` | Run a [local patch](firewall.md#local-patches) (a directory with patch.json and rules.conf, or one JSON file with `rules`) on the gateway with its tests and the ordinary-traffic corpus; nothing is applied. Exits 1 when it fails. Needs `routes.manage`. |
| `waf patch add FILE` | Test it, show the change and the routes that will run it, ask, then add it to this install: a load balancer config change, in detect for `--detect-for` (72h). `--dry-run`, `--yes`. Needs `routes.manage`. |
| `waf patch list` | This install's local patches, on, off or in detect, and the next free ID; `--json` has their whole files. Needs `routes.view`. |
| `waf patch on\|off\|remove ID` | Switch a local patch on or off, or remove it: config changes. `--dry-run`. Needs `routes.manage`. |
| `waf suggest <env\|route>` | The [exclusions an app needs](firewall.md#finding-them), from what the firewall matched: likely, unclear or left alone, with the reasons. An environment of `docktrine.yaml` (or `--app`), or a route. `--since` (7d), `--all` lists those left alone or put away too, `--write` adds the likely ones to `docktrine.yaml`. Changes nothing on the server. |
| `waf put-away <env\|route> <rule>:</path>` | [Hide a suggestion](firewall.md#not-ours) that isn't the app's, for everyone: `--reason` is required, `--undo` shows it again. Its alert resolves; the firewall doesn't change. |
| `waf check <env\|route> --requests FILE` | What the firewall [would refuse](firewall.md#checking-before-a-release) of a recording (HAR), a list of requests or an [API description](firewall.md#an-api-description) (OpenAPI 3), before a release, with the local `docktrine.yaml`'s settings. `--requests` and `--map localhost:5173=shop.example.com` are repeatable. `--from https://shop.example.com` is the site that calls an API description's operations. `--deployed` checks what runs now, `--save FILE` writes the requests without their secrets, `--write` adds the exclusions to `docktrine.yaml`. Exits with 0 (all pass), 1 (one refused) or 2 (couldn't tell). Needs `apps.deploy`, or `routes.manage` for a route that isn't an app's. |
| `waf exclusions <route>` | The rules a route has turned off, everywhere or under a path prefix. |
| `waf exclude <route> <rule>[:/path]` | Turn a rule off on a route, or only under a path prefix (a false positive, from its event); `--remove` turns it back on. `--dry-run`. Needs `routes.manage`. |
| `alerts` | What's wrong right now (certificates near expiry or missing, the load balancer unreachable or refusing its config, routes waiting to load), most severe first; `--resolved` adds the ones resolved lately, and events: things that happened once. |
| `alerts channels` | [Where alerts are sent](alerts.md): `add <name> --format json\|discord\|slack\|ntfy` asks for the URL (`--secrets-stdin` pipes it in) and sends a test, `add <name> --email <address> --smtp <server> --from <address> --username <name>` does the same for email and asks for the password, `set`, `test`, `deliveries`, `rm`, and `kinds` lists what a channel can choose. Needs `alerts.manage`. |
| `alerts heartbeat` | [Pings a monitor elsewhere](alerts.md#heartbeat), which notices when this server is gone: `set` asks for the URL (`--every` minutes, `--secrets-stdin`), `ping`, `off`. Needs `alerts.manage`. |
| `lb status\|history\|revert\|pause\|resume\|safe-mode\|bans\|unban` | Repair the load balancer, or lift a [ban](firewall.md#bans), from a root shell on the gateway, through its local socket, with no login. See [Routes](routes.md#when-the-load-balancer-locks-you-out). |
| `network [status]` | The private WireGuard network: its CIDR and the gateway's endpoint, each member's address, status, last handshake, endpoint and traffic, and the gateway's agent (`docktrine-wg`). Needs `network.view`. |
| `network enable --endpoint <name>` | Turn the network on, with the gateway as its hub: `--endpoint` is a public DNS name that points at the gateway; `--cidr` (default 10.88.0.0/16), `--port` (UDP, default 51820). Prints the ufw and firewalld commands that open the port. Needs `network.manage`. |
| `network disable` | Turn it off, once no node is on it. Asks first; `-y` doesn't. |
| `network rotate <node>` | Give a node a new WireGuard key: the node switches and the gateway follows; with no handshake on the new key within two minutes both go back to the old one. A node that isn't up rotates after its next handshake. Asks first; `-y` doesn't. Needs `network.manage`. See [the private network](network.md#rotating-a-nodes-key). |
| `network devices [list]` | Your [devices](network.md#your-devices) on the network: address, last seen, when the key expires. `--all` shows everyone's (needs `network.manage`). |
| `network devices add <name>` | Add a device: makes its key pair here and writes its WireGuard config to `./<name>.conf` (`--out`, `-` prints it, e.g. for `qrencode`; `--force` overwrites). Docktrine only gets the public key. `--no-dns` leaves the network's DNS out of the config. |
| `network devices renew\|remove <name\|id>` | Make a device's key last another expiry period (an expired one comes back), or remove it for good (asks first; `-y` doesn't). Others' need `network.manage`. |
| `network devices expiry [days\|off]` | How long devices' keys last (90 days by default). Setting it needs `network.manage`. |
| `connect [app/env[:port]]...` | Open [private services](network.md#docktrine-connect) on local ports, with no WireGuard app or root: WireGuard runs in the CLI as a temporary device of yours until Ctrl-C. Each port opens on `127.0.0.1` at its own number; `--port`, once per port in order, moves them. Without arguments, a list to pick from. Needs `apps.connect` on the environment. |
| `import portainer --url <url>` | Show what would be imported from Portainer; `--apply` imports. Token in `PORTAINER_TOKEN`. See [Importing from Portainer](import-portainer.md#from-the-cli). |
| `version` | The CLI's version and the server's. See [Versions and updates](#versions-and-updates). |
| `update` | Replace the CLI with the server's. `--check` only reports. |

## init

`docktrine init` looks before it writes:

- **How the app builds**: a compose file makes a compose app; otherwise
  `./Dockerfile`.
- **The port**: from the compose file, the Dockerfile's `EXPOSE`, or 80 for
  web server images. Compose apps route to a service like `web` or `app`.
- **Secrets**: compose variables without a default, like `${POSTGRES_PASSWORD}`.
- **Node and domain**, from the server: the default node, and a hostname
  under the domain your other apps use (`<app>.dev.example.com`).
- **Replicas**: the commented `prod` example has `replicas: 2`, unless the
  compose file keeps data in volumes, which
  [replicas](manifest.md#replicas) can't have.

It prints what it assumed. Check the file, then `docktrine deploy dev`.

### Taking over an imported stack

When the app name (or `--from app/env`) is a stack
[imported from Portainer](import-portainer.md), `init` takes it over
instead of starting fresh. It writes `docktrine.compose.yml`, which is the
stack as it runs now, with these changes:

- **Images are built from the repo** wherever it finds how: a `build:`
  section for the same service in the repo's compose file, or a directory
  with a `Dockerfile` named after the service or the end of its image name
  (`127.0.0.1:5000/shop-backend` → `./backend`). Deploys push them to the
  [built-in registry](server.md#built-in-registry), so an old registry
  isn't needed any more. Official images like `postgres:17` stay as they are.
- **Likely secrets move out of the file**: inline values like
  `JWT_SECRET=...` become `${JWT_SECRET}`, and `init` offers to store them
  as secrets with the values the stack runs with (`--yes` doesn't ask).
  The values it leaves in the file are listed, so you can check them
  before committing it.
- **It backs up first**: the manifest sets `backup: before: upgrade`, so
  the first deploy, which replaces what was imported, backs up the volumes.
- **Everything else stays**: the node, compose project, volumes, ports,
  container names, hostnames and variables. The data stays where it is.

Then `docktrine deploy prod`. The values stay visible in the environment's
older deployments, so rotate the ones that matter.

## deploy

- **Images are built for the node's platform** (say `linux/amd64`),
  whatever machine you deploy from, unless the manifest sets `platform`.
- **From arm64 to amd64** (an Apple Silicon Mac, say), `RUN` steps need
  emulation; without it they fail with `exec format error`. Install it once
  with `docker run --privileged --rm tonistiigi/binfmt --install amd64`, or
  cross-compile with `FROM --platform=$BUILDPLATFORM`.
- **Compose services with `build:`** are pushed as
  `<registry>/<app>-<service>:<tag>` ([Compose apps](manifest.md#compose-apps)).
- **Registry login** happens by itself.
