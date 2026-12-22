# Earthling

A small personal server for you and the people you know. You run a node, install small
apps whose code you can read, and connect it to your friends' nodes.

```elm
update context msg model =
    case msg of
        DraftChanged text ->
            ( { model | draft = text }, [] )

        SaveClicked ->
            ( { model | notes = model.draft :: model.notes, draft = "" }, [] )
```

This is how an app changes what it holds. There is no database call: the new state is
the save.

> **This is an experiment.** Nobody has reviewed its security, the network part has only
> run on test networks, and a node keeps its keys unencrypted. Do not put anything on it
> that you cannot afford to lose or to have read.

## The idea

**The whole server is one saved value.** The kernel, every app and all their data live in
it. An event, such as a click or a message from a friend, is written to a log and then
turns the old value into a new one. So a crash loses nothing that was accepted, and
replaying the log gives the same state again, down to one hash.

**One small language, all the way up.** The kernel, the apps and their screens are written
in Earthling, a typed language modelled on Elm. It compiles to a frozen core with nine
kinds of expression, which is meant to be small enough for one person to write again in a
week. The runtime and the compiler are in Go.

**An app can do only what you allow.** It starts with no access to the clock, the web, your
friends or your other apps, and you grant each one by name.

## Why

Most of what people do together online, such as a shopping list, who owes whom, or who
brings what to a party, goes through a company's server. Running your own server instead
usually means looking after a database, an operating system and programs you cannot
follow.

