# hlidskjalf

A homelab hub: one interface that shows every machine, service and agent live, keeps long history, reports over any range and acts through a small helper at home. One Go binary, one repository.

## Modes

`hlidskjalf` is a single binary with subcommands:

- `serve`: the hub, a web interface with live numbers and history.
- `helper`: a small agent at home that holds the credentials for write actions and dials out to the hub.
- `wake`: a container that sends Wake-on-LAN packets and reports a disk array.
- `archive`: a nightly copy of the hub's data.

Further subcommands: `inventory`, `token`, `bench` and `version`.

## Configuration

Configuration lives outside this repository, in files on the machines that run the binary. Nothing about a particular estate is stored here.

## Build

    make fmt-check test
    make build
    ./hlidskjalf version

A tag `vX.Y.Z` publishes the binary, its checksums and a container image.

## License

MIT, see `LICENSE`.
