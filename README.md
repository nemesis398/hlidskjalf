# hlidskjalf

One page for a whole homelab: every machine and service live, in one Go binary.

![The home page of the hub: backups, alerts, the CPU of five machines over 24 hours, what needs attention, and the core services](docs/home.webp)

## Why I built it

I wanted one page for the whole homelab, not one tool for each question. Beszel knows the machines and Uptime Kuma knows the services, so the hub reads both and puts them side by side. The page lists what needs me and says that everything else is fine.

## What works today

The project is young. This is what the code does now:

- **Home:** backups, alerts of the last 24 hours, CPU, memory and disk of every machine with a 24 hour chart, core services with their last beats, and a list of what needs you.
- **Live:** the page follows the data through an event stream, no reload.
- **Machines:** your inventory, Beszel and Kuma side by side, so a host that one tool does not watch shows up as missing.
- **Status:** the age and state of each source and the expiry of the Beszel token.
- **Reading only:** the hub reads Beszel and Kuma and writes nothing to either.
- **Tools:** `inventory render` turns an Ansible-style inventory into JSON, `token new` makes a scoped token and prints the hash for the configuration.

|  |  |
| --- | --- |
| ![The Machines page: each host of the inventory with its Beszel system and its Kuma monitors, a host without either marked missing](docs/coverage.webp) | ![The Status page: the state and age of each source and the expiry date of the Beszel token](docs/status.webp) |
| Machines: what the inventory names against what Beszel and Kuma watch. | Status: how fresh each source is. |

The pictures show a local copy with invented machines and made-up data.

## Planned

- The `helper`, `wake`, `archive` and `bench` subcommands. They exit with "not implemented".
- The Services, Agents, Config and Reports pages. The tabs are there, the pages are not.
- The updates and agents cells on Home.
- History beyond 24 hours. The hub keeps what it polled in memory.
- Reports over any range, and actions.
- A read-only MCP server. There is no MCP code yet.

## Modes

`hlidskjalf` is a single binary with subcommands:

- `serve --config PATH`: the hub. It polls Beszel and Kuma and serves the pages. It expects a reverse proxy in front that sets `Remote-User` and the edge secret header.
- `inventory render DIR`: reads the inventory in `DIR` and prints it as JSON.
- `token new CLIENT SCOPE`: prints a new token, and the line with its hash for the configuration.
- `version`: prints the version.

## Configuration

Copy `config.example.yaml` and keep the copy outside this repository, because it names your machines. Secrets are never in the file: each one is read from the environment variable that a `*_env` key names. `serve` also needs the inventory as JSON, from `inventory render`.

## Build

    make fmt-check test
    make build
    ./hlidskjalf version

A tag `vX.Y.Z` publishes the binary, its checksums and a container image.

## License

MIT, see `LICENSE`.