[Urbit](https://urbit.org) showed another way: a personal server with one state, an event
log and a tiny fixed core. Earthling starts from the same idea, and is a try at making it
something that more people can read and use:

- **Plain words.** A node is a node and an app is an app. The code reads like code, and the
  compiler says what is wrong in a sentence.
- **Free names, no ranks.** A name is a key that your node makes for itself. There is
  nothing to buy and nobody above you.
- **Permissions from the start.** Apps are kept apart, and the kernel refuses what you did
  not grant.
- **People you know.** You connect by passing on an invitation. There is no public network
  to join, and so no strangers and no spam from them.

It leaves things out on purpose: decimal numbers, because machines disagree about them;
raw speed, because the evaluator is a plain interpreter; and a compiler written in its own
language.

[The guide](docs/guide.md) explains how it all works, compares it with Urbit in more
detail, and lists what it cannot do yet.

## Try it

You need Go 1.26 or later, on Linux or macOS.

```
go build -o bin/earthling ./cmd/earthling
bin/earthling init mynode
bin/earthling run mynode --peers :7000
```

Open the link it prints. Then, in another terminal:

```
bin/earthling install mynode demo/Notes.earth
```

Change a word in `demo/Notes.earth`, and swap the new version in while the node runs. Your
notes stay:

```
bin/earthling upgrade mynode notes demo/Notes.earth
```

Run `bin/earthling` alone for all its commands.

## Apps to look at

| App | For | Grants |
| --- | --- | --- |
| `demo/Notes.earth` | the simplest whole app | none |
| `apps/Potluck.earth` | lists that guests fill in from a plain web page, without a node | `WebServe` |
| `apps/Shopping.earth` | a list that two people keep together, also while apart | `Talk network` |
| `apps/Tab.earth` | who owes whom, where a line counts once both agree | `Talk network` |
| `apps/Sealed.earth` | questions you both answer before either sees the other's | `Talk network` |
| `apps/Give.earth` | handing an app to a friend | `GiveApps`, `Talk network` |
| `apps/Network.earth` | connecting to other nodes, which the others above rely on | `PeerLink`, `Timers` |
| `demo/Guestbook.earth` | one app that touches every part of the system | see below |

Give each grant with a flag of its own:

```
bin/earthling install mynode demo/Guestbook.earth \
  --grant Timers --grant WebServe --grant "WebFetch localhost" --grant "Talk network"
```

`demo/cheat/Sealed.earth` is a changed Sealed that cheats, to see it caught.

## Connect two nodes

Run both with `--peers :7000` and install the network app in each:

```
bin/earthling install mynode apps/Network.earth --grant PeerLink --grant Timers
```

Then, in its screen:

1. On the node that others can reach (a server, or a machine whose router passes UDP
   port 7000 on to it), save its address, such as `203.0.113.5:7000`, and press "Make
   an invitation".
2. On the other node, paste the invitation and press "Accept". It needs no address and
   no change to its router.

If neither can be reached, connect both to a third node that can. There, press "Pass
packets on between my peers"; on the other two, "Use as my relay". An invitation then
works between them. The relay cannot read what it passes on, and is left out once the
two can reach each other through their routers.

"Make a recovery key" gives a text to keep somewhere else. Whoever pastes it into a new
node takes over the name of the old one, with its peers but not its other data. If
someone steals a node's keys, this also takes the name back.

## Give an app to someone

Install Give on both nodes, next to the network app:

```
bin/earthling install mynode apps/Give.earth --grant GiveApps --grant "Talk network"
```

It sends the source of an app to a peer. There, "Look at it" puts it on a screen called
"new app", which belongs to the kernel and not to any app. It says what the app asks
for, shows its source, and lets you cross out what it may not do. The node builds the
app itself, so what runs is what you could read. An app made of several files goes as a
whole. Nobody can give an app that has control of a node, such as the network app, or
one with more than 40 kB of source.

To allow later what you crossed out, have the same app sent again.

## Look after a node

- **Its folder holds its secret keys**, unencrypted. Keep it private.
- **After pulling a new version of Earthling,** run `replace-kernel` once on each node, and
  `upgrade` for each app. Both sides need the same version of the network app; peers and
  messages are kept.
- **What a removed app saved is kept.** `install --restore` carries on with it, and `purge`
  deletes it. The log still has the events it came from.
- **With the node stopped,** `replay` rebuilds the state from the log and compares, and
  `sweep` deletes saved data that nothing needs. If a new version counts work in another
  way, `replay` starts from the state in which it took over, and says so.

## What is where

- `docs/guide.md`: how it all works
- `docs/core.md`: exact definition of the core
- `core/`: values, saved form and evaluator
- `compiler/`: checks types and compiles the language to core
- `named/`: core with names, shared by the compiler and `coretext/`
- `coretext/`, `cmd/core/`: a text format for hand-written core programs, and a way to run one
- `std/`: the standard library, the kernel (`Kernel.earth`) and what it and the
  runtime say to each other (`Driver.earth`)
- `node/`: the runtime: log, store, clock, web server, peers
- `web/`: the browser page. `bun install && bun run build` writes it to `node/page`,
  which is part of the program
- `apps/`: the network app, its keys and its Noise handshake, and the apps above
- `demo/`: notes, the guestbook and its later versions, and the acceptance test
- `cmd/earthling/`: the command

## Tests

```
go test ./...                          # everything; about 5 minutes, for ./demo
go test -short ./...                   # with 500 guestbook entries in place of 10,000
go test -count=1 -v ./demo             # the guestbook's 19 checks, with times
go test -count=1 -v ./demo -run Real   # nodes behind routers on bad lines; Linux only
go test ./compiler -run xxx -fuzz FuzzCompile -fuzztime 30s -fuzzminimizetime 20x
```

The demo test needs port 9000 free, as the guestbook fetches its banner from there.
Use `-count=1` after changing `cmd/`, which Go does not know the test depends on.

Without `-fuzzminimizetime` the fuzzer can sit at 0 runs a second while it shrinks an
input, which looks like a hang.

## License

[MIT](LICENSE). What Earthling is built from has licenses of its own, all permissive: the
Go modules are under MIT, ISC or BSD licenses, and the built page in `node/page` holds
React (MIT) and the font Instrument Sans (SIL Open Font License), each with its license
beside it.
