# WatchMyVPS agent

A program that runs on your VPS, reads how the server is doing every minute and sends it to [WatchMyVPS](https://watchmyvps.com),
which alerts you when it goes down, runs out of resources or something odd happens. This is all the code that gets installed on your server.

- **No root**: it runs as its own `watchmyvps` user, with no login and no special permissions.
- **Read-only**: it doesn't run commands, open ports or take orders. All it does is one `POST` over HTTPS.
- **No dependencies**: Go with the standard library, a single binary.

## What it sends

To see it yourself, without sending anything:

```sh
watchmyvps-agent -once
```

It prints exactly the JSON that is sent every minute:

| Data | Where it comes from |
| --- | --- |
| Total and per-core CPU, I/O wait, CPU stolen by the provider, load | `/proc/stat`, `/proc/loadavg` |
| Memory and swap | `/proc/meminfo` |
| Space and inodes of each disk | `/proc/self/mounts` and `statfs` |
| Network traffic | `/proc/net/dev` |
| Top processes: name, count, CPU, memory and start time | `/proc/<pid>/stat` |
| The systemd service or container each of those processes belongs to | `/proc/<pid>/cgroup` |
| Each container: short ID, CPU, memory, memory limit, killed processes and start time | `/sys/fs/cgroup` (cgroup v2) |
| Processes the system killed for lack of memory | `/proc/vmstat` |
| TCP ports that listen beyond the machine itself: only the number | `/proc/net/tcp`, `/proc/net/tcp6` |
| SSH sessions: user and the IP address they came from | `/run/systemd/sessions` |
| Time of the last boot | `/proc/stat` |
| Server name, operating system, kernel and architecture | `hostname`, `/etc/os-release`, `/proc/sys/kernel/osrelease` |

For each process it only reads the short name, never its arguments (that's where passwords usually go).
It doesn't read your files, logs or environment variables, and it never sees what is typed in an SSH session.

Containers are identified by the short ID you see in `docker ps`, not by name: only the Docker socket gives the name, and access to it
is equivalent to root. The agent never touches it.

## Install

The dashboard gives you the command with your token:

```sh
curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/install.sh | sudo sh -s -- --token wmv_xxx --endpoint https://app.watchmyvps.com
```

Everything comes from the [latest release](https://github.com/watchmyvps/agent/releases/latest) of this repo: the installer and the binary.
[`install.sh`](./install.sh) downloads the binary, verifies its checksum and sets it up as a hardened systemd service:
no privileges, no writes to the system, at most 64 MB of memory and 10% of a CPU.

If you'd rather read it before running it:

```sh
curl -fsSLO https://github.com/watchmyvps/agent/releases/latest/download/install.sh
less install.sh
sudo sh install.sh --token wmv_xxx --endpoint https://app.watchmyvps.com
```

- Update without entering the token again: `curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/install.sh | sudo sh -s -- --update`
- Uninstall: `curl -fsSL https://github.com/watchmyvps/agent/releases/latest/download/uninstall.sh | sudo sh`
- Logs: `journalctl -u watchmyvps-agent -f`

## Configuration

`/etc/watchmyvps/agent.conf` (only root and the agent can read it):

| Key | What it is |
| --- | --- |
| `WATCHMYVPS_ENDPOINT` | Where it sends the data |
| `WATCHMYVPS_TOKEN` | Your server's token |
| `WATCHMYVPS_INTERVAL` | Seconds between sends (10 to 3600, default 60) |

## Verify the binary

Every release is built by [GitHub Actions](./.github/workflows/release.yml) from this code, which publishes the
checksum next to the binary. Releases are immutable: once published, nobody can change their files.
You can also build it yourself:

```sh
./build.sh                                            # with Docker: tests and binaries in dist/
go build -o watchmyvps-agent ./cmd/watchmyvps-agent   # with Go 1.26
```

## License

[MIT](./LICENSE).
