# Earthling

A personal server you can share with friends. You run a node, install small apps on it,
and connect it to other people's nodes by invitation.

Apps, their screens and the kernel are written in Earthling, a typed language based on
Elm. The runtime and compiler are in Go.

This is an experiment. The security hasn't been reviewed, keys are stored unencrypted,
and nodes haven't been tested over the open internet yet.

## Why

A shared shopping list shouldn't need a company's server, and running your own shouldn't
mean maintaining a database and a pile of software you can't read.

[Urbit](https://urbit.org) has a good answer to this: keep the whole server as one value,
log every event, and build everything on a tiny fixed core. I wanted that design in a
language more people can read, with free identities and per-app permissions.

## How it works

Every click, timer or message is written to a log, then run through a pure function that
returns the new state. Replaying the log gives the same state. Apps don't use a database;
they return a new model and it gets saved:

```elm
DeleteClicked id ->
    ( { model | notes = List.filter (isNot id) model.notes }, [] )
```

Apps start with no access to timers, the web, other apps or your friends. You grant those
at install time.

See [the guide](docs/guide.md) for details, limitations and a longer comparison with Urbit.

## Try it

Needs Go 1.26+ on Linux or macOS.

```
go build -o bin/earthling ./cmd/earthling
bin/earthling init mynode
bin/earthling run mynode --peers :7000
```

Open the link it prints, then in another terminal:

```
bin/earthling install mynode demo/Notes.earth
```

Edit `demo/Notes.earth` and upgrade it while the node is running:

```
bin/earthling upgrade mynode notes demo/Notes.earth
```

After pulling a new version of Earthling, restart the node, run `replace-kernel`, and
`upgrade` each app. Run `bin/earthling` to list all commands.

## Apps

| App | What it does | Grants |
| --- | --- | --- |
| `demo/Notes.earth` | Notes; the simplest example | |
| `apps/Potluck.earth` | Sign-up lists; guests only need a link | `WebServe` |
| `apps/Shopping.earth` | Shared list that syncs between two nodes | `Talk network` |
| `apps/Tab.earth` | Who owes whom | `Talk network` |
| `apps/Sealed.earth` | Both answer a question before seeing the other's answer | `Talk network` |
| `apps/Give.earth` | Send an app to a friend | `GiveApps`, `Talk network` |
| `apps/Network.earth` | Connects nodes | `PeerLink`, `Timers` |

Pass each grant as its own flag, e.g. `--grant GiveApps --grant "Talk network"`.

## Connect two nodes

Install the network app on both:

```
bin/earthling install mynode apps/Network.earth --grant PeerLink --grant Timers
```

1. On a node with a reachable UDP port, save its address (e.g. `203.0.113.5:7000`) in the
   app and click "Make an invitation".
2. Paste the invitation into the other node and click "Accept".

If neither is reachable, a third node can relay for them. The guide covers that and
recovery keys. Both nodes need the same version of the network app.

## Code

- `core/`: values and two evaluators, specified in [docs/core.md](docs/core.md): `eval.go`
  is the simple one, `fast.go` is the one that normally runs
- `compiler/`: type checker, compiler and optimizer
- `std/`: standard library and kernel
- `node/`: runtime (log, storage, web server, networking)
- `web/`: browser client, built into `node/page` with `bun install && bun run build`
- `apps/`, `demo/`: apps and end-to-end tests
- `coretext/`, `named/`: text format for the core

```
go test -short ./...
go test ./...          # about 5 minutes; needs port 9000 free
```

## License

[MIT](LICENSE). The bundled React (MIT) and Instrument Sans (OFL) have their licenses in
`node/page`.
